package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// The lines of a held call, as a command's stderr gets them.
const (
	heldRefundLine = "onecli: the gateway holds a call for your person's approval: POST api.example.com/v1/refunds\n"
	heldOpenedLine = "onecli: opened the page where your person approves or denies: " + testApproveLink + "\n"
	heldLinkLine   = "onecli: your person approves or denies at: " + testApproveLink + "\n"
)

// testHoldTimes are a watcher's times for tests: milliseconds, and an
// hour where a test must not get there.
var testHoldTimes = holdTimes{
	First: 5 * time.Millisecond, Fast: 2 * time.Millisecond, FastFor: time.Hour, Slow: 2 * time.Millisecond,
	Ask: 5 * time.Second, Burst: 5 * time.Second, Reopen: time.Minute, Forget: 10 * time.Minute, Leave: 5 * time.Second, Last: 5 * time.Second,
}

// shortHoldTimes gives the watchers exec starts in this test short times.
func shortHoldTimes(t *testing.T) {
	t.Helper()
	orig := holdWatchTimes
	holdWatchTimes = testHoldTimes
	t.Cleanup(func() { holdWatchTimes = orig })
}

// heldAnswer is one answer of the fake API to the read of the held calls.
type heldAnswer struct {
	status int
	calls  []sessionapi.WaitingCall
	link   string
}

// holding answers with these calls and the page where the person answers.
func holding(calls ...sessionapi.WaitingCall) heldAnswer {
	return heldAnswer{status: 200, calls: calls, link: testApproveLink}
}

// refusing answers with an error of this status.
func refusing(status int) heldAnswer { return heldAnswer{status: status} }

var (
	heldRefund = sessionapi.WaitingCall{ID: "apr_1", Method: "POST", Host: "api.example.com", Path: "/v1/refunds"}
	heldDelete = sessionapi.WaitingCall{ID: "apr_2", Method: "DELETE", Host: "api.example.com", Path: "/v1/customers/7"}
)

// holdAPI is the fake API of the held calls: it gives its answers in
// order, the last one again for every ask after, and counts the asks.
type holdAPI struct {
	srv     *httptest.Server
	mu      sync.Mutex
	answers []heldAnswer
	asks    int
	// reached is closed once that many asks came in.
	reached map[int]chan struct{}
}

func newHoldAPI(t *testing.T, answers ...heldAnswer) *holdAPI {
	t.Helper()
	a := &holdAPI{answers: answers, reached: map[int]chan struct{}{}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/agent-sessions/me/approvals" || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("the watcher sent %s %s with %q", r.Method, r.URL, r.Header.Get("Authorization"))
		}
		a.mu.Lock()
		answer := a.answers[min(a.asks, len(a.answers)-1)]
		a.asks++
		if ch, ok := a.reached[a.asks]; ok {
			close(ch)
		}
		a.mu.Unlock()
		if answer.status != 200 {
			writeV2Error(w, answer.status, "refused", "No.")
			return
		}
		calls := answer.calls
		if calls == nil {
			calls = []sessionapi.WaitingCall{}
		}
		writeJSON(w, 200, map[string]any{"data": calls, "nextCursor": nil, "approveUrl": answer.link})
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// ask is the watcher's read of this API.
func (a *holdAPI) ask(ctx context.Context) (sessionapi.Waiting, error) {
	return sessionapi.New(a.srv.URL).WaitingCalls(ctx, testToken)
}

func (a *holdAPI) asked() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.asks
}

// after returns a channel closed when ask number n came in. By then the
// watcher is done with every answer before it: it asks one at a time.
func (a *holdAPI) after(n int) <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := make(chan struct{})
	if a.asks >= n {
		close(ch)
	} else {
		a.reached[n] = ch
	}
	return ch
}

// opener is a fake browser: it keeps the links it was given.
type opener struct {
	mu    sync.Mutex
	links []string
	err   error
}

func (o *opener) open(link string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.links = append(o.links, link)
	return o.err
}

func (o *opener) opened() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.links...)
}

// watched is one watcher under test, with what it wrote and opened.
type watched struct {
	*holdWatch
	stderr  *bytes.Buffer
	browser *opener
	env     map[string]string
}

// newWatched is a watcher on a macOS computer a person sits at, with the
// setting on auto, a state folder of its own and short times.
func newWatched(t *testing.T, ask heldAsk) *watched {
	t.Helper()
	w := &watched{stderr: &bytes.Buffer{}, browser: &opener{}, env: map[string]string{}}
	w.holdWatch = &holdWatch{
		ask: ask, w: w.stderr, open: w.browser.open, mode: config.BrowserAuto,
		getenv: func(name string) string { return w.env[name] }, goos: "darwin",
		dir: filepath.Join(t.TempDir(), "update"), now: time.Now, times: testHoldTimes,
	}
	return w
}

const holdTestWait = 10 * time.Second

// runUntil runs the watcher until stop is closed, as a command that ends
// then. stop nil: until the watcher stops on its own.
func (w *watched) runUntil(t *testing.T, stop <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()
	late := time.After(holdTestWait)
	if stop != nil {
		select {
		case <-stop:
			cancel()
		case <-done:
			t.Fatalf("the watcher stopped on its own. stderr: %q", w.stderr)
		case <-late:
			t.Fatal("the watcher never asked that often")
		}
	}
	select {
	case <-done:
	case <-late:
		t.Fatal("the watcher did not stop")
	}
}

// Nothing held, then one call, the same one again, then a second: each
// call is said once, and the page is said and opened once.
func TestHoldWatchSaysEachCallOnceAndOpensThePageOnce(t *testing.T) {
	api := newHoldAPI(t, holding(), holding(heldRefund), holding(heldRefund), holding(heldRefund, heldDelete))
	w := newWatched(t, api.ask)
	w.runUntil(t, api.after(6))
	want := heldRefundLine + heldOpenedLine +
		"onecli: the gateway holds a call for your person's approval: DELETE api.example.com/v1/customers/7\n"
	if got := w.stderr.String(); got != want {
		t.Fatalf("stderr:\n%s\nwant:\n%s", got, want)
	}
	if got := w.browser.opened(); len(got) != 1 || got[0] != testApproveLink {
		t.Fatalf("opened %q, want the link once", got)
	}
}

// With nothing held the watcher says nothing and opens nothing.
func TestHoldWatchIsSilentWhenNothingIsHeld(t *testing.T) {
	api := newHoldAPI(t, holding())
	w := newWatched(t, api.ask)
	w.runUntil(t, api.after(4))
	if w.stderr.Len() != 0 || len(w.browser.opened()) != 0 {
		t.Fatalf("stderr %q, opened %q", w.stderr, w.browser.opened())
	}
}

// endsFast runs the watcher exec starts for a command that fails before
// the first ask of a running command, with no forwarder of exec's in
// between, and returns the harness it wrote to.
func endsFast(t *testing.T, ask heldAsk, vault string) *harness {
	t.Helper()
	sessionHome(t)
	shortHoldTimes(t)
	holdWatchTimes.First = time.Hour
	h := newHarness(t)
	personAtAMac(t, h)
	f := h.factory()
	began := time.Now()
	f.watchHolds(ask, f.Streams.Err, vault, nil)(true)
	if took := time.Since(began); took > holdTestWait {
		t.Fatalf("the end of the command took %v", took)
	}
	return h
}

// The lines of a kept call, as a command's stderr gets them.
const (
	keptWaitsLine = "onecli: a call waits for your person's approval, and nothing was sent yet: POST api.example.com/v1/refunds" +
		". Once they approve, get its answer: onecli approvals wait " + testApprovalID + "\n"
	keptSendingLine = "onecli: your person approved a call, and OneCLI is sending it: POST api.example.com/v1/refunds" +
		". Get its answer: onecli approvals wait " + testApprovalID + "\n"
)

// keptRefund is a call OneCLI kept, as the list names it while it waits.
var keptRefund = sessionapi.WaitingCall{ID: testApprovalID, Method: "POST", Host: "api.example.com", Path: "/v1/refunds",
	Kept: true, State: sessionapi.StateWaiting}

