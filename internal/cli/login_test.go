package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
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
			key, err := b.run(t.Context())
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

func storedKeyFile(t *testing.T) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".onecli", "credentials", "api-key")
}

func TestLoginWithAKeyFromStdin(t *testing.T) {
	h := ownerHarness(t)
	h.in = testKey + "\n"
	h.ok("login", "--api-key", "-")
	h.mustNotContain(testKey)
	if got := h.object(); got["email"] != "ada@example.com" || got["status"] != "ok" {
		t.Fatalf("login = %v", got)
	}
	st, err := os.Stat(storedKeyFile(t))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", err, st)
	}
	data, _ := os.ReadFile(storedKeyFile(t))
	if string(data) != testKey {
		t.Fatal("the stored key is not the one given")
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 1 || c[0].Auth != "Bearer "+testKey {
		t.Fatalf("the key was not checked: %+v", c)
	}

	h.ok("logout")
	if _, err := os.Stat(storedKeyFile(t)); !os.IsNotExist(err) {
		t.Fatal("logout left the key")
	}
	h.ok("logout") // none stored is fine
}

func TestLoginRefusals(t *testing.T) {
	h := ownerHarness(t)
	h.in = "oc_key_wrong\n"
	h.fails(exitcode.CodeError, exitcode.Error, "login", "--api-key", "-")
	h.mustNotContain("oc_key_wrong")
	if _, err := os.Stat(storedKeyFile(t)); !os.IsNotExist(err) {
		t.Fatal("a refused key was stored")
	}
	h.in = "not-a-key\n"
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "-")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "-", "--no-open")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--timeout", "0s")
}

// A key is never an argument: the refusal says how to give it, never
// holds it, and nothing is stored or sent.
func TestLoginRefusesAKeyOnTheCommandLine(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", testKey)
	if !strings.Contains(e.Error, "--api-key -") {
		t.Fatalf("the refusal does not say how: %q", e.Error)
	}
	h.mustNotContain(testKey)
	if len(h.api.calls) != 0 {
		t.Fatalf("the key was sent: %+v", h.api.calls)
	}
}

const cliSession = `{"code":"abcdef0123456789","auth_url":"http://localhost:1/auth/cli?code=abcdef0123456789"}`

// dropConnection is a poll the server takes and never answers: the
// connection closes.
const dropConnection = "drop the connection"

func TestLoginInTheBrowser(t *testing.T) {
	cases := []struct {
		name     string
		session  string
		polls    []string
		args     []string
		code     string // the error's code; "" for success
		exit     int
		opened   bool
		openErr  error // what starting the browser answers
		wantNote string
	}{
		{name: "pending then ok", session: cliSession, opened: true, wantNote: "Your browser opens in a moment. Check that the page shows this code:\n\n    abcd-ef01\n\nBrowser did not open? Use this link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{`{"status":"pending"}`, `{"status":"pending"}`, `{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "no open only prints", session: cliSession, args: []string{"--no-open"}, wantNote: "Open the sign-in link below. Check that the page shows this code:\n\n    abcd-ef01\n\nSign-in link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{`{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "no browser starts", session: cliSession, openErr: errors.New("no xdg-open"), wantNote: "http://localhost:1/auth/cli?code=abcdef0123456789\nNo browser could be opened here. Open the sign-in link above.\n",
			polls: []string{`{"status":"ok","api_key":"` + testKey + `"}`}},
		// The wait for the person can last minutes. A connection lost in the
		// middle is not an answer: the wait goes on, and says so once.
		{name: "a lost connection is ridden out", session: cliSession, opened: true, wantNote: "Lost the connection to OneCLI. Still waiting: trying again\n",
			polls: []string{dropConnection, dropConnection, `{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "expired", session: cliSession, polls: []string{`{"status":"expired"}`}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "times out", session: cliSession, polls: []string{`{"status":"pending"}`}, args: []string{"--timeout", "1s"}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "unknown status", session: cliSession, polls: []string{`{"status":"weird"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a bad key", session: cliSession, polls: []string{`{"status":"ok","api_key":"nope"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a link that is not http", session: `{"code":"c","auth_url":"file:///etc/passwd"}`, polls: []string{`{"status":"pending"}`}, code: exitcode.CodeError, exit: exitcode.Error},
		{name: "no code", session: `{"code":"","auth_url":"http://x/auth/cli"}`, polls: []string{`{"status":"pending"}`}, code: exitcode.CodeError, exit: exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.openErr = tc.openErr
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					w.WriteHeader(400) // a sign-in starts with no key
					return
				}
				_, _ = w.Write([]byte(tc.session))
			})
			polls := 0
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("code") != "abcdef0123456789" {
					w.WriteHeader(400)
					return
				}
				answer := tc.polls[min(polls, len(tc.polls)-1)]
				polls++
				if answer == dropConnection {
					if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
						_ = conn.Close()
					}
					return
				}
				_, _ = w.Write([]byte(answer))
			})
			args := append([]string{"login"}, tc.args...)
			if tc.code != "" {
				h.fails(tc.code, tc.exit, args...)
			} else {
				h.ok(args...)
				if h.object()["email"] != "ada@example.com" {
					t.Fatalf("login = %s", h.stdout)
				}
				data, _ := os.ReadFile(storedKeyFile(t))
				if string(data) != testKey {
					t.Fatal("the key was not stored")
				}
			}
			if (len(h.opened) == 1) != tc.opened {
				t.Fatalf("opened = %v", h.opened)
			}
			if tc.wantNote != "" && !strings.Contains(h.stderr.String(), tc.wantNote) {
				t.Fatalf("stderr %q lacks %q", h.stderr, tc.wantNote)
			}
			if n := strings.Count(h.stderr.String(), "trying again"); n > 1 {
				t.Fatalf("said it is trying again %d times", n)
			}
			h.mustNotContain(testKey)
		})
	}
}

