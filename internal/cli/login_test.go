package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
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
				_, _ = w.Write([]byte(signInAnswer(testKey, testAuthKey)))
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
	return &api.CLIAuthPoll{Status: "ok", APIKey: new(testKey), AuthKey: testAuthKey,
		Identity: &api.CLIAuthIdentity{ID: "idn_2", Name: "ada-mbp"}}, nil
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
			got, err := b.run(t.Context())
			if err != nil || got.AuthKey != testAuthKey || *got.APIKey != testKey {
				t.Fatalf("answer = %v, err = %v", got, err)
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

// storedFile is the path of a file of the stored sign-in: api-key,
// auth-key, identity or api-host.
func storedFile(t *testing.T, name string) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".onecli", "credentials", name)
}

func storedKeyFile(t *testing.T) string { return storedFile(t, "api-key") }

// stored is the content of a file of the stored sign-in, "" with none.
func stored(t *testing.T, name string) string {
	t.Helper()
	data, _ := os.ReadFile(storedFile(t, name))
	return string(data)
}

// storeSignIn stores a sign-in made at the fake API, as an earlier
// onecli login left it.
func storeSignIn(t *testing.T, h *harness, in auth.SignIn) {
	t.Helper()
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(in, h.api.srv.URL); err != nil {
		t.Fatal(err)
	}
}

// browserSignIn makes the fake API hand answer to a browser sign-in, and
// returns where the body of the sign-in's start is kept.
func browserSignIn(h *harness, answer string) *api.CLIAuthStart {
	var start api.CLIAuthStart
	h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&start)
		_, _ = w.Write([]byte(cliSession))
	})
	h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) })
	return &start
}

// A plain sign-in stores both keys the approval made, the identity's id
// and the API, each for its owner alone. The keys go nowhere but a Bearer
// header of that API, and are in no output.
func TestLoginStoresBothKeysAndTheIdentity(t *testing.T) {
	h := ownerHarness(t)
	start := browserSignIn(h, signInAnswer(testKey, testAuthKey))
	h.ok("login", "--no-open")
	h.mustNotContain(testKey, testAuthKey)
	want := map[string]string{"api-key": testKey, "auth-key": testAuthKey, "identity": "idn_2", "api-host": h.api.srv.URL}
	for name, content := range want {
		st, err := os.Stat(storedFile(t, name))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", name, err, st)
		}
		if stored(t, name) != content {
			t.Fatalf("%s does not hold what the sign-in gave", name)
		}
	}
	got := h.object()
	if got["email"] != "ada@example.com" || got["manages"] != true || got["expires_at"] != "2027-06-07T10:00:00Z" ||
		got["auth_key_expires_at"] != "2027-03-09T10:00:00Z" || string(mustJSON(t, got["identity"])) != `{"id":"idn_2","name":"ada-mbp"}` {
		t.Fatalf("login = %s", h.stdout)
	}
	// The computer is named by its hostname, and nothing was stored to keep.
	if start.ComputerName != machineName() || start.IdentityID != "" || start.UseOnly {
		t.Fatalf("the sign-in asked for %+v", *start)
	}
	for _, c := range h.api.allCalls() {
		if strings.Contains(c.Raw, testKey) || strings.Contains(c.Raw, testAuthKey) || strings.Contains(c.Query, "oc_") {
			t.Fatalf("a key was sent outside a header: %s %s", c.Method, c.Path)
		}
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 1 || c[0].Auth != "Bearer "+testKey {
		t.Fatalf("the API key was not checked: %+v", c)
	}
}

