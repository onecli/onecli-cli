package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// A call the gateway holds for a person's approval looks, from the
// command that made it, like a call that hangs: curl prints nothing until
// the person answers or the hold runs out. So while the command of
// `onecli exec` runs, onecli asks the API which calls of its session the
// gateway holds, says each one on the command's stderr with the page
// where the person answers, and opens that page when a person can be at
// this computer. An agent that never ran `onecli check` is covered too.

// holdTimes are when the watcher asks and how long it remembers a page.
type holdTimes struct {
	// First is the wait before the first ask, so a command that ends fast
	// asks nothing.
	First time.Duration
	// Fast is the wait between asks for the first FastFor of the command,
	// and Slow the wait after that.
	Fast, FastFor, Slow time.Duration
	// Ask is the longest one ask may take.
	Ask time.Duration
	// Reopen is how long a page stays opened while a call it was opened
	// for still waits: within it no onecli on this computer opens that
	// page again. Burst is the part of it in which nothing opens the page
	// again, whatever waits. Forget is when a page's entry is dropped.
	Burst, Reopen, Forget time.Duration
	// Leave is the longest exec waits for the watcher once the command
	// ended. A hold, a lock or a browser never keeps exec alive.
	Leave time.Duration
}

// holdWatchTimes are the times of a real run. Tests set shorter ones.
var holdWatchTimes = holdTimes{
	First: 1500 * time.Millisecond,
	Fast:  2 * time.Second, FastFor: 4 * time.Minute, Slow: 10 * time.Second,
	Ask:   5 * time.Second,
	Burst: 5 * time.Second, Reopen: time.Minute, Forget: 10 * time.Minute,
	Leave: 250 * time.Millisecond,
}

// maxHeldSaid bounds the calls one command is told about, so an API that
// names new ones without end cannot fill a log.
const maxHeldSaid = 50

// The state file of the pages opened, and its lock, in config.UpdateDir.
const (
	holdPagesFile = "approve-pages.json"
	holdPagesLock = "approve-pages.lock"
)

// heldAsk reads the calls the gateway holds for the session of one
// command. errHoldAskSkipped says it had nothing to ask with this time.
type heldAsk func(ctx context.Context) (sessionapi.Waiting, error)

// errHoldAskSkipped is the answer of an ask that was not made. It is not
// a failure and not an answer: nothing is said and no count changes.
var errHoldAskSkipped = errors.New("no ask was made")

// holdWatch tells the person of a command about the calls the gateway
// holds for them. It writes to the command's stderr and nowhere else.
type holdWatch struct {
	ask heldAsk
	w   io.Writer
	// open opens a link in the browser, and mode says whether it may.
	open func(string) error
	mode config.BrowserMode
	// getenv and goos say whether a person can be at this computer.
	getenv func(string) string
	goos   string
	// dir holds the state file. "" opens nothing.
	dir   string
	now   func() time.Time
	times holdTimes

	// said are the ids of the calls already told, and pageSaid is when
	// this command last said the page. Only run touches them.
	said     map[string]bool
	pageSaid time.Time

	// stopped is set when the command ended: no line is started after it.
	// A line being written then is not waited for longer than Leave, since
	// a stderr nobody reads can block a write for good.
	stopped atomic.Bool
}

// watchHolds starts the watcher for a command that has started and writes
// to stderr, and returns what stops it once the command ended. It never fails: a
// watcher that cannot ask says nothing.
func (f *Factory) watchHolds(ask heldAsk, stderr io.Writer) (stop func()) {
	if ask == nil {
		return func() {}
	}
	dir, _ := config.UpdateDir()
	h := &holdWatch{
		ask: ask, w: stderr, open: f.OpenBrowser, mode: config.Browser(),
		getenv: f.Getenv, goos: f.GOOS, dir: dir, now: time.Now, times: holdWatchTimes,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.run(ctx)
	}()
	return func() {
		cancel()
		h.stopped.Store(true)
		leave := time.NewTimer(h.times.Leave)
		defer leave.Stop()
		select {
		case <-done:
		case <-leave.C:
		}
	}
}