// The sign-in says which agent runs it, so the dashboard can name the key
// "Dana's Claude": --kind first, else the one guessed from the environment,
// else nothing at all.
func TestLoginSaysWhichAgentSignsIn(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want string
	}{
		{name: "guessed from Claude Code", env: "CLAUDECODE", want: `{"kind":"claude"}`},
		{name: "--kind wins", env: "CLAUDECODE", args: []string{"--kind", "codex"}, want: `{"kind":"codex"}`},
		{name: "unknown sends no body", want: ""},
		{name: "--use-only asks for a use-only key", args: []string{"--use-only"}, want: `{"use_only":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			var got string
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				got = strings.TrimSpace(string(body))
				_, _ = w.Write([]byte(`{"code":"abcdef0123456789","auth_url":"http://localhost:1/auth/cli?code=abcdef0123456789"}`))
			})
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"ok","api_key":"` + testKey + `","permissions":["use"]}`))
			})
			h.ok(append([]string{"login", "--no-open"}, tc.args...)...)
			if got != tc.want {
				t.Fatalf("session body = %q, want %q", got, tc.want)
			}
		})
	}
}

// --use-only gives a key that can only use vaults, or nothing: a wider key
// is revoked with itself and never stored, and the key held before stays.
func TestLoginUseOnlyTakesNoWiderKey(t *testing.T) {
	const newKey = "oc_key_person_NEW789"
	for _, tc := range []struct {
		name   string
		perms  string
		revoke int // what DELETE /v2/me/key answers
		ok     bool
		want   string
	}{
		{name: "the server made one", perms: `,"permissions":["use"]`, ok: true},
		{name: "a key that can manage", perms: `,"permissions":["use","manage"]`, revoke: 204, want: "nothing was saved and the key was revoked"},
		{name: "no permissions said", revoke: 204, want: "nothing was saved and the key was revoked"},
		{name: "and it cannot be revoked", perms: `,"permissions":["manage"]`, revoke: 500, want: "so nothing was saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(cliSession))
			})
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"ok","api_key":"` + newKey + `"` + tc.perms + `}`))
			})
			h.api.on("GET /v2/me", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"user": map[string]any{"id": "usr_1", "email": "dana@example.com"}})
			})
			h.api.on("DELETE /v2/me/key", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.revoke)
			})
			before, _ := os.ReadFile(storedKeyFile(t))
			if tc.ok {
				h.ok("login", "--no-open", "--use-only")
				if h.object()["use_only"] != true {
					t.Fatalf("use_only missing: %s", h.stdout)
				}
				if data, _ := os.ReadFile(storedKeyFile(t)); string(data) != newKey {
					t.Fatal("the use-only key was not stored")
				}
				return
			}
			e := h.fails(exitcode.CodeError, exitcode.Error, "login", "--no-open", "--use-only")
			if !strings.Contains(e.Error, "can do more than use vaults") || !strings.Contains(e.Error, tc.want) {
				t.Fatalf("error = %+v", e)
			}
			if (tc.revoke != 204) != strings.Contains(e.Action, "dashboard") {
				t.Fatalf("action = %q", e.Action)
			}
			calls := h.api.callsTo("DELETE /v2/me/key")
			if len(calls) != 1 || calls[0].Auth != "Bearer "+newKey {
				t.Fatalf("revoke calls = %+v, want one with the new key", calls)
			}
			if after, _ := os.ReadFile(storedKeyFile(t)); string(after) != string(before) {
				t.Fatal("the stored key changed")
			}
			h.mustNotContain(newKey)
		})
	}
}

// A new sign-in revokes the key this terminal held before, with that key,
// once the new one is stored: the server ends it only when onecli login
// made it, so a computer holds one login key. Any refusal leaves it as it
// is; only a failure the person can act on is a warning, and the sign-in
// still works.
func TestLoginRevokesTheKeyItReplaces(t *testing.T) {
	const oldKey = "oc_key_person_OLD456"
	const warning = "could not revoke the key this terminal had before"
	for _, tc := range []struct {
		name   string
		stored string
		// noAPI: the key was stored by an older onecli, with no API
		// recorded beside it.
		noAPI   bool
		status  int // what DELETE /v2/me/key answers
		called  bool
		revoked bool
		warned  bool
		// oldWarned: the warning that the old key's API is not known.
		oldWarned bool
	}{
		{name: "a login key is revoked", stored: oldKey, status: 204, called: true, revoked: true},
		{name: "another key is left alone", stored: oldKey, status: 409, called: true},
		{name: "a key the server no longer takes", stored: oldKey, status: 401, called: true},
		{name: "a server error warns", stored: oldKey, status: 500, called: true, warned: true},
		// Nothing says which API the old key is for: it is sent nowhere,
		// and the person is told to revoke it.
		{name: "a key an older onecli stored", stored: oldKey, noAPI: true, status: 204, oldWarned: true},
		{name: "the same key again", stored: testKey},
		{name: "nothing stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.stored != "" {
				if err := os.MkdirAll(filepath.Dir(storedKeyFile(t)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(storedKeyFile(t), []byte(tc.stored), 0o600); err != nil {
					t.Fatal(err)
				}
				if !tc.noAPI {
					apiFile := filepath.Join(filepath.Dir(storedKeyFile(t)), "api-host")
					if err := os.WriteFile(apiFile, []byte(h.api.srv.URL), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.status != 0 {
				h.api.on("DELETE /v2/me/key", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
				})
			}
			h.in = testKey + "\n"
			h.ok("login", "--api-key", "-")

			calls := h.api.callsTo("DELETE /v2/me/key")
			if called := len(calls) == 1; called != tc.called || len(calls) > 1 {
				t.Fatalf("revoke calls = %+v, want called %v", calls, tc.called)
			}
			if tc.called && calls[0].Auth != "Bearer "+oldKey {
				t.Fatalf("revoked with %q, not the replaced key", calls[0].Auth)
			}
			if got := h.object()["previous_key_revoked"] == true; got != tc.revoked {
				t.Fatalf("previous_key_revoked = %v, want %v", got, tc.revoked)
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned != tc.warned {
				t.Fatalf("warned = %v, want %v\nstderr: %s", warned, tc.warned, h.stderr)
			}
			if warned := strings.Contains(h.stderr.String(), "did not record its API, so it was not revoked"); warned != tc.oldWarned {
				t.Fatalf("warned of an old key with no API = %v, want %v\nstderr: %s", warned, tc.oldWarned, h.stderr)
			}
			if data, _ := os.ReadFile(storedKeyFile(t)); string(data) != testKey {
				t.Fatal("the new key was not stored")
			}
			// The API of the new sign-in is beside it.
			if data, _ := os.ReadFile(filepath.Join(filepath.Dir(storedKeyFile(t)), "api-host")); string(data) != h.api.srv.URL {
				t.Fatalf("the API recorded is %q", data)
			}
			h.mustNotContain(testKey, oldKey)
		})
	}
}

func TestLoginRefusesAnOddKind(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--kind", "Claude Code!")
}

// --kind names the key a browser sign-in makes. A stored key was made
// elsewhere, so the flag would do nothing: it is refused, as --no-open is.
func TestLoginRefusesKindWithAnAPIKey(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "-", "--kind", "codex")
}

// A dry run shows the kind it would send, guessed or given.
func TestLoginDryRunShowsTheKind(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv("CLAUDECODE", "1")
	h.ok("login", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["kind"] != "claude" {
		t.Fatalf("dry-run payload = %v, want kind claude", payload)
	}
}
