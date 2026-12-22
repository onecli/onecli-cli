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
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// A call that needs a person's approval is kept by OneCLI: the gateway
// answers it at once with 403 approval_pending, and the command that made
// it ends. A call that cannot be kept (a large body, git, a model
// provider, an answer that carries a secret, Postgres) is held instead,
// and looks from its command like a call that hangs: curl prints nothing
// until the person answers or the hold runs out. So `onecli exec` asks
// the API which calls of its session wait, while its command runs and,
// with a reason to think one was refused, once more when it ended. It says
// each one on the command's stderr with the page where the person answers,
// a kept call with the command that collects its answer, and opens that
// page when a person can be at this computer. An agent that never ran
// `onecli check` is covered too.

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
	// Leave is the longest exec waits, once the command ended, for a line
	// the watcher is writing, and Last the longest the ask made then may
	// take. An API that is slow, a lock or a browser never keeps exec
	// alive for longer than Last and twice Leave.
	Leave, Last time.Duration
}

// holdWatchTimes are the times of a real run. Tests set shorter ones.
var holdWatchTimes = holdTimes{
	First: 1500 * time.Millisecond,
	Fast:  2 * time.Second, FastFor: 4 * time.Minute, Slow: 10 * time.Second,
	Ask:   5 * time.Second,
	Burst: 5 * time.Second, Reopen: time.Minute, Forget: 10 * time.Minute,
	Leave: 250 * time.Millisecond, Last: 2 * time.Second,
}

// maxHeldSaid bounds the calls one command is told about, so an API that
// names new ones without end cannot fill a log.
const maxHeldSaid = 50

// The state file of the pages opened, and its lock, in config.UpdateDir.
const (
	holdPagesFile = "approve-pages.json"
	holdPagesLock = "approve-pages.lock"
)

// heldAsk reads the calls that wait for the person of the session of one
// command. errHoldAskSkipped says it had nothing to ask with this time.
type heldAsk func(ctx context.Context) (sessionapi.Waiting, error)

// errHoldAskSkipped is the answer of an ask that was not made. It is not
// a failure and not an answer: nothing is said and no count changes.
var errHoldAskSkipped = errors.New("no ask was made")

// holdWatch tells the person of a command about the calls that wait for
// them. It writes to the command's stderr and nowhere else.
type holdWatch struct {
	ask heldAsk
	w   io.Writer
	// vault is the --vault of the command, "" for none: the command that
	// collects a kept call's answer takes the same.
	vault string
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

	// stopped is set when exec no longer waits for the watcher: no line is
	// started after it. A line being written is not waited for longer than
	// Leave, since a stderr nobody reads can block a write for good.
	stopped atomic.Bool
}

// callsSeen is what exec's forwarder saw of the answers to its command's
// calls. nil: the command reached the gateway with no forwarder of this
// process in between, and nothing was seen.
type callsSeen struct {
	// all says the forwarder reads the head of every answer: it does in
	// the address form. Through the proxy a tunnel carries the gateway's
	// answers to the command alone.
	all bool
	// unread is set once a tunnel opened, and approval once an answer
	// that was read said its call needs approval.
	unread, approval atomic.Bool
}

// through makes srv tell what it sees of the command's calls.
func (c *callsSeen) through(srv *localproxy.Server) {
	c.all = srv.Address != nil
	srv.Tunnelled = func() { c.unread.Store(true) }
	srv.Decided = func(decision string) {
		if decision == localproxy.DecisionNeedsApproval {
			c.approval.Store(true)
		}
	}
}

// mayWait reports whether there is a reason to think a call of the
// command waits for approval now, for a command that failed (it exited
// non-zero) or not. Where every answer was read, the reason is an answer
// that said so, whatever the exit code: only the gateway's decision in
// its head is read for it, never a body. Anywhere else it is a command
// that failed, having made a call whose answer went unread. There a
// command that succeeded is not asked for: it either showed the gateway's
// answer, which names the page and the command to run, or chose to go on
// without it.
func (c *callsSeen) mayWait(failed bool) bool {
	switch {
	case c == nil:
		return failed
	case c.all:
		return c.approval.Load()
	}
	return failed && (c.unread.Load() || c.approval.Load())
}

// watchHolds starts the watcher for a command that has started and writes
// to stderr, and returns what is called once the command ended, with
// whether it failed: the watcher then asks one last time and says the
// kept calls that wait, when seen gives a reason to (callsSeen.mayWait).
// vault is the vault the command that collects an answer names
// (execOptions.waitVault). It never fails: a watcher that cannot
// ask says nothing.
func (f *Factory) watchHolds(ask heldAsk, stderr io.Writer, vault string, seen *callsSeen) (ended func(failed bool)) {
	if ask == nil {
		return func(bool) {}
	}
	dir, _ := config.UpdateDir()
	h := &holdWatch{
		ask: ask, w: stderr, vault: vault, open: f.OpenBrowser, mode: config.Browser(),
		getenv: f.Getenv, goos: f.GOOS, dir: dir, now: time.Now, times: holdWatchTimes,
	}
	ctx, cancel := context.WithCancel(context.Background())
	ran, done := make(chan struct{}), make(chan struct{})
	// commandFailed is written before ctx ends and read after run saw it end.
	var commandFailed bool
	go func() {
		defer close(done)
		readable := h.run(ctx)
		close(ran)
		if readable && seen.mayWait(commandFailed) {
			h.last()
		}
	}()
	return func(failed bool) {
		commandFailed = failed
		cancel()
		if !arrives(ran, h.times.Leave) || !arrives(done, h.times.Last+h.times.Leave) {
			h.stopped.Store(true)
		}
	}
}