// --use-only keeps the auth key alone: no API key is stored, and the key
// is checked as what it is, an identity's.
func TestLoginUseOnlyStoresTheAuthKeyAlone(t *testing.T) {
	h := ownerHarness(t)
	start := browserSignIn(h, signInAnswer("", testAuthKey))
	h.ok("login", "--no-open", "--use-only")
	h.mustNotContain(testAuthKey)
	if !start.UseOnly {
		t.Fatal("the sign-in did not ask for no API key")
	}
	if stored(t, "auth-key") != testAuthKey || stored(t, "identity") != "idn_2" {
		t.Fatal("the auth key and its identity were not stored")
	}
	if _, err := os.Stat(storedKeyFile(t)); !os.IsNotExist(err) {
		t.Fatal("an API key file exists after a use-only sign-in")
	}
	got := h.object()
	if got["manages"] != false || got["email"] != "ada@example.com" || got["expires_at"] != nil {
		t.Fatalf("login = %s", h.stdout)
	}
	if c := h.api.callsTo("GET /v2/identity"); len(c) != 1 || c[0].Auth != "Bearer "+testAuthKey {
		t.Fatalf("the auth key was not checked: %+v", c)
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 0 {
		t.Fatal("a use-only sign-in called a route for a person")
	}
}

// What was asked for is what is stored, or nothing. An answer with other
// keys is refused: each key it gave is revoked with itself, never stored,
// and what was stored before stays.
func TestLoginTakesOnlyTheKeysItAskedFor(t *testing.T) {
	const newKey, newAuthKey = "oc_key_person_NEW789", "oc_auth_computer_NEW789"
	for _, tc := range []struct {
		name   string
		args   []string
		answer string
		revoke int // what the two revoke routes answer
		// revoked are the keys that must be revoked, each with itself.
		revokedAPIKey, revokedAuthKey bool
		want                          string
	}{
		{name: "use-only, and the server also gave an API key", args: []string{"--use-only"}, answer: signInAnswer(newKey, newAuthKey),
			revoke: 204, revokedAPIKey: true, revokedAuthKey: true, want: "nothing was saved and what it gave was revoked"},
		{name: "use-only, and it cannot be revoked", args: []string{"--use-only"}, answer: signInAnswer(newKey, newAuthKey),
			revoke: 500, revokedAPIKey: true, revokedAuthKey: true, want: "so nothing was saved"},
		{name: "plain, and the server gave no API key", answer: signInAnswer("", newAuthKey),
			revoke: 204, revokedAuthKey: true, want: "the server gave no API key"},
		{name: "a server from before identities", answer: `{"status":"ok","api_key":"` + newKey + `","expires_at":null,"permissions":["manage"]}`,
			revoke: 204, revokedAPIKey: true, want: "it is older than this onecli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			storeSignIn(t, h, auth.SignIn{APIKey: testKey})
			browserSignIn(h, tc.answer)
			for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
				h.api.on(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.revoke) })
			}
			e := h.fails(exitcode.CodeError, exitcode.Error, append([]string{"login", "--no-open"}, tc.args...)...)
			if !strings.Contains(e.Error, tc.want) {
				t.Fatalf("error = %+v", e)
			}
			if (tc.revoke != 204) != strings.Contains(e.Action, "dashboard") {
				t.Fatalf("action = %q", e.Action)
			}
			for route, key := range map[string]string{"DELETE /v2/me/key": newKey, "DELETE /v2/identity/auth-key": newAuthKey} {
				calls := h.api.callsTo(route)
				want := (route == "DELETE /v2/me/key" && tc.revokedAPIKey) || (route == "DELETE /v2/identity/auth-key" && tc.revokedAuthKey)
				if (len(calls) == 1) != want || (want && calls[0].Auth != "Bearer "+key) {
					t.Fatalf("%s calls = %+v, want one with the key it gave: %v", route, calls, want)
				}
			}
			if stored(t, "api-key") != testKey || stored(t, "auth-key") != "" {
				t.Fatal("the stored sign-in changed")
			}
			h.mustNotContain(newKey, newAuthKey)
		})
	}
}