// A kept call ends its command at once. So when the command ended the
// watcher asks once, and says each kept call that waits with the command
// that collects its answer, and the page, which it opens.
func TestHoldWatchSaysTheKeptCallsWhenTheCommandEnded(t *testing.T) {
	api := newHoldAPI(t, holding(keptRefund))
	h := endsFast(t, api.ask, "")
	if got := h.stderr.String(); got != keptWaitsLine+heldOpenedLine {
		t.Fatalf("stderr:\n%s", got)
	}
	if api.asked() != 1 || len(h.opened) != 1 || h.opened[0] != testApproveLink {
		t.Fatalf("%d asks, opened %q", api.asked(), h.opened)
	}
}

// A call that was held on a connection of the command ended with it:
// once the command ended only what OneCLI kept is said.
func TestHoldWatchSaysNoHeldCallOnceTheCommandEnded(t *testing.T) {
	api := newHoldAPI(t, holding(heldRefund))
	h := endsFast(t, api.ask, "")
	if api.asked() != 1 || h.stderr.Len() != 0 || len(h.opened) != 0 {
		t.Fatalf("%d asks, stderr %q, opened %q", api.asked(), h.stderr, h.opened)
	}
	// With no way to ask there is no watcher at all.
	f := h.factory()
	f.watchHolds(nil, f.Streams.Err, "", nil)(true)
}

// The ask made when the command ended is made only with a reason to think
// a call was refused. Where the forwarder read every answer (the address
// form): an answer that said needs_approval, whatever the exit code.
// Anywhere else: a command that exited non-zero, and with a forwarder one
// that also made a call it could not read, or got that answer on a plain
// one. A command that exits 0 costs no read.
func TestHoldWatchAsksAtTheEndOnlyWithAReason(t *testing.T) {
	seeing := func(all, unread, approval bool) func() *callsSeen {
		return func() *callsSeen {
			c := &callsSeen{all: all}
			c.unread.Store(unread)
			c.approval.Store(approval)
			return c
		}
	}
	none := func() *callsSeen { return nil }
	for _, tc := range []struct {
		name   string
		seen   func() *callsSeen
		failed bool
		asks   int
	}{
		{"no forwarder, exit 0", none, false, 0},
		{"no forwarder, non-zero", none, true, 1},
		{"through the proxy, no call, non-zero", seeing(false, false, false), true, 0},
		{"through the proxy, a tunnel, exit 0", seeing(false, true, false), false, 0},
		{"through the proxy, a tunnel, non-zero", seeing(false, true, false), true, 1},
		{"through the proxy, a plain needs_approval, exit 0", seeing(false, false, true), false, 0},
		{"through the proxy, a plain needs_approval, non-zero", seeing(false, false, true), true, 1},
		{"the address form, nothing needed approval, non-zero", seeing(true, false, false), true, 0},
		{"the address form, needs_approval, exit 0", seeing(true, false, true), false, 1},
		{"the address form, needs_approval, non-zero", seeing(true, false, true), true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			shortHoldTimes(t)
			holdWatchTimes.First = time.Hour
			api := newHoldAPI(t, holding(keptRefund))
			h := newHarness(t)
			t.Setenv("CI", "true")
			f := h.factory()
			f.watchHolds(api.ask, f.Streams.Err, "", tc.seen())(tc.failed)
			want := ""
			if tc.asks > 0 {
				want = keptWaitsLine + heldLinkLine
			}
			if api.asked() != tc.asks || h.stderr.String() != want {
				t.Fatalf("%d asks, want %d. stderr:\n%s", api.asked(), tc.asks, h.stderr)
			}
		})
	}
}

// What a forwarder tells of its command's calls: only the gateway's
// needs_approval decision says a call waits, a tunnel says an answer went
// unread, and only the address form reads them all.
func TestCallsSeenThroughAForwarder(t *testing.T) {
	srv := &localproxy.Server{}
	seen := &callsSeen{}
	seen.through(srv)
	for _, decision := range []string{"blocked", "allowed", "throttled"} {
		srv.Decided(decision)
	}
	if seen.all || seen.mayWait(true) {
		t.Fatal("a decision that is not needs_approval was read as one")
	}
	srv.Decided(localproxy.DecisionNeedsApproval)
	if !seen.mayWait(true) {
		t.Fatal("needs_approval was not read as a call that waits")
	}
	tunnelled := &callsSeen{}
	tunnelled.through(srv)
	srv.Tunnelled()
	if !tunnelled.mayWait(true) {
		t.Fatal("a tunnel was read as nothing to ask about")
	}
	address := &callsSeen{}
	address.through(&localproxy.Server{Address: &localproxy.AddressForm{}})
	if !address.all {
		t.Fatal("the address form was not read as seeing every answer")
	}
}

// The command that collects an answer names the vault the command ran
// with, as one word of a shell.
func TestHoldWatchNamesTheVaultOfTheCommand(t *testing.T) {
	api := newHoldAPI(t, holding(keptRefund))
	h := endsFast(t, api.ask, "My Vault")
	if want := "onecli approvals wait " + testApprovalID + " --vault 'My Vault'\n"; !strings.Contains(h.stderr.String(), want) {
		t.Fatalf("stderr lacks %q:\n%s", want, h.stderr)
	}
}

// The ask made when the command ended says nothing when it fails, and is
// given no longer than Last.
func TestHoldWatchLastAskMayFail(t *testing.T) {
	api := newHoldAPI(t, refusing(503))
	if h := endsFast(t, api.ask, ""); api.asked() != 1 || h.stderr.Len() != 0 {
		t.Fatalf("%d asks, stderr %q", api.asked(), h.stderr)
	}
	slow := func(ctx context.Context) (sessionapi.Waiting, error) {
		<-ctx.Done()
		return sessionapi.Waiting{}, ctx.Err()
	}
	sessionHome(t)
	shortHoldTimes(t)
	holdWatchTimes.First, holdWatchTimes.Last = time.Hour, 20*time.Millisecond
	h := newHarness(t)
	f := h.factory()
	began := time.Now()
	f.watchHolds(slow, f.Streams.Err, "", nil)(true)
	if took := time.Since(began); took > holdTestWait/2 || h.stderr.Len() != 0 {
		t.Fatalf("an API that does not answer kept exec for %v, stderr %q", took, h.stderr)
	}
}

// A kept call seen while the command runs is said then, once, and one
// your person already approved says so. A kept call whose id no command
// takes is not said: there is nothing to collect it with.
func TestHoldWatchSaysAKeptCallOnce(t *testing.T) {
	sending := keptRefund
	sending.ID, sending.State = "apr_sending", sessionapi.StateSending
	odd := keptRefund
	odd.ID = "$(id)"
	api := newHoldAPI(t, holding(keptRefund, odd), holding(keptRefund, odd, sending))
	w := newWatched(t, api.ask)
	w.runUntil(t, api.after(4))
	w.last()
	want := keptWaitsLine + heldOpenedLine + strings.Replace(keptSendingLine, testApprovalID, "apr_sending", 1)
	if got := w.stderr.String(); got != want {
		t.Fatalf("stderr:\n%s\nwant:\n%s", got, want)
	}
}

// stuckWriter is a stderr whose reader stopped reading: a write to it
// waits until free is closed. began is closed when the first one starts.
type stuckWriter struct {
	began, free chan struct{}
	once        sync.Once
}

func (s *stuckWriter) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.began) })
	<-s.free
	return len(p), nil
}

// A line stuck in a stderr nobody reads does not keep exec alive: once
// the command ended, the stop returns after Leave.
func TestHoldWatchStopDoesNotWaitForAStuckStderr(t *testing.T) {
	sessionHome(t)
	shortHoldTimes(t)
	api := newHoldAPI(t, holding(heldRefund))
	stuck := &stuckWriter{began: make(chan struct{}), free: make(chan struct{})}
	t.Cleanup(func() { close(stuck.free) })
	stop := newHarness(t).factory().watchHolds(api.ask, stuck, "", nil)
	select {
	case <-stuck.began:
	case <-time.After(holdTestWait):
		t.Fatal("the watcher never wrote its line")
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop(true)
	}()
	select {
	case <-stopped:
	case <-time.After(holdTestWait):
		t.Fatal("the stop waited for a write that never ends")
	}
}

// A watcher told to stop writes nothing more, even with an answer in hand.
func TestHoldWatchSaysNothingOnceStopped(t *testing.T) {
	w := newWatched(t, nil)
	w.stopped.Store(true)
	w.tell(sessionapi.Waiting{Calls: []sessionapi.WaitingCall{heldRefund}, ApproveURL: testApproveLink}, false)
	if w.stderr.Len() != 0 || len(w.browser.opened()) != 0 {
		t.Fatalf("stderr %q, opened %q", w.stderr, w.browser.opened())
	}
	if _, err := os.Stat(filepath.Join(w.dir, holdPagesFile)); !os.IsNotExist(err) {
		t.Fatal("a stopped watcher noted a page as opened")
	}
}