// arrives waits for done, for no longer than limit, and reports whether
// it came.
func arrives(done <-chan struct{}, limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

// refusedForGood reports whether the API's refusal of a session's read is
// its answer the next time too: a 4xx (an older API, a token that
// stopped, a call that is not there). A 408 and a 429 are not: a proxy
// gave up waiting, or the API only asks for fewer calls, so each is a
// failure for now, like a 5xx or no answer.
func refusedForGood(e *sessionapi.Error) bool {
	return e.StatusCode >= 400 && e.StatusCode < 500 &&
		e.StatusCode != http.StatusRequestTimeout && e.StatusCode != http.StatusTooManyRequests
}

// run asks while the command runs, until ctx ends. It reports whether the
// session's calls can still be read then: an API that refused for good
// (refusedForGood) stops the watcher at once, and is not asked again. A
// failure for now is never read as nothing waiting: the watcher asks
// again, later with each failure in a row (holdTimes.next).
func (h *holdWatch) run(ctx context.Context) (readable bool) {
	started := h.now()
	timer := time.NewTimer(h.times.First)
	defer timer.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return true
		case <-timer.C:
		}
		askCtx, cancel := context.WithTimeout(ctx, h.times.Ask)
		waiting, err := h.ask(askCtx)
		cancel()
		if ctx.Err() != nil {
			return true
		}
		switch e, refused := errors.AsType[*sessionapi.Error](err); {
		case err == nil:
			failures = 0
			h.tell(waiting, false)
		case errors.Is(err, errHoldAskSkipped):
		case refused && refusedForGood(e):
			return false
		default:
			failures++
		}
		timer.Reset(h.times.next(h.now().Sub(started), failures))
	}
}

// last asks once more when the command ended, and says the kept calls
// that wait: a kept call ends its command at once, often before the first
// ask of run. It is made only with a reason to (callsSeen.mayWait), so a
// command that gave none costs no call. An ask that fails says nothing.
func (h *holdWatch) last() {
	ctx, cancel := context.WithTimeout(context.Background(), h.times.Last)
	defer cancel()
	if waiting, err := h.ask(ctx); err == nil {
		h.tell(waiting, true)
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

// waitingNote is one line about calls that wait: a kept call, or the held
// calls of one METHOD host/path.
type waitingNote struct {
	what string
	// id and state are a kept call's. "": held calls, n of them.
	id, state string
	n         int
}

// tell says the waiting calls of one answer not said yet, and after the
// first line the page where the person answers (tellPage). A kept call is
// one line with the command that collects its answer. New held calls with
// one METHOD host/path are one line with their number: commands that run
// together hold the same call several times, and each would print the
// same line for each. Once the command ended, its held calls are not
// said: they ended with its connections. Lines come in the order the API
// gave the calls.
func (h *holdWatch) tell(waiting sessionapi.Waiting, ended bool) {
	if h.said == nil {
		h.said = map[string]bool{}
	}
	var notes []*waitingNote
	held := map[string]*waitingNote{}
	for _, call := range waiting.Calls {
		if h.said[call.ID] {
			continue
		}
		if len(h.said) >= maxHeldSaid {
			break
		}
		h.said[call.ID] = true
		what := heldWhat(call)
		switch {
		case call.Kept && approvalIDRE.MatchString(call.ID):
			notes = append(notes, &waitingNote{what: what, id: call.ID, state: call.State})
		case call.Kept:
			// An id no command takes: there is nothing to collect it with.
		case ended:
			// It was held on a connection of the command, and ended with it.
		case held[what] != nil:
			held[what].n++
		default:
			held[what] = &waitingNote{what: what, n: 1}
			notes = append(notes, held[what])
		}
	}
	link := approveLink(waiting.ApproveURL)
	for i, note := range notes {
		h.say(note.line(h.vault))
		if i == 0 && link != "" {
			h.tellPage(link, spanOf(waiting.Calls))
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

// line is the note as one line. A kept call's ends with the command that
// collects its answer, for an agent to run as it is.
func (n waitingNote) line(vault string) string {
	var head, tail string
	switch {
	case n.id == "" && n.n > 1:
		head = "onecli: the gateway holds " + strconv.Itoa(n.n) + " calls for your person's approval"
	case n.id == "":
		head = "onecli: the gateway holds a call for your person's approval"
	case n.state == sessionapi.StateSending:
		head = "onecli: your person approved a call, and OneCLI is sending it"
		tail = ". Get its answer: " + approvalWaitCommand(n.id, vault)
	default:
		head = "onecli: a call waits for your person's approval, and nothing was sent yet"
		tail = ". Once they approve, get its answer: " + approvalWaitCommand(n.id, vault)
	}
	if n.what != "" {
		head += ": " + n.what
	}
	return head + tail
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