// run asks until ctx ends or the API says this session's calls cannot be
// read. A 4xx says that (an older API, a machine's session, a token that
// stopped) and stops the watcher for good. A 408 and a 429 do not: a
// proxy gave up waiting, or the API only asks for fewer calls, so each is
// a failure like a 5xx or no answer. A failure is never read as nothing
// held: the watcher asks again, later with each failure in a row
// (holdTimes.next).
func (h *holdWatch) run(ctx context.Context) {
	started := h.now()
	timer := time.NewTimer(h.times.First)
	defer timer.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		askCtx, cancel := context.WithTimeout(ctx, h.times.Ask)
		held, err := h.ask(askCtx)
		cancel()
		if ctx.Err() != nil {
			return
		}
		switch e, isAPI := errors.AsType[*sessionapi.Error](err); {
		case err == nil:
			failures = 0
			h.tell(held)
		case errors.Is(err, errHoldAskSkipped):
		case isAPI && e.StatusCode >= 400 && e.StatusCode < 500 &&
			e.StatusCode != http.StatusRequestTimeout && e.StatusCode != http.StatusTooManyRequests:
			return
		default:
			failures++
		}
		timer.Reset(h.times.next(h.now().Sub(started), failures))
	}
}

// next is the wait before the next ask, elapsed into the command and
// after failures asks in a row that failed: Fast, Slow after FastFor, and
// after a failure twice the wait of the one before, up to Slow.
func (t holdTimes) next(elapsed time.Duration, failures int) time.Duration {
	wait := t.Fast
	if elapsed >= t.FastFor {
		wait = t.Slow
	}
	if failures > 0 {
		wait = max(wait, min(t.Fast<<min(failures, 16), t.Slow))
	}
	return wait
}

// tell says the held calls of one answer not said yet, and after the
// first line the page where the person answers (tellPage). New calls
// with one METHOD host/path are one line with their number: commands that
// run together hold the same call several times, and each would print the
// same line for each. Lines come in the order the API gave the calls.
func (h *holdWatch) tell(held sessionapi.Waiting) {
	if h.said == nil {
		h.said = map[string]bool{}
	}
	var order []string
	count := map[string]int{}
	for _, call := range held.Calls {
		if h.said[call.ID] {
			continue
		}
		if len(h.said) >= maxHeldSaid {
			break
		}
		h.said[call.ID] = true
		what := heldWhat(call)
		if count[what] == 0 {
			order = append(order, what)
		}
		count[what]++
	}
	link := approveLink(held.ApproveURL)
	for i, what := range order {
		h.say(heldLine(what, count[what]))
		if i == 0 && link != "" {
			h.tellPage(link, spanOf(held.Calls))
		}
	}
}

// tellPage opens the page when it may, and says where it is. A browser
// that does not start is not an error: the link is still there. Where
// nothing opens, the link is said once a Reopen at most: the command's
// output already holds it.
func (h *holdWatch) tellPage(link string, span heldSpan) {
	now := h.now()
	if h.mayOpen(link, span) && h.open(link) == nil {
		h.pageSaid = now
		h.say("onecli: opened the page where your person approves or denies: " + link)
		return
	}
	if !h.pageSaid.IsZero() && now.Sub(h.pageSaid).Abs() < h.times.Reopen {
		return
	}
	h.pageSaid = now
	h.say("onecli: your person approves or denies at: " + link)
}

// mayOpen reports whether this watcher opens link, a link that passed
// approveLink, for calls that began to wait over span. The claim comes
// last: it is the one check that writes.
func (h *holdWatch) mayOpen(link string, span heldSpan) bool {
	if h.open == nil || h.mode != config.BrowserAuto || !personHere(h.getenv, h.goos) {
		return false
	}
	return !h.stopped.Load() && claimPage(h.dir, link, span, h.now(), h.times)
}

// say writes one line whole, in one write, never coloured: the command's
// stderr may be an agent's log, and the command writes to it too.
func (h *holdWatch) say(line string) {
	if !h.stopped.Load() {
		_, _ = io.WriteString(h.w, line+"\n")
	}
}

// personHere reports whether a person can be at this computer to see a
// browser: not in CI and not over SSH. Off macOS and Windows a display
// is needed too: without one, xdg-open may start a browser inside the
// terminal, over the command's own output.
func personHere(getenv func(string) string, goos string) bool {
	for _, name := range []string{"CI", "SSH_CONNECTION", "SSH_TTY"} {
		if getenv(name) != "" {
			return false
		}
	}
	if goos == "darwin" || goos == "windows" {
		return true
	}
	return getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
}

// heldSpan is when the calls of one answer began to wait, by the API's
// clock: the oldest and the newest. Zero: no call of the answer says.
type heldSpan struct{ oldest, newest time.Time }

// spanOf reads the span of calls. A time that does not read is left out.
func spanOf(calls []sessionapi.WaitingCall) heldSpan {
	var span heldSpan
	for _, call := range calls {
		at, err := time.Parse(time.RFC3339, call.CreatedAt)
		if err != nil {
			continue
		}
		if span.oldest.IsZero() || at.Before(span.oldest) {
			span.oldest = at
		}
		if at.After(span.newest) {
			span.newest = at
		}
	}
	return span
}