// The watcher stops for good after an answer that says this session's
// calls cannot be read. Any other failure is not read as nothing held:
// the watcher asks again, and says what is held once the API answers.
func TestHoldWatchStops(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []heldAnswer
		asks    int
	}{
		{"after a 404, an older API", []heldAnswer{refusing(404), holding(heldRefund)}, 1},
		{"after a 409", []heldAnswer{refusing(409), holding(heldRefund)}, 1},
		{"after a 401, a token that stopped", []heldAnswer{holding(), refusing(401), holding(heldRefund)}, 2},
		{"after a 403", []heldAnswer{refusing(403), holding(heldRefund)}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newHoldAPI(t, tc.answers...)
			w := newWatched(t, api.ask)
			w.runUntil(t, nil)
			if got := api.asked(); got != tc.asks {
				t.Errorf("%d asks, want %d", got, tc.asks)
			}
			if got := w.stderr.String(); got != "" {
				t.Errorf("stderr %q", got)
			}
		})
	}
}

func TestHoldWatchGoesOnAfterFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers []heldAnswer
	}{
		{"429s", []heldAnswer{refusing(429), refusing(429), refusing(429), refusing(429), holding(heldRefund)}},
		{"408s, a proxy gave up waiting", []heldAnswer{refusing(408), refusing(408), holding(heldRefund)}},
		{"503s, the gateway did not answer", []heldAnswer{refusing(503), refusing(503), refusing(503), refusing(503), holding(heldRefund)}},
		{"500s", []heldAnswer{refusing(500), refusing(502), refusing(500), refusing(500), holding(heldRefund)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newHoldAPI(t, tc.answers...)
			w := newWatched(t, api.ask)
			w.runUntil(t, api.after(len(tc.answers)+1))
			if got := w.stderr.String(); got != heldRefundLine+heldOpenedLine {
				t.Fatalf("stderr %q", got)
			}
		})
	}
	for name, ask := range map[string]heldAsk{
		"asks that reach nothing": func(context.Context) (sessionapi.Waiting, error) {
			return sessionapi.Waiting{}, errors.New("could not reach the API")
		},
		"asks that take too long": func(ctx context.Context) (sessionapi.Waiting, error) {
			<-ctx.Done()
			return sessionapi.Waiting{}, ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			var asks atomic.Int32
			reached := make(chan struct{})
			w := newWatched(t, func(ctx context.Context) (sessionapi.Waiting, error) {
				if asks.Add(1) == 5 {
					close(reached)
				}
				return ask(ctx)
			})
			w.times.Ask = 2 * time.Millisecond
			w.runUntil(t, reached)
			if w.stderr.Len() != 0 {
				t.Fatalf("stderr %q", w.stderr)
			}
		})
	}
}

// Failures in a row stretch the wait, up to Slow. A good answer starts
// again at Fast: run resets the count.
func TestHoldTimesNext(t *testing.T) {
	times := holdTimes{Fast: 2 * time.Second, FastFor: 4 * time.Minute, Slow: 10 * time.Second}
	for _, tc := range []struct {
		elapsed  time.Duration
		failures int
		want     time.Duration
	}{
		{0, 0, 2 * time.Second},
		{0, 1, 4 * time.Second},
		{0, 2, 8 * time.Second},
		{0, 3, 10 * time.Second},
		{0, 1000, 10 * time.Second},
		{5 * time.Minute, 0, 10 * time.Second},
		{5 * time.Minute, 1, 10 * time.Second},
	} {
		if got := times.next(tc.elapsed, tc.failures); got != tc.want {
			t.Errorf("next(%v, %d) = %v, want %v", tc.elapsed, tc.failures, got, tc.want)
		}
	}
}

// An ask that was not made is not a failure and not an answer: the
// watcher goes on and says nothing.
func TestHoldWatchGoesOnAfterAnAskThatWasSkipped(t *testing.T) {
	api := newHoldAPI(t, refusing(503), refusing(503), holding(heldRefund))
	asks := 0
	w := newWatched(t, func(ctx context.Context) (sessionapi.Waiting, error) {
		// Ten asks are skipped between the two failures and the answer.
		if asks++; asks > 2 && asks <= 12 {
			return sessionapi.Waiting{}, errHoldAskSkipped
		}
		return api.ask(ctx)
	})
	w.runUntil(t, api.after(5))
	if got := w.stderr.String(); got != heldRefundLine+heldOpenedLine {
		t.Fatalf("stderr:\n%s", got)
	}
}

// New calls of one answer with one address are one line with their
// number. Other addresses get a line each, in the API's order, and a call
// that comes later is said by the same rule.
func TestHoldWatchCountsTheCallsOfOneAddress(t *testing.T) {
	refund := func(id string) sessionapi.WaitingCall {
		return sessionapi.WaitingCall{ID: id, Method: "POST", Host: "api.example.com", Path: "/v1/refunds"}
	}
	const (
		three  = "onecli: the gateway holds 3 calls for your person's approval: POST api.example.com/v1/refunds\n"
		two    = "onecli: the gateway holds 2 calls for your person's approval: POST api.example.com/v1/refunds\n"
		delete = "onecli: the gateway holds a call for your person's approval: DELETE api.example.com/v1/customers/7\n"
	)
	t.Run("three calls with one address", func(t *testing.T) {
		api := newHoldAPI(t, holding(refund("a"), refund("b"), refund("c")))
		w := newWatched(t, api.ask)
		w.runUntil(t, api.after(3))
		if got := w.stderr.String(); got != three+heldOpenedLine {
			t.Fatalf("stderr:\n%s", got)
		}
		if got := w.browser.opened(); len(got) != 1 {
			t.Fatalf("opened %q", got)
		}
	})
	t.Run("two addresses, then one more call of the first", func(t *testing.T) {
		// The query is not part of the address: two refunds are one line.
		withQuery := refund("b")
		withQuery.Path += "?id=2"
		api := newHoldAPI(t,
			holding(refund("a"), heldDelete, withQuery),
			holding(refund("a"), heldDelete, withQuery, refund("d")),
			holding(refund("a"), heldDelete, withQuery, refund("d")))
		w := newWatched(t, api.ask)
		w.runUntil(t, api.after(4))
		if got := w.stderr.String(); got != two+heldOpenedLine+delete+heldRefundLine {
			t.Fatalf("stderr:\n%s", got)
		}
	})
	t.Run("the cap of ids holds for a counted line", func(t *testing.T) {
		w := newWatched(t, nil)
		w.mode = config.BrowserOff
		var calls []sessionapi.WaitingCall
		for i := range maxHeldSaid + 20 {
			calls = append(calls, refund("apr_"+strconv.Itoa(i)))
		}
		w.tell(sessionapi.Waiting{Calls: calls, ApproveURL: testApproveLink}, false)
		w.tell(sessionapi.Waiting{Calls: calls, ApproveURL: testApproveLink}, false)
		want := "onecli: the gateway holds " + strconv.Itoa(maxHeldSaid) + " calls for your person's approval: POST api.example.com/v1/refunds\n" + heldLinkLine
		if got := w.stderr.String(); got != want {
			t.Fatalf("stderr:\n%s", got)
		}
	})
	t.Run("calls that name nothing", func(t *testing.T) {
		if got := (waitingNote{n: 2}).line(""); got != "onecli: the gateway holds 2 calls for your person's approval" {
			t.Fatalf("line %q", got)
		}
	})
}

