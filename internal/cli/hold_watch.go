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
	// Reopen is how long a page stays opened: within it no onecli on this
	// computer opens that page again. Forget is when its entry is dropped.
	Reopen, Forget time.Duration
	// Leave is the longest exec waits for the watcher once the command
	// ended. A hold, a lock or a browser never keeps exec alive.
	Leave time.Duration
}

// holdWatchTimes are the times of a real run. Tests set shorter ones.
var holdWatchTimes = holdTimes{
	First: 1500 * time.Millisecond,
	Fast:  2 * time.Second, FastFor: 4 * time.Minute, Slow: 10 * time.Second,
	Ask:    5 * time.Second,
	Reopen: time.Minute, Forget: 10 * time.Minute,
	Leave: 250 * time.Millisecond,
}

// holdFailures is how many asks in a row may fail before the watcher
// stops for good.
const holdFailures = 3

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
type heldAsk func(ctx context.Context) (sessionapi.Held, error)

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

	// said are the ids of the calls already told. Only run touches it,
	// and linkSaid.
	said     map[string]bool
	linkSaid bool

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

// run asks until ctx ends, the API says this session's calls cannot be
// read, or holdFailures asks in a row failed another way. A 4xx is the
// first kind (an older API, a machine's session, a token that stopped)
// and stops the watcher for good. A 429 is not: the API only asks for
// fewer calls, so it counts as a failure like a 5xx or no answer.
func (h *holdWatch) run(ctx context.Context) {
	started := time.Now()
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
		case isAPI && e.StatusCode >= 400 && e.StatusCode < 500 && e.StatusCode != http.StatusTooManyRequests:
			return
		default:
			if failures++; failures >= holdFailures {
				return
			}
		}
		next := h.times.Fast
		if time.Since(started) >= h.times.FastFor {
			next = h.times.Slow
		}
		timer.Reset(next)
	}
}

// tell says the held calls of one answer not said yet, and after the
// first line the page where the person answers, once. New calls with one
// METHOD host/path are one line with their number: commands that run
// together hold the same call several times, and each would print the
// same line for each. Lines come in the order the API gave the calls.
func (h *holdWatch) tell(held sessionapi.Held) {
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
	for _, what := range order {
		h.say(heldLine(what, count[what]))
		if link != "" && !h.linkSaid {
			h.linkSaid = true
			h.tellPage(link)
		}
	}
}

// tellPage opens the page when it may, and says where it is either way. A
// browser that does not start is not an error: the link is still there.
func (h *holdWatch) tellPage(link string) {
	if h.mayOpen(link) && h.open(link) == nil {
		h.say("onecli: opened the page where your person approves or denies: " + link)
		return
	}
	h.say("onecli: your person approves or denies at: " + link)
}

// mayOpen reports whether this watcher opens link, a link that passed
// approveLink. The claim comes last: it is the one check that writes.
func (h *holdWatch) mayOpen(link string) bool {
	if h.open == nil || h.mode != config.BrowserAuto || !personHere(h.getenv, h.goos) {
		return false
	}
	return !h.stopped.Load() && claimPage(h.dir, link, h.now(), h.times.Reopen, h.times.Forget)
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

// claimPage reports whether the caller is the one to open link now: no
// onecli on this computer opened it in the last reopen. It notes the
// opening before the browser starts, under the file's lock, so commands
// that run together open one page. An entry older than forget is
// dropped. Where the note cannot be kept nothing is opened: a page for
// every command is worse than a link to follow.
func claimPage(dir, link string, now time.Time, reopen, forget time.Duration) bool {
	if dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return false
	}
	release, err := filelock.Acquire(filepath.Join(dir, holdPagesLock))
	if err != nil {
		return false
	}
	defer release()
	pages := map[string]time.Time{}
	if data, err := os.ReadFile(filepath.Join(dir, holdPagesFile)); err == nil {
		// A file that does not read is started again.
		if json.Unmarshal(data, &pages) != nil || pages == nil {
			pages = map[string]time.Time{}
		}
	}
	for key, at := range pages {
		if now.Sub(at).Abs() > forget {
			delete(pages, key)
		}
	}
	// The link names a vault and a session: the file keeps its hash.
	sum := sha256.Sum256([]byte(link))
	key := hex.EncodeToString(sum[:])
	// A command that waited for the lock reads a time just after its own,
	// so a time ahead of the clock counts as much as one behind it.
	if at, ok := pages[key]; ok && now.Sub(at).Abs() < reopen {
		return false
	}
	pages[key] = now.UTC()
	data, err := json.Marshal(pages)
	if err != nil {
		return false
	}
	return filelock.WriteFile(dir, holdPagesFile, data) == nil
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
// without its query. Every part comes from a server, so none can end the
// line, move the cursor or run on without end.
func heldWhat(call sessionapi.HeldCall) string {
	path, _, _ := strings.Cut(call.Path, "?")
	what := firstRunes(output.Clean(call.Host), heldHostMax) + firstRunes(output.Clean(path), heldPathMax)
	if heldMethodRE.MatchString(call.Method) {
		what = call.Method + " " + what
	}
	return strings.TrimSpace(what)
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
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