// Signing in again sends the identity this computer was, so it stays one
// identity. The server then revokes that identity's earlier auth keys
// itself: the CLI revokes the replaced auth key, with that key, only when
// the sign-in made another identity. The replaced API key is revoked with
// itself either way.
func TestLoginAgainKeepsTheIdentity(t *testing.T) {
	const oldKey, oldAuthKey = "oc_key_person_OLD456", "oc_auth_computer_OLD456"
	for _, tc := range []struct {
		name string
		// storedIdentity is the identity recorded before, and elsewhere
		// says that sign-in was made at another API.
		storedIdentity string
		elsewhere      bool
		wantHint       string
		// selfRevoked says the CLI revokes the replaced auth key itself.
		selfRevoked bool
	}{
		{name: "the identity is kept", storedIdentity: "idn_2", wantHint: "idn_2"},
		{name: "the server made another identity", storedIdentity: "idn_gone", wantHint: "idn_gone", selfRevoked: true},
		{name: "an auth key stored with no identity", selfRevoked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			storeSignIn(t, h, auth.SignIn{APIKey: oldKey, AuthKey: oldAuthKey, IdentityID: tc.storedIdentity})
			start := browserSignIn(h, signInAnswer(testKey, testAuthKey))
			for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
				h.api.on(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			}
			h.ok("login", "--no-open")
			if start.IdentityID != tc.wantHint {
				t.Fatalf("identity_id = %q, want %q", start.IdentityID, tc.wantHint)
			}
			if c := h.api.callsTo("DELETE /v2/me/key"); len(c) != 1 || c[0].Auth != "Bearer "+oldKey {
				t.Fatalf("the replaced API key was not revoked with itself: %+v", c)
			}
			c := h.api.callsTo("DELETE /v2/identity/auth-key")
			if (len(c) == 1) != tc.selfRevoked || (tc.selfRevoked && c[0].Auth != "Bearer "+oldAuthKey) {
				t.Fatalf("revokes of the replaced auth key = %+v, want by the CLI: %v", c, tc.selfRevoked)
			}
			if h.object()["previous_key_revoked"] != true {
				t.Fatalf("login = %s", h.stdout)
			}
			if stored(t, "api-key") != testKey || stored(t, "auth-key") != testAuthKey || stored(t, "identity") != "idn_2" {
				t.Fatal("the new sign-in was not stored")
			}
			h.mustNotContain(testKey, testAuthKey, oldKey, oldAuthKey)
		})
	}
}

// The identity recorded at one API is never sent to another: it is a hint
// for the server that made it.
func TestLoginSendsTheIdentityOnlyToItsOwnAPI(t *testing.T) {
	h := ownerHarness(t)
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(auth.SignIn{AuthKey: "oc_auth_computer_OLD456", IdentityID: "idn_elsewhere"}, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	start := browserSignIn(h, signInAnswer(testKey, testAuthKey))
	h.ok("login", "--no-open")
	if start.IdentityID != "" {
		t.Fatalf("identity_id = %q was sent to another API", start.IdentityID)
	}
}

// --auth-key - stores an auth key made in the dashboard: one line of
// standard input, checked as an identity's, with the identity it is of.
func TestLoginWithAnAuthKeyFromStdin(t *testing.T) {
	h := ownerHarness(t)
	h.in = testVaultAuthKey + "\nnot read\n"
	h.ok("login", "--auth-key", "-")
	h.mustNotContain(testVaultAuthKey)
	got := h.object()
	if got["status"] != "ok" || got["manages"] != false || got["email"] != nil ||
		string(mustJSON(t, got["identity"])) != `{"id":"idn_1","name":"ci-runner"}` || got["auth_key_expires_at"] != "2027-02-18T10:00:00Z" {
		t.Fatalf("login = %s", h.stdout)
	}
	if stored(t, "auth-key") != testVaultAuthKey || stored(t, "identity") != "idn_1" || stored(t, "api-key") != "" {
		t.Fatal("the auth key was not stored alone, with its identity")
	}
	if c := h.api.callsTo("GET /v2/identity"); len(c) != 1 || c[0].Auth != "Bearer "+testVaultAuthKey {
		t.Fatalf("the auth key was not checked: %+v", c)
	}
	if len(h.api.allCalls()) != 1 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

// A paused computer stays paused when it signs in again, and its new auth
// key reads nothing until it is turned on. The approval made that key for
// this computer: it is stored, and the answer says the computer is paused.
func TestLoginUseOnlyOnAPausedComputer(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{AuthKey: "oc_auth_computer_OLD456", IdentityID: "idn_2"})
	browserSignIn(h, signInAnswer("", testAuthKey))
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	})
	h.ok("login", "--no-open", "--use-only")
	if got := h.object(); got["status"] != "ok" || got["paused"] != true || got["manages"] != false {
		t.Fatalf("login = %s", h.stdout)
	}
	if stored(t, "auth-key") != testAuthKey || stored(t, "identity") != "idn_2" {
		t.Fatal("the new auth key was not stored")
	}
	for _, c := range h.api.callsTo("DELETE /v2/identity/auth-key") {
		if c.Auth == "Bearer "+testAuthKey {
			t.Fatal("the new auth key was revoked")
		}
	}
	h.mustNotContain(testAuthKey)
}