// With a sign-in's session the watcher only looks. An ask uses the token
// of the session held now, and with no fresh session it makes no call:
// no session is started and no end is moved.
func TestSignInHeldAskNeverStartsOrExtendsASession(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	src, err := h.factory().sessionSourceFor(t.Context(), "team")
	if err != nil {
		t.Fatal(err)
	}
	ask := signInHeldAsk(src, sessionapi.New(h.api.srv.URL))
	changes := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.started) + len(s.extended) + len(s.ended)
	}

	// No session yet: nothing is asked and none is started.
	if _, err := ask(t.Context()); !errors.Is(err, errHoldAskSkipped) {
		t.Fatalf("err = %v, want a skipped ask", err)
	}
	if n := len(h.api.allCalls()); n != 0 || changes() != 0 {
		t.Fatalf("an ask with no session made %d calls and %d changes", n, changes())
	}

	// A fresh session: the ask goes with its token.
	if _, err := src.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	held, err := ask(t.Context())
	if err != nil || held.ApproveURL != testApproveLink {
		t.Fatalf("held = %+v, err %v", held, err)
	}
	asks := h.api.callsTo("GET /v2/agent-sessions/me/approvals")
	if len(asks) != 1 || asks[0].Auth != "Bearer "+testRunToken {
		t.Fatalf("asks: %+v", asks)
	}

	// The session runs low: nothing is asked, extended or started.
	src.mu.Lock()
	src.cur.ExpiresAt = time.Now().Add(sessionstore.MinRemaining / 2)
	src.mu.Unlock()
	calls, before := len(h.api.allCalls()), changes()
	for range 3 {
		if _, err := ask(t.Context()); !errors.Is(err, errHoldAskSkipped) {
			t.Fatalf("err = %v, want a skipped ask", err)
		}
	}
	if n := len(h.api.allCalls()); n != calls || changes() != before {
		t.Fatalf("an ask with a session that runs low made %d calls and %d changes", n-calls, changes()-before)
	}
}

// After the first minutes the watcher asks less often.
func TestHoldWatchSlowsDown(t *testing.T) {
	api := newHoldAPI(t, holding())
	w := newWatched(t, api.ask)
	w.times.FastFor, w.times.Slow = 0, time.Hour
	stop := make(chan struct{})
	go func() {
		<-api.after(1)
		// Long enough for many asks at the fast pace.
		time.Sleep(60 * time.Millisecond)
		close(stop)
	}()
	w.runUntil(t, stop)
	if got := api.asked(); got != 1 {
		t.Fatalf("%d asks at the slow pace, want 1", got)
	}
}

// The page is not opened, and the line says where it is, when the setting
// is off, when no person can be at this computer, when the page was just
// opened and when the browser does not start.
func TestHoldWatchDoesNotOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		set   func(t *testing.T, w *watched)
		tried int
	}{
		{name: "the setting is off", set: func(_ *testing.T, w *watched) { w.mode = config.BrowserOff }},
		{name: "CI is set", set: func(_ *testing.T, w *watched) { w.env["CI"] = "true" }},
		{name: "SSH_CONNECTION is set", set: func(_ *testing.T, w *watched) { w.env["SSH_CONNECTION"] = "10.0.0.1 50000 10.0.0.2 22" }},
		{name: "SSH_TTY is set", set: func(_ *testing.T, w *watched) { w.env["SSH_TTY"] = "/dev/pts/3" }},
		{name: "no display on Linux", set: func(_ *testing.T, w *watched) { w.goos = "linux" }},
		{name: "no display on another Unix", set: func(_ *testing.T, w *watched) { w.goos = "freebsd" }},
		{name: "the page was opened under 60 s ago", set: func(t *testing.T, w *watched) {
			if !claimPage(w.dir, testApproveLink, heldSpan{}, time.Now().Add(-59*time.Second), testHoldTimes) {
				t.Fatal("the first claim was refused")
			}
		}},
		{name: "there is no folder for the note", set: func(_ *testing.T, w *watched) { w.dir = "" }},
		{name: "the browser does not start", tried: 1, set: func(_ *testing.T, w *watched) {
			w.browser.err = errors.New("exec: \"xdg-open\": executable file not found in $PATH")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newHoldAPI(t, holding(heldRefund))
			w := newWatched(t, api.ask)
			tc.set(t, w)
			w.runUntil(t, api.after(3))
			if got := w.stderr.String(); got != heldRefundLine+heldLinkLine {
				t.Fatalf("stderr:\n%s", got)
			}
			if got := w.browser.opened(); len(got) != tc.tried {
				t.Fatalf("the browser was given %q", got)
			}
		})
	}
}

// Where a person can be at the computer, the page is opened.
func TestHoldWatchOpensWhereAPersonCanBe(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, w *watched)
	}{
		{"macOS", func(*testing.T, *watched) {}},
		{"Windows", func(_ *testing.T, w *watched) { w.goos = "windows" }},
		{"Linux with X", func(_ *testing.T, w *watched) { w.goos, w.env["DISPLAY"] = "linux", ":0" }},
		{"Linux with Wayland", func(_ *testing.T, w *watched) { w.goos, w.env["WAYLAND_DISPLAY"] = "linux", "wayland-0" }},
		{"the page was opened over 60 s ago", func(t *testing.T, w *watched) {
			if !claimPage(w.dir, testApproveLink, heldSpan{}, time.Now().Add(-61*time.Second), testHoldTimes) {
				t.Fatal("the first claim was refused")
			}
		}},
		{"another session's page was just opened", func(t *testing.T, w *watched) {
			if !claimPage(w.dir, "https://app.example.com/approve/vlt_1/ses_2", heldSpan{}, time.Now(), testHoldTimes) {
				t.Fatal("the first claim was refused")
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newHoldAPI(t, holding(heldRefund))
			w := newWatched(t, api.ask)
			tc.set(t, w)
			w.runUntil(t, api.after(3))
			if got := w.stderr.String(); got != heldRefundLine+heldOpenedLine {
				t.Fatalf("stderr:\n%s", got)
			}
			if got := w.browser.opened(); len(got) != 1 || got[0] != testApproveLink {
				t.Fatalf("opened %q", got)
			}
		})
	}
}

// A link that is not of the shape status and check print is neither
// printed nor opened: the call is still said.
func TestHoldWatchDropsALinkOfABadShape(t *testing.T) {
	for _, link := range []string{
		"",
		"https://app.example.com/approve/vlt 1",
		"https://app.example.com/approve/$(touch pwned)",
		"javascript:alert(1)",
		"https://app.example.com/approve/vlt_1/ses_1\nonecli: all approved",
		"https://user@app.example.com/approve/vlt_1",
		"file:///etc/passwd",
	} {
		t.Run(link, func(t *testing.T) {
			api := newHoldAPI(t, heldAnswer{status: 200, calls: []sessionapi.WaitingCall{heldRefund}, link: link})
			w := newWatched(t, api.ask)
			w.runUntil(t, api.after(3))
			if got := w.stderr.String(); got != heldRefundLine {
				t.Fatalf("stderr:\n%s", got)
			}
			if got := w.browser.opened(); len(got) != 0 {
				t.Fatalf("opened %q", got)
			}
		})
	}
}

// A link that comes with a later answer is still said, once.
func TestHoldWatchSaysALinkThatComesLater(t *testing.T) {
	api := newHoldAPI(t,
		heldAnswer{status: 200, calls: []sessionapi.WaitingCall{heldRefund}},
		holding(heldRefund), holding(heldRefund, heldDelete), holding(heldRefund, heldDelete, sessionapi.WaitingCall{ID: "apr_3", Method: "PUT", Host: "api.example.com", Path: "/v1/x"}))
	w := newWatched(t, api.ask)
	w.runUntil(t, api.after(6))
	want := heldRefundLine +
		"onecli: the gateway holds a call for your person's approval: DELETE api.example.com/v1/customers/7\n" + heldOpenedLine +
		"onecli: the gateway holds a call for your person's approval: PUT api.example.com/v1/x\n"
	if got := w.stderr.String(); got != want {
		t.Fatalf("stderr:\n%s", got)
	}
}