// pageNote is what the state file keeps of one page: when an onecli on
// this computer last opened it, by this computer's clock, and the newest
// call that waited when one last told of it, by the API's clock. The two
// clocks are never compared.
type pageNote struct {
	At   time.Time `json:"at"`
	Seen time.Time `json:"seen"`
}

// due reports whether the page of n is opened again at now, for calls
// that began to wait over span.
//
// Never inside Burst of its last opening: commands that start together
// see their calls a moment apart and open one page, and a person who
// answered a moment ago still has the page in front of them. After that,
// when every call that waits now began after the newest one the page was
// last told of: what it showed was answered or ran out, and its person
// may have closed it. And in any case a Reopen after its last opening,
// though a call it was opened for still waits.
func (n pageNote) due(span heldSpan, now time.Time, times holdTimes) bool {
	// A command that waited for the lock reads a time just after its own,
	// so a time ahead of the clock counts as much as one behind it.
	since := now.Sub(n.At).Abs()
	if since < times.Burst {
		return false
	}
	if since >= times.Reopen {
		return true
	}
	return !span.oldest.IsZero() && !n.Seen.IsZero() && span.oldest.After(n.Seen)
}

// claimPage reports whether the caller is the one to open link now, for
// calls that began to wait over span (pageNote.due). It notes the opening
// before the browser starts, under the file's lock, so commands that run
// together open one page. A claim that is refused still notes the newest
// call it saw: the page that is open shows it. An entry older than
// times.Forget is dropped. Where the note cannot be kept nothing is
// opened: a page for every command is worse than a link to follow.
func claimPage(dir, link string, span heldSpan, now time.Time, times holdTimes) bool {
	if dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return false
	}
	release, err := filelock.Acquire(filepath.Join(dir, holdPagesLock))
	if err != nil {
		return false
	}
	defer release()
	pages := map[string]pageNote{}
	if data, err := os.ReadFile(filepath.Join(dir, holdPagesFile)); err == nil {
		// A file that does not read is started again.
		if json.Unmarshal(data, &pages) != nil || pages == nil {
			pages = map[string]pageNote{}
		}
	}
	for key, note := range pages {
		if now.Sub(note.At).Abs() > times.Forget {
			delete(pages, key)
		}
	}
	// The link names a vault and a session: the file keeps its hash.
	sum := sha256.Sum256([]byte(link))
	key := hex.EncodeToString(sum[:])
	note, noted := pages[key]
	opens := !noted || note.due(span, now, times)
	if opens {
		note = pageNote{At: now.UTC()}
	}
	if span.newest.After(note.Seen) {
		note.Seen = span.newest.UTC()
	}
	pages[key] = note
	data, err := json.Marshal(pages)
	if err != nil {
		return false
	}
	return filelock.WriteFile(dir, holdPagesFile, data) == nil && opens
}

// heldMethodRE is a method worth showing. Anything else is left out.
var heldMethodRE = regexp.MustCompile(`^[A-Z]{1,10}$`)

// The longest host and path a line shows. A host name has at most 253
// characters.
const (
	heldHostMax = 253
	heldPathMax = 80
)

// heldWhat is how a line names one held call: METHOD host/path, the path
// without its query and the host without its default port, as the
// dashboard shows it. Every part comes from a server, so none can end the
// line, move the cursor or run on without end.
func heldWhat(call sessionapi.WaitingCall) string {
	path, _, _ := strings.Cut(call.Path, "?")
	what := firstRunes(output.Clean(bareHost(call.Host)), heldHostMax) + firstRunes(output.Clean(path), heldPathMax)
	if heldMethodRE.MatchString(call.Method) {
		what = call.Method + " " + what
	}
	return strings.TrimSpace(what)
}

// bareHost is host without the port a scheme implies (:443, :80). The
// gateway names a call it holds by the host and port it was asked for.
func bareHost(host string) string {
	for _, port := range []string{":443", ":80"} {
		if bare, ok := strings.CutSuffix(host, port); ok {
			return bare
		}
	}
	return host
}

// heldLine is the line for n new held calls that heldWhat names what.
func heldLine(what string, n int) string {
	head := "onecli: the gateway holds a call for your person's approval"
	if n > 1 {
		head = "onecli: the gateway holds " + strconv.Itoa(n) + " calls for your person's approval"
	}
	if what == "" {
		return head
	}
	return head + ": " + what
}

// lockedWriter makes each write to w one step, for a stream that is not
// a file.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// firstRunes is s cut to its first n characters.
func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