// Keys an approval just made that cannot be checked are held by nobody:
// they are revoked, each with itself, nothing is stored, and the answer
// says the stored auth key of the identity the approval kept is off.
func TestABrowserSignInThatCannotBeCheckedRevokesItsKeys(t *testing.T) {
	const oldAuthKey = "oc_auth_computer_OLD456"
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{APIKey: testKey, AuthKey: oldAuthKey, IdentityID: "idn_2"})
	const newKey = "oc_key_person_NEW789"
	browserSignIn(h, signInAnswer(newKey, testAuthKey))
	h.api.on("GET /v2/me", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "Try again later.")
	})
	for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
		h.api.on(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	}
	e := h.fails(exitcode.CodeUnavailable, exitcode.Error, "login", "--no-open")
	if !strings.Contains(e.Error, "could not check the key") || !strings.Contains(e.Error, "the new keys were revoked") ||
		!strings.Contains(e.Error, "stored auth key was replaced") {
		t.Fatalf("error = %+v", e)
	}
	for route, key := range map[string]string{"DELETE /v2/me/key": newKey, "DELETE /v2/identity/auth-key": testAuthKey} {
		if c := h.api.callsTo(route); len(c) != 1 || c[0].Auth != "Bearer "+key {
			t.Fatalf("%s calls = %+v, want one with the new key", route, c)
		}
	}
	if stored(t, "api-key") != testKey || stored(t, "auth-key") != oldAuthKey {
		t.Fatal("the stored sign-in changed")
	}
	h.mustNotContain(newKey, testAuthKey, oldAuthKey)
}

// A pasted auth key of a paused identity is refused as what it is, with
// how to turn the identity on, and is not stored.
func TestLoginWithAPausedIdentitysAuthKey(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	})
	h.in = testVaultAuthKey + "\n"
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "login", "--auth-key", "-")
	if !strings.Contains(e.Error, "This identity is paused.") || !strings.Contains(e.Action, "onecli identities resume") {
		t.Fatalf("error = %+v", e)
	}
	if stored(t, "auth-key") != "" {
		t.Fatal("the paused key was stored")
	}
	h.mustNotContain(testVaultAuthKey)
}