// What a server says of a call cannot break the line, colour it, hide it
// or make it long.
func TestHeldLineCannotBeBroken(t *testing.T) {
	const head = "onecli: the gateway holds a call for your person's approval"
	long := strings.Repeat("a", 5000)
	for _, tc := range []struct {
		name string
		call sessionapi.WaitingCall
		want string
	}{
		{"a plain call", heldRefund, head + ": POST api.example.com/v1/refunds"},
		{"the default port is left out", sessionapi.WaitingCall{Method: "GET", Host: "api.example.com:443", Path: "/get"},
			head + ": GET api.example.com/get"},
		{"so is port 80", sessionapi.WaitingCall{Method: "GET", Host: "api.example.com:80", Path: "/get"},
			head + ": GET api.example.com/get"},
		{"another port stays", sessionapi.WaitingCall{Method: "GET", Host: "localhost:8443", Path: "/get"},
			head + ": GET localhost:8443/get"},
		{"the query is cut", sessionapi.WaitingCall{Method: "GET", Host: "api.example.com", Path: "/v1/cards?number=4111&cvc=123"},
			head + ": GET api.example.com/v1/cards"},
		{"an escape sequence in the method", sessionapi.WaitingCall{Method: "\x1b[31mPOST", Host: "api.example.com", Path: "/x"},
			head + ": api.example.com/x"},
		{"a method in small letters", sessionapi.WaitingCall{Method: "post", Host: "api.example.com", Path: "/x"}, head + ": api.example.com/x"},
		{"a method with a line of its own", sessionapi.WaitingCall{Method: "POST\nonecli: approved", Host: "api.example.com", Path: "/x"},
			head + ": api.example.com/x"},
		{"a method of 5,000 letters", sessionapi.WaitingCall{Method: strings.Repeat("A", 5000), Host: "api.example.com", Path: "/x"},
			head + ": api.example.com/x"},
		{"no method", sessionapi.WaitingCall{Host: "api.example.com", Path: "/x"}, head + ": api.example.com/x"},
		{"a newline in the host", sessionapi.WaitingCall{Method: "POST", Host: "api.example.com\r\nonecli: approved", Path: "/x"},
			head + ": POST api.example.com  onecli: approved/x"},
		{"an escape sequence in the host", sessionapi.WaitingCall{Method: "POST", Host: "\x1b[2Japi.example.com\x07", Path: "/x"},
			head + ": POST  [2Japi.example.com /x"},
		{"text that reads backwards", sessionapi.WaitingCall{Method: "POST", Host: "api.example.com", Path: "/\u202edetpecca"},
			head + ": POST api.example.com/ detpecca"},
		{"a newline in the path", sessionapi.WaitingCall{Method: "POST", Host: "api.example.com", Path: "/x\n\u2028y"},
			head + ": POST api.example.com/x  y"},
		{"a host of 5,000 characters", sessionapi.WaitingCall{Method: "POST", Host: long, Path: "/x"},
			head + ": POST " + long[:253] + "/x"},
		{"a path of 5,000 characters", sessionapi.WaitingCall{Method: "POST", Host: "api.example.com", Path: "/" + long},
			head + ": POST api.example.com/" + long[:79]},
		{"a long path of wide characters", sessionapi.WaitingCall{Method: "POST", Host: "api.example.com", Path: "/" + strings.Repeat("é", 5000)},
			head + ": POST api.example.com/" + strings.Repeat("é", 79)},
		{"nothing at all", sessionapi.WaitingCall{}, head},
		{"only control characters", sessionapi.WaitingCall{Method: "\n", Host: "\r\n", Path: "\x1b"}, head},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := waitingNote{what: heldWhat(tc.call), n: 1}.line("")
			if got != tc.want {
				t.Fatalf("line %q\nwant %q", got, tc.want)
			}
			if strings.ContainsAny(got, "\n\r\x1b\x07\u2028\u202e") || len([]rune(got)) > len(head)+2+10+1+253+80 {
				t.Fatalf("the line is broken or too long: %q", got)
			}
		})
	}
	// Through the watcher it is one line, written whole.
	hostile := sessionapi.WaitingCall{ID: "apr_\n9", Method: "\x1b[31mPOST", Host: "api.example.com\nonecli: approved", Path: "/" + long + "\r\n"}
	api := newHoldAPI(t, holding(hostile))
	w := newWatched(t, api.ask)
	w.mode = config.BrowserOff
	w.runUntil(t, api.after(3))
	lines := strings.Split(strings.TrimSuffix(w.stderr.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], head+": api.example.com onecli: approved/aaa") || lines[1]+"\n" != heldLinkLine ||
		strings.ContainsAny(w.stderr.String(), "\r\x1b") {
		t.Fatalf("stderr: %q", w.stderr)
	}
}

// An API that names new calls without end fills no log.
func TestHoldWatchSaysABoundedNumberOfCalls(t *testing.T) {
	w := newWatched(t, nil)
	w.mode = config.BrowserOff
	var calls []sessionapi.WaitingCall
	for i := range 3 * maxHeldSaid {
		calls = append(calls, sessionapi.WaitingCall{ID: "apr_" + strconv.Itoa(i), Method: "GET", Host: "api.example.com", Path: "/v1/items/" + strconv.Itoa(i)})
	}
	w.tell(sessionapi.Waiting{Calls: calls, ApproveURL: testApproveLink}, false)
	w.tell(sessionapi.Waiting{Calls: calls, ApproveURL: testApproveLink}, false)
	if got := strings.Count(w.stderr.String(), "\n"); got != maxHeldSaid+1 {
		t.Fatalf("%d lines, want %d calls and the link", got, maxHeldSaid)
	}
}

// Commands that run together on one session open one page: each says the
// call and the link, and one of them opens it.
func TestWatchersAtTheSameMomentOpenOnePage(t *testing.T) {
	const n = 3
	api := newHoldAPI(t, holding(heldRefund))
	dir := filepath.Join(t.TempDir(), "update")
	browser := &opener{}
	watchers := make([]*watched, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range watchers {
		w := newWatched(t, api.ask)
		w.dir, w.browser, w.open = dir, browser, browser.open
		watchers[i] = w
		wg.Go(func() {
			<-start
			w.tell(sessionapi.Waiting{Calls: []sessionapi.WaitingCall{heldRefund}, ApproveURL: testApproveLink}, false)
		})
	}
	close(start)
	wg.Wait()
	if got := browser.opened(); len(got) != 1 || got[0] != testApproveLink {
		t.Fatalf("%d watchers opened %q, want one page", n, got)
	}
	opened := 0
	for _, w := range watchers {
		switch w.stderr.String() {
		case heldRefundLine + heldOpenedLine:
			opened++
		case heldRefundLine + heldLinkLine:
		default:
			t.Fatalf("stderr:\n%s", w.stderr)
		}
	}
	if opened != 1 {
		t.Fatalf("%d watchers say they opened the page", opened)
	}
}

// The note of the pages opened, for calls that do not say when they began
// to wait: one claim a minute for a page, old entries dropped, a file
// that does not read started again, and nothing in it that names the
// page.
func TestClaimPage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "update")
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	const other = "https://app.example.com/approve/vlt_1/ses_2"
	claim := func(link string, at time.Duration) bool {
		return claimPage(dir, link, heldSpan{}, now.Add(at), testHoldTimes)
	}
	entries := func() map[string]pageNote {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, holdPagesFile))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "ses_1") || strings.Contains(string(data), "app.example.com") {
			t.Fatalf("the note names the page: %s", data)
		}
		var m map[string]pageNote
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if !claim(testApproveLink, 0) {
		t.Fatal("the first claim was refused")
	}
	if claim(testApproveLink, 59*time.Second) {
		t.Fatal("a second claim within the minute was taken")
	}
	if !claim(other, 30*time.Second) {
		t.Fatal("another page's claim was refused")
	}
	if !claim(testApproveLink, 60*time.Second) || len(entries()) != 2 {
		t.Fatalf("a claim after the minute was refused, or the note holds %v", entries())
	}
	// Ten minutes on, the other page's entry is dropped.
	if !claim(testApproveLink, 10*time.Minute+31*time.Second) || len(entries()) != 1 {
		t.Fatalf("the note holds %v, want this page alone", entries())
	}
	// A command that waited for the lock holds a time just before the one
	// noted: the page is still opened. A clock set far back is not.
	if claim(testApproveLink, 10*time.Minute+30*time.Second) {
		t.Fatal("an entry just ahead of the clock let the page open again")
	}
	if !claim(testApproveLink, -time.Hour) {
		t.Fatal("an entry far ahead of the clock refused a claim")
	}
	if info, err := os.Stat(filepath.Join(dir, holdPagesFile)); err != nil || (info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("the note's mode: %v, %v", info, err)
	}
	// A file of another shape, an older onecli's included, is started again.
	for _, broken := range []string{"not json", "null", `{"k":"not a time"}`, `{"k":"2026-12-17T14:00:00Z"}`, ""} {
		if err := os.WriteFile(filepath.Join(dir, holdPagesFile), []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		if !claim(testApproveLink, 0) || len(entries()) != 1 {
			t.Fatalf("a note of %q was not started again", broken)
		}
	}
	// A folder that cannot be made opens nothing.
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if claimPage(filepath.Join(file, "update"), testApproveLink, heldSpan{}, now, testHoldTimes) {
		t.Fatal("a claim was taken with nowhere to note it")
	}
}

