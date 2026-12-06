package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
)

// The countdown is for a person watching the terminal, and it writes no
// escape sequence. Anyone else (a program asking for --json, an agent's
// terminal, CI, a pipe) gets the whole note at once, then the same wait.
// --no-open prints the link and does not wait.
func TestLoginCountsDownOnlyForAPersonWatching(t *testing.T) {
	const link = "http://localhost:1/auth/cli?code=abcdef0123456789"
	const code = "Check that the page shows this code:\n\n    abcd-ef01\n"
	count := func(left int) string { return fmt.Sprintf("\rOpening your browser in %ds...", left) }
	width := len("Opening your browser in 3s...")
	clearLine := "\r" + strings.Repeat(" ", width) + strings.Repeat("\b", width)
	live := code + "\n" + count(3) + count(2) + count(1) + clearLine +
		"Browser opened. If it did not, use this link:\n" + link + "\n"
	note := "Your browser opens in a moment. " + code + "\nBrowser did not open? Use this link:\n" + link + "\n"
	noOpen := "Open the sign-in link below. " + code + "\nSign-in link:\n" + link + "\n"
	sec := time.Second
	cases := []struct {
		name     string
		terminal bool
		env      string // set to 1 for the run
		args     []string
		want     string // all of stderr
		slept    []time.Duration
		opened   bool
	}{
		{name: "a person at a terminal", terminal: true, want: live, slept: []time.Duration{sec, sec, sec}, opened: true},
		{name: "--json at a terminal", terminal: true, args: []string{"--json"}, want: note, slept: []time.Duration{browserOpenDelay}, opened: true},
		{name: "an agent's terminal", terminal: true, env: "CURSOR_AGENT", want: note, slept: []time.Duration{browserOpenDelay}, opened: true},
		{name: "CI", terminal: true, env: "CI", want: note, slept: []time.Duration{browserOpenDelay}, opened: true},
		{name: "a pipe", want: note, slept: []time.Duration{browserOpenDelay}, opened: true},
		{name: "--no-open at a terminal", terminal: true, args: []string{"--no-open"}, want: noOpen},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.terminal {
				h.terminal()
			}
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(cliSession))
			})
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"ok","api_key":"` + testKey + `"}`))
			})
			h.ok(append([]string{"login"}, tc.args...)...)
			if got := h.stderr.String(); got != tc.want {
				t.Fatalf("stderr = %q\nwant     %q", got, tc.want)
			}
			if !slices.Equal(h.slept, tc.slept) {
				t.Fatalf("slept = %v, want %v", h.slept, tc.slept)
			}
			if (len(h.opened) == 1) != tc.opened {
				t.Fatalf("opened = %v", h.opened)
			}
		})
	}
}

// oneSession is a sign-in the person confirms at the first poll.
type oneSession struct{}

func (oneSession) StartCLIAuth(context.Context, api.CLIAuthStart) (*api.CLIAuthSession, error) {
	return &api.CLIAuthSession{Code: "abcdef0123456789", AuthURL: "http://localhost:1/auth/cli?code=abcdef0123456789"}, nil
}

func (oneSession) PollCLIAuth(context.Context, string) (*api.CLIAuthPoll, error) {
	return &api.CLIAuthPoll{Status: "ok", APIKey: testKey}, nil
}

// The three seconds before the browser opens are counted down on one line,
// and the link comes after the browser was started.
func TestLoginCountsDownBeforeTheBrowser(t *testing.T) {
	for _, tc := range []struct {
		name    string
		openErr error
		want    string
	}{
		{name: "the browser opens", want: "Browser opened. If it did not, use this link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789"},
		{name: "no browser starts", openErr: errors.New("no xdg-open"), want: "No browser could be opened here. Open this sign-in link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var events, notes []string
			var slept []time.Duration
			b := &browserLogin{
				client: oneSession{},
				notify: func(msg string) { notes = append(notes, msg); events = append(events, "note") },
				live:   func(line string) { events = append(events, "live:"+line) },
				sleep:  func(d time.Duration) { slept = append(slept, d) },
				open:   func(string) error { events = append(events, "open"); return tc.openErr },
			}
			key, err := b.run(context.Background())
			if err != nil || key != testKey {
				t.Fatalf("key = %q, err = %v", key, err)
			}
			want := []string{
				"note",
				"live:Opening your browser in 3s...",
				"live:Opening your browser in 2s...",
				"live:Opening your browser in 1s...",
				"live:", // the countdown line is cleared
				"open",
				"note",
			}
			if !slices.Equal(events, want) {
				t.Fatalf("events = %q", events)
			}
			if !slices.Equal(slept, []time.Duration{time.Second, time.Second, time.Second}) {
				t.Fatalf("slept = %v", slept)
			}
			if !strings.Contains(notes[0], "Check that the page shows this code:\n\n    abcd-ef01\n") {
				t.Fatalf("first note = %q", notes[0])
			}
			if notes[1] != tc.want {
				t.Fatalf("last note = %q", notes[1])
			}
		})
	}
}
