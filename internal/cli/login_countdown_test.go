package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
)

// oneSession is a sign-in the person confirms at the first poll.
type oneSession struct{}

func (oneSession) StartCLIAuth(context.Context, string) (*api.CLIAuthSession, error) {
	return &api.CLIAuthSession{Code: "abcdef0123456789", AuthURL: "http://localhost:1/auth/cli?code=abcdef0123456789"}, nil
}

func (oneSession) PollCLIAuth(context.Context, string) (*api.CLIAuthPoll, error) {
	return &api.CLIAuthPoll{Status: "ok", APIKey: testKey}, nil
}

// On a terminal the three seconds before the browser opens are counted
// down on one line, and the link comes after the browser was started.
func TestLoginCountsDownBeforeTheBrowserOnATerminal(t *testing.T) {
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