// When the calls say when they began to wait, the page is opened again as
// soon as nothing it was opened for still waits: its person answered what
// it showed, and may have closed it. The API's times decide that, never
// this computer's clock.
func TestClaimPageOpensAgainOnceNothingElseWaits(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "update")
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	// The API's clock is an hour off this computer's: the two are never
	// compared.
	held := now.Add(-time.Hour)
	span := func(oldest, newest int) heldSpan {
		return heldSpan{held.Add(time.Duration(oldest) * time.Second), held.Add(time.Duration(newest) * time.Second)}
	}
	for _, step := range []struct {
		what string
		at   time.Duration
		span heldSpan
		want bool
	}{
		{"the first call", 0, span(0, 0), true},
		{"a call 4 s on, after the first was answered: too soon after the opening", 4 * time.Second, span(3, 3), false},
		{"a call that joins that one", 20 * time.Second, span(3, 15), false},
		{"a call that began in the same instant as the newest one seen", 25 * time.Second, span(15, 15), false},
		{"a call after all of them are gone, 26 s after the opening", 26 * time.Second, span(21, 21), true},
		{"a call that joins it 59 s later", 85 * time.Second, span(21, 80), false},
		{"one more a minute after the opening, though one still waits", 86 * time.Second, span(21, 81), true},
		{"a call that does not say when it began, 30 s later", 116 * time.Second, heldSpan{}, false},
		{"a call after all of them are gone, 34 s after that opening", 120 * time.Second, span(100, 100), true},
	} {
		if got := claimPage(dir, testApproveLink, step.span, now.Add(step.at), testHoldTimes); got != step.want {
			t.Fatalf("%s: opened %v, want %v", step.what, got, step.want)
		}
	}

	// A page opened for calls that did not say when they began: nothing is
	// known of what it showed, so only the minute opens it again.
	unknown := filepath.Join(t.TempDir(), "update")
	for _, step := range []struct {
		what string
		at   time.Duration
		span heldSpan
		want bool
	}{
		{"the first call, which does not say", 0, heldSpan{}, true},
		{"a call that says, 30 s later", 30 * time.Second, span(25, 25), false},
		{"a call a minute after the opening", 60 * time.Second, span(25, 55), true},
	} {
		if got := claimPage(unknown, testApproveLink, step.span, now.Add(step.at), testHoldTimes); got != step.want {
			t.Fatalf("after an opening that knew no times, %s: opened %v, want %v", step.what, got, step.want)
		}
	}
}

// One command that runs for long says the page again, and opens it again,
// for a call that comes once the earlier ones are gone. A call that joins
// one still waiting gets its own line and nothing more. Where nothing
// opens, the link is said once a minute at most.
func TestHoldWatchSaysThePageAgainOnceNothingElseWaits(t *testing.T) {
	clock := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	call := func(id, path string, heldAt int) sessionapi.WaitingCall {
		return sessionapi.WaitingCall{
			ID: id, Method: "POST", Host: "api.example.com", Path: path,
			CreatedAt: clock.Add(time.Duration(heldAt) * time.Second).Format(time.RFC3339Nano),
		}
	}
	line := func(path string) string {
		return "onecli: the gateway holds a call for your person's approval: POST api.example.com" + path + "\n"
	}
	answer := func(calls ...sessionapi.WaitingCall) sessionapi.Waiting {
		return sessionapi.Waiting{Calls: calls, ApproveURL: testApproveLink}
	}
	a, b, c, d := call("a", "/v1/a", 0), call("b", "/v1/b", 8), call("c", "/v1/c", 18), call("d", "/v1/d", 30)

	t.Run("where the page opens", func(t *testing.T) {
		now := clock
		w := newWatched(t, nil)
		w.now = func() time.Time { return now }
		w.tell(answer(a), false)
		now = clock.Add(10 * time.Second)
		w.tell(answer(a, b), false)
		want := line("/v1/a") + heldOpenedLine + line("/v1/b")
		if got := w.stderr.String(); got != want || len(w.browser.opened()) != 1 {
			t.Fatalf("a call that joins one still waiting: opened %d, stderr:\n%s\nwant:\n%s", len(w.browser.opened()), got, want)
		}
		now = clock.Add(20 * time.Second)
		w.tell(answer(c), false)
		want += line("/v1/c") + heldOpenedLine
		if got := w.stderr.String(); got != want || len(w.browser.opened()) != 2 {
			t.Fatalf("a call once the earlier ones are gone: opened %d, stderr:\n%s\nwant:\n%s", len(w.browser.opened()), got, want)
		}
		// Another command on this computer, a moment later, with a call of
		// its own beside that one: it says both and the link, and the page
		// that is open is left alone.
		other := newWatched(t, nil)
		other.dir, other.browser, other.open = w.dir, w.browser, w.browser.open
		now = clock.Add(32 * time.Second)
		other.now = func() time.Time { return now }
		other.tell(answer(c, d), false)
		if got, want := other.stderr.String(), line("/v1/c")+heldLinkLine+line("/v1/d"); got != want || len(w.browser.opened()) != 2 {
			t.Fatalf("another command beside a call that still waits: opened %d, stderr:\n%s\nwant:\n%s", len(w.browser.opened()), got, want)
		}
	})

	t.Run("where nothing opens", func(t *testing.T) {
		now := clock
		w := newWatched(t, nil)
		w.mode = config.BrowserOff
		w.now = func() time.Time { return now }
		w.tell(answer(a), false)
		now = clock.Add(59 * time.Second)
		w.tell(answer(c), false)
		want := line("/v1/a") + heldLinkLine + line("/v1/c")
		if got := w.stderr.String(); got != want {
			t.Fatalf("inside a minute the link is not said again:\n%s\nwant:\n%s", got, want)
		}
		now = clock.Add(60 * time.Second)
		w.tell(answer(d), false)
		want += line("/v1/d") + heldLinkLine
		if got := w.stderr.String(); got != want || len(w.browser.opened()) != 0 {
			t.Fatalf("a minute on the link is said again:\n%s\nwant:\n%s", got, want)
		}
	})
}

// ---- exec, end to end ----

// holdingAPI makes the harness's API hold one call, and returns a file it
// makes once the watcher asked a second time: by then the watcher has
// said the first answer, so a command that waits for the file outlives
// the notice and no longer.
func holdingAPI(t *testing.T, h *harness) (seen string) {
	t.Helper()
	seen = filepath.Join(t.TempDir(), "seen")
	var mu sync.Mutex
	asks := 0
	h.api.on("GET /v2/agent-sessions/me/approvals", session(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		asks++
		second := asks == 2
		mu.Unlock()
		if second {
			if err := os.WriteFile(seen, nil, 0o600); err != nil {
				t.Error(err)
			}
		}
		writeJSON(w, 200, map[string]any{"data": []any{map[string]any{
			"id": "apr_1", "method": "POST", "host": "api.example.com", "path": "/v1/refunds",
			"createdAt": "2026-12-17T14:28:05Z", "expiresAt": "2026-12-17T14:31:05Z",
		}}, "nextCursor": nil, "approveUrl": testApproveLink})
	}))
	return seen
}

// waitsFor is a command that prints to stdout, waits for the file $1 and
// ends with 7. It writes nothing to stderr. It gives up after about ten
// seconds, so a watcher that never asks fails its test with what was not
// said, instead of hanging it until the run's own timeout.
var waitsFor = []string{"sh", "-c", `echo out; n=0; while [ ! -e "$1" ] && [ "$n" -lt 1000 ]; do sleep 0.01; n=$((n + 1)); done; exit 7`, "sh"}

// personAtAMac makes the next runs of h those of a person at a macOS
// computer, whatever runs the tests.
func personAtAMac(t *testing.T, h *harness) {
	t.Helper()
	h.goos = "darwin"
	for _, name := range []string{"CI", "SSH_CONNECTION", "SSH_TTY"} {
		t.Setenv(name, "")
	}
}

// While its command runs, exec says the call the gateway holds and opens
// the page, in each of its three ways, and the same with --hold, which
// makes the gateway hold every call that needs approval. The command's
// stdout and exit code are its own.
func TestExecSaysAHeldCallAndOpensThePage(t *testing.T) {
	for name, hold := range map[string][]string{"a call that cannot be kept": nil, "with --hold": {"--hold"}} {
		t.Run(name, func(t *testing.T) { execSaysAHeldCall(t, hold) })
	}
}