// Each flag takes its own kind of key and no other, from standard input
// and never the command line. A key the server rejects is not stored.
func TestLoginRefusesTheWrongKey(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		stdin string
		code  string
		calls int
	}{
		{name: "an API key as an auth key", args: []string{"--auth-key", "-"}, stdin: testKey, code: exitcode.CodeValidation},
		{name: "a session token as an auth key", args: []string{"--auth-key", "-"}, stdin: testToken, code: exitcode.CodeValidation},
		{name: "an auth key as an API key", args: []string{"--api-key", "-"}, stdin: testAuthKey, code: exitcode.CodeValidation},
		{name: "a session token as an API key", args: []string{"--api-key", "-"}, stdin: testToken, code: exitcode.CodeValidation},
		{name: "nothing on standard input", args: []string{"--auth-key", "-"}, code: exitcode.CodeValidation},
		{name: "an auth key on the command line", args: []string{"--auth-key", testAuthKey}, code: exitcode.CodeValidation},
		{name: "both flags", args: []string{"--auth-key", "-", "--api-key", "-"}, stdin: testAuthKey, code: exitcode.CodeValidation},
		{name: "with --use-only", args: []string{"--auth-key", "-", "--use-only"}, stdin: testAuthKey, code: exitcode.CodeValidation},
		{name: "with --no-open", args: []string{"--auth-key", "-", "--no-open"}, stdin: testAuthKey, code: exitcode.CodeValidation},
		{name: "an auth key the server rejects", args: []string{"--auth-key", "-"}, stdin: "oc_auth_unknown_KEY000", code: exitcode.CodeError, calls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.in = tc.stdin + "\n"
			h.fails(tc.code, exitcode.Error, append([]string{"login"}, tc.args...)...)
			h.mustNotContain(testKey, testAuthKey, testToken, "oc_auth_unknown_KEY000")
			if len(h.api.allCalls()) != tc.calls {
				t.Fatalf("calls = %+v, want %d", h.api.allCalls(), tc.calls)
			}
			for _, name := range []string{"api-key", "auth-key", "identity"} {
				if stored(t, name) != "" {
					t.Fatalf("%s was stored", name)
				}
			}
		})
	}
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

	// A stored API key and no identity: the computer starts agent sessions
	// as the person, by hand.
	if got := h.object(); got["identity"] != nil || got["manages"] != true || stored(t, "auth-key") != "" {
		t.Fatalf("login = %s", h.stdout)
	}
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
			polls: []string{`{"status":"pending"}`, `{"status":"pending"}`, signInAnswer(testKey, testAuthKey)}},
		{name: "no open only prints", session: cliSession, args: []string{"--no-open"}, wantNote: "Open the sign-in link below. Check that the page shows this code:\n\n    abcd-ef01\n\nSign-in link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{signInAnswer(testKey, testAuthKey)}},
		{name: "no browser starts", session: cliSession, openErr: errors.New("no xdg-open"), wantNote: "http://localhost:1/auth/cli?code=abcdef0123456789\nNo browser could be opened here. Open the sign-in link above.\n",
			polls: []string{signInAnswer(testKey, testAuthKey)}},
		// The wait for the person can last minutes. A connection lost in the
		// middle is not an answer: the wait goes on, and says so once.
		{name: "a lost connection is ridden out", session: cliSession, opened: true, wantNote: "Lost the connection to OneCLI. Still waiting: trying again\n",
			polls: []string{dropConnection, dropConnection, signInAnswer(testKey, testAuthKey)}},
		{name: "expired", session: cliSession, polls: []string{`{"status":"expired"}`}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "times out", session: cliSession, polls: []string{`{"status":"pending"}`}, args: []string{"--timeout", "1s"}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "unknown status", session: cliSession, polls: []string{`{"status":"weird"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a bad API key", session: cliSession, polls: []string{signInAnswer("nope", testAuthKey)}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a bad auth key", session: cliSession, polls: []string{signInAnswer(testKey, "oc_key_not_an_auth_key")}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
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
				if stored(t, "api-key") != testKey || stored(t, "auth-key") != testAuthKey {
					t.Fatal("the keys were not stored")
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
			h.mustNotContain(testKey, testAuthKey)
		})
	}
}

// The sign-in says which agent runs it, so the dashboard can name the key
// "Dana's Claude": --kind first, else the one guessed from the environment,
// else nothing at all. It always names the computer.
func TestLoginSaysWhichAgentSignsIn(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want string
	}{
		{name: "guessed from Claude Code", env: "CLAUDECODE", want: "claude"},
		{name: "--kind wins", env: "CLAUDECODE", args: []string{"--kind", "codex"}, want: "codex"},
		{name: "unknown sends no kind"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			start := browserSignIn(h, signInAnswer(testKey, testAuthKey))
			h.ok(append([]string{"login", "--no-open"}, tc.args...)...)
			if start.Kind != tc.want || start.ComputerName != machineName() {
				t.Fatalf("the sign-in said %+v, want kind %q", *start, tc.want)
			}
			// Nothing is sent that the sign-in does not have: no empty field.
			raw := h.api.callsTo("POST /v1/auth/cli/session")[0].Raw
			if strings.Contains(raw, `""`) || strings.Contains(raw, "use_only") || strings.Contains(raw, "identity_id") {
				t.Fatalf("session body = %s", raw)
			}
		})
	}
}

// A new sign-in revokes the key this computer held before, with that key,
// once the new one is stored: the server ends it only when onecli login
// made it, so a computer holds one login key. Any refusal leaves it as it
// is; only a failure the person can act on is a warning, and the sign-in
// still works.
func TestLoginRevokesTheKeyItReplaces(t *testing.T) {
	const oldKey = "oc_key_person_OLD456"
	const warning = "could not revoke the API key this computer held"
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

// A dry run shows the sign-in it would start, with the kind guessed or
// given, and sends nothing. For a key to store it does not read the key.
func TestLoginDryRunShowsWhatItWouldSend(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"})
	t.Setenv("CLAUDECODE", "1")
	h.ok("login", "--dry-run", "--use-only")
	payload, _ := h.object()["payload"].(map[string]any)
	request, _ := payload["request"].(map[string]any)
	body, _ := request["body"].(map[string]any)
	if payload["browser"] != true || request["path"] != "/v1/auth/cli/session" || body["kind"] != "claude" ||
		body["use_only"] != true || body["identity_id"] != "idn_2" {
		t.Fatalf("dry-run payload = %v", payload)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a dry run called the API: %+v", h.api.allCalls())
	}
}

// A pasted auth key of the identity stored before revoked nothing: the
// key before is another live key of that identity. Only an approval in
// the browser turns the earlier keys off. So the answer does not say the
// key before was revoked, and the session filed under it is ended with
// that key, the one that started it.
func TestPastingAnotherAuthKeyOfTheIdentityRevokesNothing(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{AuthKey: testVaultAuthKey, IdentityID: "idn_1"})
	shareSession(t, h.api.srv.URL, testVaultAuthKey, "ses_shared")
	h.api.on("DELETE /v2/agent-sessions/ses_shared", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	h.in = testVaultAuthKeyNext + "\n"
	h.ok("login", "--auth-key", "-")
	if got := h.object(); got["status"] != "ok" || got["previous_key_revoked"] == true {
		t.Fatalf("login says the key before was revoked: %s", h.stdout)
	}
	if c := h.api.callsTo("DELETE /v2/agent-sessions/ses_shared"); len(c) != 1 || c[0].Auth != "Bearer "+testVaultAuthKey {
		t.Fatalf("the session of the key before was ended with %+v", c)
	}
	// The key before is asked to turn itself off, as any replaced key is.
	// The server refuses one onecli login did not make.
	if c := h.api.callsTo("DELETE /v2/identity/auth-key"); len(c) != 1 || c[0].Auth != "Bearer "+testVaultAuthKey {
		t.Fatalf("revokes = %+v", c)
	}
	if stored(t, "auth-key") != testVaultAuthKeyNext {
		t.Fatal("the pasted key was not stored")
	}
	h.mustNotContain(testVaultAuthKey, testVaultAuthKeyNext)
}

// A sign-in whose keys cannot be written leaves the computer signed out,
// and nothing would ever turn off what it held: the keys before are
// retired, and the keys the approval just made, which nobody holds, are
// revoked too.
func TestLoginThatCannotBeStoredTurnsItsKeysOff(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to any folder")
	}
	const oldKey, oldAuthKey = "oc_key_person_OLD456", "oc_auth_computer_OLD456"
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{APIKey: oldKey, AuthKey: oldAuthKey, IdentityID: "idn_gone"})
	browserSignIn(h, signInAnswer(testKey, testAuthKey))
	for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
		h.api.on(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	}
	dir := filepath.Dir(storedKeyFile(t))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	e := h.fails(exitcode.CodeError, exitcode.Error, "login", "--no-open")
	if !strings.Contains(e.Error, "could not be stored") || !strings.Contains(e.Error, "signed out") || !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("error = %+v", e)
	}
	for route, keys := range map[string][]string{"DELETE /v2/me/key": {oldKey, testKey}, "DELETE /v2/identity/auth-key": {oldAuthKey, testAuthKey}} {
		var got []string
		for _, c := range h.api.callsTo(route) {
			got = append(got, strings.TrimPrefix(c.Auth, "Bearer "))
		}
		if !slices.Equal(got, keys) {
			t.Errorf("%s was called by %d keys, want the old key then the new one", route, len(got))
		}
	}
	if stored(t, "api-key") == testKey || stored(t, "auth-key") == testAuthKey {
		t.Fatal("a key was stored")
	}
	h.mustNotContain(testKey, testAuthKey, oldKey, oldAuthKey)
}

// The line a person reads never needs a part of the answer that a
// sign-in may lack.
func TestLoginViewWithNoIdentityAndNoPerson(t *testing.T) {
	h := newHarness(t).terminal()
	f := h.factory()
	if err := f.Printer().Print(loginResult{Status: "ok"}, loginView); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "Signed in") {
		t.Fatalf("text = %q", h.stdout)
	}
}