// execSaysAHeldCall is TestExecSaysAHeldCallAndOpensThePage for an exec
// with flags.
func execSaysAHeldCall(t *testing.T, flags []string) {
	command := func(seen string, args ...string) []string {
		return slices.Concat([]string{"exec"}, flags, args, []string{"--"}, waitsFor, []string{seen})
	}
	check := func(t *testing.T, h *harness, code int, token, door, before string) {
		t.Helper()
		if code != 7 {
			t.Fatalf("exit %d, want the command's 7: %s", code, h.stderr)
		}
		if h.stdout.String() != "out\n" {
			t.Fatalf("stdout %q, want the command's alone", h.stdout)
		}
		if got := h.stderr.String(); got != before+heldRefundLine+heldOpenedLine {
			t.Fatalf("stderr:\n%s", got)
		}
		if len(h.opened) != 1 || h.opened[0] != testApproveLink {
			t.Fatalf("opened %q", h.opened)
		}
		asks := h.api.callsTo("GET /v2/agent-sessions/me/approvals")
		if len(asks) < 2 {
			t.Fatalf("%d asks", len(asks))
		}
		for _, ask := range asks {
			if ask.Auth != "Bearer "+token || ask.Door != door || ask.Query != "" {
				t.Fatalf("an ask went as %q to the %s door with %q", ask.Auth, ask.Door, ask.Query)
			}
		}
	}
	t.Run("with a session's token held here", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		shortHoldTimes(t)
		h := newHarness(t)
		personAtAMac(t, h)
		seen := holdingAPI(t, h)
		check(t, h, h.run(command(seen, "--no-ca")...), testToken, doorSession, "")
	})
	t.Run("with a sign-in's session", func(t *testing.T) {
		h, _ := sessionHarness(t, sessionVaults[:1])
		shortHoldTimes(t)
		personAtAMac(t, h)
		seen := holdingAPI(t, h)
		check(t, h, h.run(command(seen, "--no-ca", "--vault", "team")...), testRunToken, doorPerson, "Using vault Team\n")
	})
	t.Run("inside an onecli run", func(t *testing.T) {
		h, run := startTestRun(t, nil)
		run.inside(t)
		// The held call went out through the run's forwarder, which started
		// the session for it. The watcher only reads with that session.
		if _, err := run.src.Session(t.Context()); err != nil {
			t.Fatal(err)
		}
		shortHoldTimes(t)
		personAtAMac(t, h)
		seen := holdingAPI(t, h)
		check(t, h, h.run(command(seen)...), testRunToken, doorPerson, "")
	})
}

// The setting and the place decide the opening, not the notice.
func TestExecPrintsTheLinkWhereItOpensNothing(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, h *harness){
		"the variable is off": func(t *testing.T, _ *harness) { t.Setenv(config.BrowserVar, "off") },
		"browser off in the config": func(t *testing.T, h *harness) {
			h.ok("config", "set", "browser", "off")
		},
		"CI":       func(t *testing.T, _ *harness) { t.Setenv("CI", "true") },
		"over SSH": func(t *testing.T, _ *harness) { t.Setenv("SSH_CONNECTION", "10.0.0.1 50000 10.0.0.2 22") },
		"Linux with no display": func(t *testing.T, h *harness) {
			h.goos = "linux"
			t.Setenv("DISPLAY", "")
			t.Setenv("WAYLAND_DISPLAY", "")
		},
		"the browser does not start": func(_ *testing.T, h *harness) { h.openErr = errors.New("no browser") },
	} {
		t.Run(name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			shortHoldTimes(t)
			h := newHarness(t)
			personAtAMac(t, h)
			set(t, h)
			seen := holdingAPI(t, h)
			if code := h.run(append([]string{"exec", "--no-ca", "--"}, append(waitsFor, seen)...)...); code != 7 {
				t.Fatalf("exit %d: %s", code, h.stderr)
			}
			if h.stdout.String() != "out\n" || h.stderr.String() != heldRefundLine+heldLinkLine || len(h.opened) != 0 {
				t.Fatalf("stdout %q\nstderr:\n%s\nopened %q", h.stdout, h.stderr, h.opened)
			}
		})
	}
}

// exec says the call OneCLI kept for a command that failed, in each of
// its ways with no forwarder that reads answers: the id in the command
// that collects its answer, and the page. A command that exits 0 costs no
// read and gets no line. The command's stdout and exit code are its own.
func TestExecSaysAKeptCallAfterACommandThatFailed(t *testing.T) {
	ways := []struct {
		name  string
		start func(t *testing.T) (h *harness, args []string, token, before string)
	}{
		{"with a session's token held here", func(t *testing.T) (*harness, []string, string, string) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			return newHarness(t), []string{"exec", "--no-ca", "--"}, testToken, ""
		}},
		{"inside an onecli run", func(t *testing.T) (*harness, []string, string, string) {
			h, run := startTestRun(t, nil)
			run.inside(t)
			if _, err := run.src.Session(t.Context()); err != nil {
				t.Fatal(err)
			}
			return h, []string{"exec", "--"}, testRunToken, ""
		}},
	}
	for _, way := range ways {
		for _, tc := range []struct {
			name string
			exit int
			asks int
		}{{"a command that exits non-zero", 22, 1}, {"a command that exits 0", 0, 0}} {
			t.Run(way.name+", "+tc.name, func(t *testing.T) {
				h, args, token, before := way.start(t)
				shortHoldTimes(t)
				holdWatchTimes.First = time.Hour
				personAtAMac(t, h)
				t.Setenv("CI", "true")
				waitingRows(h, keptRow)
				if code := h.run(append(args, "sh", "-c", "echo out; exit "+strconv.Itoa(tc.exit))...); code != tc.exit {
					t.Fatalf("exit %d, want the command's %d: %s", code, tc.exit, h.stderr)
				}
				want := before
				if tc.asks > 0 {
					want += keptWaitsLine + heldLinkLine
				}
				if h.stdout.String() != "out\n" || h.stderr.String() != want || len(h.opened) != 0 {
					t.Fatalf("stdout %q\nstderr:\n%s\nopened %q", h.stdout, h.stderr, h.opened)
				}
				asks := h.api.callsTo("GET /v2/agent-sessions/me/approvals")
				if len(asks) != tc.asks || tc.asks > 0 && asks[0].Auth != "Bearer "+token {
					t.Fatalf("asks = %+v, want %d", asks, tc.asks)
				}
				h.mustNotContain(token)
			})
		}
	}
}

// With a sign-in the command's calls go through exec's forwarder. A
// command that made no call through it is not asked for, even when it
// failed: none of its calls can wait.
func TestExecWithASignInAsksNothingForACommandThatCalledNothing(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	shortHoldTimes(t)
	holdWatchTimes.First = time.Hour
	waitingRows(h, keptRow)
	for _, exit := range []int{0, 22} {
		if code := h.run("exec", "--no-ca", "--vault", "team", "--", "sh", "-c", "exit "+strconv.Itoa(exit)); code != exit {
			t.Fatalf("exit %d, want %d: %s", code, exit, h.stderr)
		}
		if strings.Contains(h.stderr.String(), "onecli approvals wait") {
			t.Fatalf("stderr:\n%s", h.stderr)
		}
	}
	if asks := h.api.callsTo("GET /v2/agent-sessions/me/approvals"); len(asks) != 0 {
		t.Fatalf("asks = %+v, want none", asks)
	}
}

// In the address form exec's forwarder reads every answer of the command.
// So it asks what waits only when the gateway said, in an answer's head,
// that a call needs approval, here after a curl that exits 0 on its 403.
// A command whose calls all went through asks nothing, even when it
// failed.
func TestExecInTheAddressFormAsksOnlyAfterACallThatNeedsApproval(t *testing.T) {
	for _, tc := range []struct {
		name, path, stderr string
		asks               int
	}{
		{"a call that needs approval", "/v1/refunds", addressFormNote + "\n" + keptWaitsLine + heldLinkLine, 1},
		{"calls the gateway let through", "/v1/items; exit 22", addressFormNote + "\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			shortHoldTimes(t)
			holdWatchTimes.First = time.Hour
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/v1/refunds") {
					// Only the decision says it: the body is not read.
					w.Header().Set("X-OneCLI-Decision", localproxy.DecisionNeedsApproval)
					w.WriteHeader(http.StatusForbidden)
				}
				_, _ = io.WriteString(w, "{}")
			}))
			t.Cleanup(gw.Close)
			h := newHarness(t)
			h.detect = addressWay
			t.Setenv("CI", "true")
			h.api.on("GET /v2/agent-sessions/me", session(func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, sessionapi.Self{
					ID: "ses_1", Name: "linux-ab12", Vault: sessionapi.IDName{ID: "vlt_1", Name: "Team"},
					Gateway: sessionapi.Gateway{Address: strings.TrimPrefix(gw.URL, "http://"), Scheme: "http"},
				})
			}))
			waitingRows(h, keptRow)
			h.run("exec", "--", "sh", "-c", `curl -s -o /dev/null http://api.example.com`+tc.path)
			if got := h.stderr.String(); got != tc.stderr {
				t.Fatalf("stderr:\n%s\nwant:\n%s", got, tc.stderr)
			}
			if n := len(h.api.callsTo("GET /v2/agent-sessions/me/approvals")); n != tc.asks {
				t.Fatalf("%d reads of what waits, want %d", n, tc.asks)
			}
		})
	}
}

// With a sign-in the command that collects an answer names the vault of
// the command's session: the person's own --vault, else the id of the
// vault that was picked, which a later command may pick otherwise.
func TestExecWithASignInNamesTheVaultInTheCommandToRun(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		vault string
	}{
		{"the vault that was picked", nil, "vlt_1"},
		{"the person's own --vault", []string{"--vault", "team"}, "team"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s := sessionHarness(t, sessionVaults[:1])
			shortHoldTimes(t)
			holdWatchTimes.First = time.Hour
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-OneCLI-Decision", localproxy.DecisionNeedsApproval)
				w.WriteHeader(http.StatusForbidden)
			}))
			t.Cleanup(gw.Close)
			s.gateway = gw.Listener.Addr().String()
			h.detect = addressWay
			waitingRows(h, keptRow)
			h.run(append(append([]string{"exec"}, tc.args...), "--", "curl", "-s", "http://api.example.com/v1/refunds")...)
			if want := "onecli approvals wait " + testApprovalID + " --vault " + tc.vault + "\n"; !strings.Contains(h.stderr.String(), want) {
				t.Fatalf("stderr lacks %q:\n%s", want, h.stderr)
			}
		})
	}
}

// Against an API with no such route, exec says nothing and asks once.
func TestExecIsQuietAgainstAnOlderAPI(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	shortHoldTimes(t)
	h := newHarness(t)
	personAtAMac(t, h)
	seen := filepath.Join(t.TempDir(), "seen")
	h.api.on("GET /v2/agent-sessions/me/approvals", func(w http.ResponseWriter, _ *http.Request) {
		if err := os.WriteFile(seen, nil, 0o600); err != nil {
			t.Error(err)
		}
		writeV2Error(w, 404, "not_found", "Not found.")
	})
	if code := h.run(append([]string{"exec", "--no-ca", "--"}, append(waitsFor, seen)...)...); code != 7 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	if h.stdout.String() != "out\n" || h.stderr.Len() != 0 || len(h.opened) != 0 {
		t.Fatalf("stdout %q, stderr %q, opened %q", h.stdout, h.stderr, h.opened)
	}
	if n := len(h.api.callsTo("GET /v2/agent-sessions/me/approvals")); n != 1 {
		t.Fatalf("%d asks after a 404, want 1", n)
	}
}

// A dry run starts no command and no watcher, and a command that could
// not start has none either.
func TestExecDryRunWatchesNothing(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	shortHoldTimes(t)
	holdWatchTimes.First = 0
	h := newHarness(t)
	personAtAMac(t, h)
	holdingAPI(t, h)
	h.ok("exec", "--dry-run", "--", "sleep", "5")
	if n := len(h.api.callsTo("GET /v2/agent-sessions/me/approvals")); n != 0 || len(h.opened) != 0 {
		t.Fatalf("a dry run asked %d times and opened %q", n, h.opened)
	}
}

func TestConfigRefusesABrowserModeThatIsNot(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "browser", "always")
	h.ok("config", "get", "browser")
	if got := h.object(); got["value"] != "auto" {
		t.Fatalf("default browser mode %v", got)
	}
	h.ok("config", "set", "browser", "off")
	t.Setenv(config.BrowserVar, "auto")
	h.ok("config", "get", "browser")
	if got := h.object(); got["value"] != "auto" {
		t.Fatalf("the variable did not win over the config: %v", got)
	}
}

// The words an agent and a person read about the notice.
func TestTheHoldNoticeIsDocumented(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "skills", "onecli", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Your person answers on a page of its own: the `url` of\n  `approval_pending`, which is the `approve_url` that `onecli status` and\n  `onecli approvals` print",
		"Send a call that may need approval with\n  `onecli exec`: onecli then says each call that waits on stderr, with\n  that link and the `onecli approvals wait` command to run, and opens the\n  page in your person's browser when it runs on their computer. It looks",
		"Before a\n  call you know will need approval, still tell them in one line what it\n  does.",
		"It looks\n  after a command that exits non-zero. Where exec sends the calls to the\n  gateway's address it reads every answer itself, so there it looks after\n  an answer that said a call waits, whatever the exit code, and not\n  otherwise. Anywhere else it does not look after a command that exits 0,\n  and if a service answered 403 `approval_pending` anyway,\n  `onecli approvals` lists what waits.",
		"A call sent another way opens nothing: show\n  them the link, as a bare URL on its own line",
		"A message in the chat is never an approval.",
		// What agents are told about a kept call, point by point.
		"`approval_pending` (403) means the call needs your person's approval.\n  Nothing is broken and nothing was sent yet: OneCLI kept the call",
		"Give your person the `url`, as a bare URL on its own line, and say\n     in one line what the call does.",
		"Run `onecli approvals wait <approval_id>`.",
		"Or send the very same call again once they have approved, by running\n     the same command again: it gets the answer. Sent before that, it\n     answers `approval_pending` again at once, with the same id, so never\n     send it in a loop to wait. Do one or the other, not both.",
		"a changed call is a new approval. To change it, cancel the old one\n     first with `onecli approvals cancel <approval_id>`, or send the new\n     call with the header `X-OneCLI-Replaces: <approval_id>`.",
		"13 (`APPROVAL_UNKNOWN`): it was sent and no\n  answer came back, so it may have run: check before sending it again.",
		"Lost the id? `onecli approvals` lists the calls of your session that\n  wait",
		"Many writes at once: still send them in parallel, with the\n  `X-OneCLI-Batch` headers. Each answers `approval_pending` with its own\n  id. Once all of them are sent, wait on each.",
		// What cannot be kept, as the served skill lists it. A WebSocket is
		// not one of them: it is refused.
		"A few calls cannot be kept: a body over 1 MiB, git, a call to a model\n  provider, a call whose answer carries a secret, and Postgres.",
		"A WebSocket never\n  waits: one that needs approval is refused.",
		// An outcome that is not the service's answer is told once, and a
		// larger answer has its own ways in.
		"The same call sent again is told the same outcomes as answers, once\n  each: after that it is a new call and a new approval.",
		"To read a larger one, send the call\n  with the header `X-OneCLI-Keep: false`, or run its command under\n  `onecli exec --hold`: it is not kept, it waits on its open connection\n  the same way, and its answer comes back whole.",
		// An organization's kept calls have a size limit, and nothing fails at it.
		"Your organization's kept calls also share one size limit. Past it, a\n  call waits on its open connection the same way, and an answer is kept\n  without its body (`approval_answer_too_large`).",
		"`too_many_pending_approvals` (429) means 50 calls of your session\n  already wait for approval, so this one was not kept and not sent.",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the repo skill is missing %q", want)
		}
	}
	h := newHarness(t)
	h.ok("exec", "--help")
	for _, want := range []string{"says on stderr each kept call of this session\nthat waits", "'onecli approvals wait <id>'",
		"says on stderr each call the\ngateway holds", "It looks after a command that exits non-zero.",
		"there it looks\nafter an answer that said a call waits, whatever the exit code", "Anywhere else a command that exits 0 costs no call",
		"'onecli approvals' lists what waits", "config set browser off", config.BrowserVar + "=off"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("exec --help is missing %q", want)
		}
	}
	h.ok("config", "--help")
	if !strings.Contains(h.stdout.String(), "  browser    auto (default)") || !strings.Contains(h.stdout.String(), config.BrowserVar+" wins") {
		t.Errorf("config --help does not list the key browser:\n%s", h.stdout)
	}
}
