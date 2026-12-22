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
	"github.com/onecli/onecli-cli/v3/internal/config"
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
				_, _ = w.Write([]byte(signInAnswer(testDeviceKey, true)))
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
	return &api.CLIAuthPoll{Status: "ok", DeviceKey: testDeviceKey, Manages: true,
		Device: &api.CLIAuthDevice{ID: "dev_1", Name: "ada-mbp"}}, nil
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
			if err != nil || got.DeviceKey != testDeviceKey {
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

// storedFile is the path of a file of the stored sign-in: device-key,
// device, api-key, auth-key or api-host.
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

// A browser sign-in stores the one device key the approval made, the
// device's id and the API, each for its owner alone, and removes what an
// older onecli stored. The key goes nowhere but a Bearer header of that
// API, and is in no output.
func TestLoginStoresTheDeviceKey(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{APIKey: "oc_key_person_OLD456", AuthKey: "oc_auth_computer_OLD456"})
	if err := os.WriteFile(storedFile(t, "identity"), []byte("idn_old"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := browserSignIn(h, signInAnswer(testDeviceKey, true))
	h.ok("login", "--no-open")
	h.mustNotContain(testDeviceKey)
	want := map[string]string{"device-key": testDeviceKey, "device": "dev_1", "api-host": h.api.srv.URL}
	for name, content := range want {
		st, err := os.Stat(storedFile(t, name))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", name, err, st)
		}
		if stored(t, name) != content {
			t.Fatalf("%s does not hold what the sign-in gave", name)
		}
	}
	for _, name := range []string{"api-key", "auth-key", "identity"} {
		if _, err := os.Stat(storedFile(t, name)); !os.IsNotExist(err) {
			t.Fatalf("the older %s file is still there", name)
		}
	}
	got := h.object()
	if got["email"] != "ada@example.com" || got["manages"] != true || got["expires_at"] != "2027-03-01T08:00:00Z" ||
		string(mustJSON(t, got["device"])) != `{"id":"dev_1","name":"ada-mbp"}` {
		t.Fatalf("login = %s", h.stdout)
	}
	// The device is named by its hostname, and nothing was stored to keep.
	if start.DeviceName != machineName() || start.DeviceID != "" || start.UseOnly {
		t.Fatalf("the sign-in asked for %+v", *start)
	}
	for _, c := range h.api.allCalls() {
		if strings.Contains(c.Raw, testDeviceKey) || strings.Contains(c.Query, "oc_") {
			t.Fatalf("a key was sent outside a header: %s %s", c.Method, c.Path)
		}
	}
	if c := h.api.callsTo("GET /v2/identity"); len(c) != 1 || c[0].Auth != "Bearer "+testDeviceKey {
		t.Fatalf("the device key was not checked: %+v", c)
	}
	// The keys an older onecli stored were pasted or made by its login:
	// none is revoked here.
	for _, c := range h.api.writes() {
		if !strings.HasPrefix(c.Path, "/v1/auth/cli/") {
			t.Fatalf("write = %+v", c)
		}
	}
}

// --use-only asks for a device key that only starts agent sessions, and
// says so.
func TestLoginUseOnlyAsksForAStartOnlyKey(t *testing.T) {
	h := ownerHarness(t)
	start := browserSignIn(h, signInAnswer(testUseOnlyDeviceKey, false))
	h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
		data, _ := json.Marshal(map[string]any{"status": "ok", "device_key": testUseOnlyDeviceKey, "device_key_expires_at": "2027-03-09T10:00:00Z",
			"device": map[string]any{"id": "dev_2", "name": "ada-phone"}, "manages": false, "workspace_id": "org_1"})
		_, _ = w.Write(data)
	})
	h.ok("login", "--no-open", "--use-only")
	h.mustNotContain(testUseOnlyDeviceKey)
	if !start.UseOnly {
		t.Fatal("the sign-in did not ask for a use-only key")
	}
	if stored(t, "device-key") != testUseOnlyDeviceKey || stored(t, "device") != "dev_2" {
		t.Fatal("the device key and its device were not stored")
	}
	if got := h.object(); got["manages"] != false || got["email"] != "ada@example.com" {
		t.Fatalf("login = %s", h.stdout)
	}
}

// An answer that names no device is refused: its key is turned off with
// itself, never stored, and what was stored before stays.
func TestLoginRefusesAnAnswerWithNoDevice(t *testing.T) {
	const newKey = "oc_device_newdev_NEW789"
	for _, tc := range []struct {
		name   string
		status int // what DELETE /v2/me/device answers
		want   string
	}{
		{name: "turned off", status: 204, want: "nothing was saved and the device key it gave was turned off"},
		{name: "it cannot be turned off", status: 500, want: "so nothing was saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			storeSignIn(t, h, auth.SignIn{APIKey: testKey})
			browserSignIn(h, `{"status":"ok","device_key":"`+newKey+`","manages":true}`)
			h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) })
			e := h.fails(exitcode.CodeError, exitcode.Error, "login", "--no-open")
			if !strings.Contains(e.Error, tc.want) || !strings.Contains(e.Error, "older than this onecli") {
				t.Fatalf("error = %+v", e)
			}
			if c := h.api.callsTo("DELETE /v2/me/device"); len(c) != 1 || c[0].Auth != "Bearer "+newKey {
				t.Fatalf("calls = %+v", c)
			}
			if stored(t, "api-key") != testKey || stored(t, "device-key") != "" {
				t.Fatal("the stored sign-in changed")
			}
			h.mustNotContain(newKey)
		})
	}
}

// Signing in again sends the device this was, so it stays one device. The
// server then replaces that device's key itself. Another device stored
// before (the server made a new one) is signed out with its own key.
func TestLoginAgainKeepsTheDevice(t *testing.T) {
	const oldKey = "oc_device_olddev_OLD456"
	for _, tc := range []struct {
		name         string
		storedDevice string
		// signedOut says the CLI signs the device before out itself.
		signedOut bool
	}{
		{name: "the device is kept", storedDevice: "dev_1"},
		{name: "the server made another device", storedDevice: "dev_gone", signedOut: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			storeSignIn(t, h, auth.SignIn{DeviceKey: oldKey, DeviceID: tc.storedDevice})
			shareSession(t, h.api.srv.URL, oldKey, "ses_shared")
			h.api.on("DELETE /v2/agent-sessions/ses_shared", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			start := browserSignIn(h, signInAnswer(testDeviceKey, true))
			h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			h.ok("login", "--no-open")
			if start.DeviceID != tc.storedDevice {
				t.Fatalf("device_id = %q, want %q", start.DeviceID, tc.storedDevice)
			}
			c := h.api.callsTo("DELETE /v2/me/device")
			if (len(c) == 1) != tc.signedOut || (tc.signedOut && c[0].Auth != "Bearer "+oldKey) {
				t.Fatalf("sign-outs of the device before = %+v, want by the CLI: %v", c, tc.signedOut)
			}
			// The kept device's old key is off: its session is ended with
			// the new one.
			wantEnder := oldKey
			if !tc.signedOut {
				wantEnder = testDeviceKey
			}
			if e := h.api.callsTo("DELETE /v2/agent-sessions/ses_shared"); len(e) != 1 || e[0].Auth != "Bearer "+wantEnder {
				t.Fatalf("the shared session was ended with %+v", e)
			}
			if h.object()["previous_key_revoked"] != true {
				t.Fatalf("login = %s", h.stdout)
			}
			if stored(t, "device-key") != testDeviceKey || stored(t, "device") != "dev_1" {
				t.Fatal("the new sign-in was not stored")
			}
			h.mustNotContain(testDeviceKey, oldKey)
		})
	}
}

// The device recorded at one API is never sent to another: it is a hint
// for the server that made it.
func TestLoginSendsTheDeviceOnlyToItsOwnAPI(t *testing.T) {
	h := ownerHarness(t)
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(auth.SignIn{DeviceKey: "oc_device_olddev_OLD456", DeviceID: "dev_elsewhere"}, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	start := browserSignIn(h, signInAnswer(testDeviceKey, true))
	h.ok("login", "--no-open")
	if start.DeviceID != "" {
		t.Fatalf("device_id = %q was sent to another API", start.DeviceID)
	}
}

// --auth-key - stores a machine's auth key: one line of standard
// input, checked as a machine's.
func TestLoginWithAnAuthKeyFromStdin(t *testing.T) {
	h := ownerHarness(t)
	h.in = testVaultAuthKey + "\nnot read\n"
	h.ok("login", "--auth-key", "-")
	h.mustNotContain(testVaultAuthKey)
	got := h.object()
	if got["status"] != "ok" || got["manages"] != false || got["email"] != nil ||
		string(mustJSON(t, got["machine"])) != `{"id":"mch_1","name":"ci-runner"}` || got["expires_at"] != "2027-02-18T10:00:00Z" {
		t.Fatalf("login = %s", h.stdout)
	}
	if stored(t, "auth-key") != testVaultAuthKey || stored(t, "device") != "" || stored(t, "api-key") != "" {
		t.Fatal("the auth key was not stored alone")
	}
	if c := h.api.callsTo("GET /v2/identity"); len(c) != 1 || c[0].Auth != "Bearer "+testVaultAuthKey {
		t.Fatalf("the auth key was not checked: %+v", c)
	}
	if len(h.api.allCalls()) != 1 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

// A device key an approval just made that cannot be checked is held by
// nobody: the device is signed out with it, nothing is stored, and the
// answer says the stored key of the device the approval kept is off.
func TestABrowserSignInThatCannotBeCheckedSignsTheDeviceOut(t *testing.T) {
	const oldKey = "oc_device_adambp_OLD456"
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_1"})
	browserSignIn(h, signInAnswer(testDeviceKey, true))
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "Try again later.")
	})
	h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	e := h.fails(exitcode.CodeUnavailable, exitcode.Error, "login", "--no-open")
	if !strings.Contains(e.Error, "could not check the key") || !strings.Contains(e.Error, "the new device was signed out") ||
		!strings.Contains(e.Error, "stored key was replaced") {
		t.Fatalf("error = %+v", e)
	}
	if c := h.api.callsTo("DELETE /v2/me/device"); len(c) != 1 || c[0].Auth != "Bearer "+testDeviceKey {
		t.Fatalf("calls = %+v, want one with the new key", c)
	}
	if stored(t, "device-key") != oldKey {
		t.Fatal("the stored sign-in changed")
	}
	h.mustNotContain(testDeviceKey, oldKey)
}

// A pasted auth key of a paused machine is refused as what it is, with
// how to turn the machine on, and is not stored.
func TestLoginWithAPausedMachinesAuthKey(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	})
	h.in = testVaultAuthKey + "\n"
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "login", "--auth-key", "-")
	if !strings.Contains(e.Error, "This identity is paused.") || !strings.Contains(e.Action, "onecli machines resume") {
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
		{name: "a device key as an API key", args: []string{"--api-key", "-"}, stdin: testDeviceKey, code: exitcode.CodeValidation},
		{name: "a device key as an auth key", args: []string{"--auth-key", "-"}, stdin: testDeviceKey, code: exitcode.CodeValidation},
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
			h.mustNotContain(testKey, testAuthKey, testDeviceKey, testToken, "oc_auth_unknown_KEY000")
			if len(h.api.allCalls()) != tc.calls {
				t.Fatalf("calls = %+v, want %d", h.api.allCalls(), tc.calls)
			}
			for _, name := range []string{"api-key", "auth-key", "device-key", "device"} {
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

	// A stored API key and no device: this starts agent sessions as the
	// person, by hand.
	if got := h.object(); got["device"] != nil || got["manages"] != true || stored(t, "auth-key") != "" {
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

// A sign-in link lasts 5 minutes at the server. A longer wait could only
// end in "expired", so it is refused before anything is sent, and the
// refusal says why. A wait of the link's whole life is fine.
func TestLoginWaitsAtMostAsLongAsALinkLasts(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--timeout", "6m")
	if !strings.Contains(e.Error, "a sign-in link lasts 5 minutes") || !strings.Contains(e.Error, "--timeout can be at most 5m") {
		t.Fatalf("error = %q", e.Error)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a refused wait called the API: %+v", h.api.allCalls())
	}
	h.ok("login", "--timeout", "5m", "--dry-run")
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
		wantErr  string // in the error's words
	}{
		{name: "pending then ok", session: cliSession, opened: true, wantNote: "Your browser opens in a moment. Check that the page shows this code:\n\n    abcd-ef01\n\nBrowser did not open? Use this link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{`{"status":"pending"}`, `{"status":"pending"}`, signInAnswer(testDeviceKey, true)}},
		{name: "no open only prints", session: cliSession, args: []string{"--no-open"}, wantNote: "Open the sign-in link below. Check that the page shows this code:\n\n    abcd-ef01\n\nSign-in link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{signInAnswer(testDeviceKey, true)}},
		{name: "no browser starts", session: cliSession, openErr: errors.New("no xdg-open"), wantNote: "http://localhost:1/auth/cli?code=abcdef0123456789\nNo browser could be opened here. Open the sign-in link above.\n",
			polls: []string{signInAnswer(testDeviceKey, true)}},
		// The wait for the person can last minutes. A connection lost in the
		// middle is not an answer: the wait goes on, and says so once.
		{name: "a lost connection is ridden out", session: cliSession, opened: true, wantNote: "Lost the connection to OneCLI. Still waiting: trying again\n",
			polls: []string{dropConnection, dropConnection, signInAnswer(testDeviceKey, true)}},
		{name: "expired", session: cliSession, polls: []string{`{"status":"expired"}`}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true,
			wantErr: "a sign-in link lasts 5 minutes"},
		{name: "times out", session: cliSession, polls: []string{`{"status":"pending"}`}, args: []string{"--timeout", "1s"}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "unknown status", session: cliSession, polls: []string{`{"status":"weird"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a bad device key", session: cliSession, polls: []string{signInAnswer("oc_key_not_a_device_key", true)}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "no device key", session: cliSession, polls: []string{`{"status":"ok","manages":true}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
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
				if e := h.fails(tc.code, tc.exit, args...); !strings.Contains(e.Error, tc.wantErr) {
					t.Fatalf("error %q lacks %q", e.Error, tc.wantErr)
				}
			} else {
				h.ok(args...)
				if h.object()["email"] != "ada@example.com" {
					t.Fatalf("login = %s", h.stdout)
				}
				if stored(t, "device-key") != testDeviceKey {
					t.Fatal("the device key was not stored")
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
			h.mustNotContain(testDeviceKey)
		})
	}
}

// The sign-in says which agent runs it, so the dashboard can name the key
// "Dana's Claude": --kind first, else the one guessed from the environment,
// else nothing at all. It always names the device.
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
			start := browserSignIn(h, signInAnswer(testDeviceKey, true))
			h.ok(append([]string{"login", "--no-open"}, tc.args...)...)
			if start.Kind != tc.want || start.DeviceName != machineName() {
				t.Fatalf("the sign-in said %+v, want kind %q", *start, tc.want)
			}
			// Nothing is sent that the sign-in does not have: no empty field.
			raw := h.api.callsTo("POST /v1/auth/cli/session")[0].Raw
			if strings.Contains(raw, `""`) || strings.Contains(raw, "use_only") || strings.Contains(raw, "device_id") {
				t.Fatalf("session body = %s", raw)
			}
		})
	}
}

// --device-name names the device a first sign-in makes, in place of the
// hostname: an app that signs in beside its person says which one it is.
// The key goes to the folder ONECLI_CREDENTIALS_DIR names, and the home
// folder gets nothing.
func TestLoginNamesItsDeviceAndStoresInTheNamedFolder(t *testing.T) {
	h := ownerHarness(t)
	named := filepath.Join(t.TempDir(), "my-app", "onecli")
	t.Setenv(config.CredentialsDirVar, named)
	start := browserSignIn(h, signInAnswer(testDeviceKey, false))
	h.ok("login", "--no-open", "--use-only", "--device-name", "ada-mbp · my-app")
	if start.DeviceName != "ada-mbp · my-app" || !start.UseOnly || start.DeviceID != "" {
		t.Fatalf("the sign-in asked for %+v", *start)
	}
	for name, want := range map[string]string{"device-key": testDeviceKey, "device": "dev_1", "api-host": h.api.srv.URL} {
		got, err := os.ReadFile(filepath.Join(named, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s in the named folder: %v, and it does not hold what the sign-in gave", name, err)
		}
	}
	if _, err := os.Stat(storedFile(t, "device-key")); !os.IsNotExist(err) {
		t.Fatalf("the home folder got a device key too: %v", err)
	}
	h.mustNotContain(testDeviceKey)
}

// A device's name follows a session's rule, and is for a browser sign-in.
func TestLoginRefusesAnOddDeviceName(t *testing.T) {
	h := ownerHarness(t)
	for _, name := range []string{strings.Repeat("a", 65), "   ", "two\nlines"} {
		e := h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--no-open", "--device-name", name)
		if !strings.Contains(e.Error, "--device-name") {
			t.Fatalf("error = %+v", e)
		}
	}
	// With a pasted key no device is named. The key is one the server takes,
	// so the refusal is the flag's: without it this sign-in would succeed.
	h.in = testVaultAuthKey + "\n"
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--auth-key", "-", "--device-name", "ci")
	if !strings.Contains(e.Error, "--device-name cannot be used with --auth-key") {
		t.Fatalf("error = %+v", e)
	}
	if stored(t, "auth-key") != "" {
		t.Fatal("the refused key was stored")
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a refused sign-in called the API: %+v", h.api.allCalls())
	}
}

// A new sign-in signs out the device this one was before, with its own
// key, once the new sign-in is stored. A key the server no longer takes is
// left as it is; only a failure the person can act on is a warning, and
// the sign-in still works. A pasted key stored before is only replaced,
// never revoked.
func TestLoginSignsOutTheDeviceItReplaces(t *testing.T) {
	const oldKey = "oc_device_olddev_OLD456"
	const warning = "could not sign out the device this device key is of"
	for _, tc := range []struct {
		name   string
		stored auth.SignIn
		// noAPI: no API was recorded beside the key.
		noAPI   bool
		status  int // what DELETE /v2/me/device answers
		called  bool
		revoked bool
		warned  bool
		// oldWarned: the warning that the old key's API is not known.
		oldWarned bool
	}{
		{name: "the device is signed out", stored: auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_old"}, status: 204, called: true, revoked: true},
		{name: "a key the server no longer takes", stored: auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_old"}, status: 401, called: true},
		{name: "a server error warns", stored: auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_old"}, status: 500, called: true, warned: true},
		// Nothing says which API the old key is for: it is sent nowhere,
		// and the person is told to sign it out.
		{name: "a key with no API", stored: auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_old"}, noAPI: true, status: 204, oldWarned: true},
		{name: "a pasted API key", stored: auth.SignIn{APIKey: "oc_key_person_OLD456"}},
		{name: "nothing stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if !tc.stored.Empty() {
				storeSignIn(t, h, tc.stored)
				if tc.noAPI {
					if err := os.Remove(storedFile(t, "api-host")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.status != 0 {
				h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
				})
			}
			h.in = testKey + "\n"
			h.ok("login", "--api-key", "-")

			calls := h.api.callsTo("DELETE /v2/me/device")
			if called := len(calls) == 1; called != tc.called || len(calls) > 1 {
				t.Fatalf("sign-out calls = %+v, want called %v", calls, tc.called)
			}
			if tc.called && calls[0].Auth != "Bearer "+oldKey {
				t.Fatalf("signed out with %q, not the replaced key", calls[0].Auth)
			}
			if got := h.object()["previous_key_revoked"] == true; got != tc.revoked {
				t.Fatalf("previous_key_revoked = %v, want %v", got, tc.revoked)
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned != tc.warned {
				t.Fatalf("warned = %v, want %v\nstderr: %s", warned, tc.warned, h.stderr)
			}
			if warned := strings.Contains(h.stderr.String(), "did not record its API"); warned != tc.oldWarned {
				t.Fatalf("warned of an old key with no API = %v, want %v\nstderr: %s", warned, tc.oldWarned, h.stderr)
			}
			if stored(t, "api-key") != testKey || stored(t, "device-key") != "" {
				t.Fatal("the new key was not stored alone")
			}
			if stored(t, "api-host") != h.api.srv.URL {
				t.Fatalf("the API recorded is %q", stored(t, "api-host"))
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
	storeSignIn(t, h, auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"})
	t.Setenv("CLAUDECODE", "1")
	h.ok("login", "--dry-run", "--use-only")
	payload, _ := h.object()["payload"].(map[string]any)
	request, _ := payload["request"].(map[string]any)
	body, _ := request["body"].(map[string]any)
	if payload["browser"] != true || request["path"] != "/v1/auth/cli/session" || body["kind"] != "claude" ||
		body["use_only"] != true || body["device_id"] != "dev_1" {
		t.Fatalf("dry-run payload = %v", payload)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a dry run called the API: %+v", h.api.allCalls())
	}
}

// A pasted auth key of the machine stored before turns nothing off: a
// pasted key may be in use somewhere else. The session filed under the key
// before is ended with that key, the one that started it.
func TestPastingAnotherAuthKeyOfTheMachineRevokesNothing(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{AuthKey: testVaultAuthKey})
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
	if w := h.api.writes(); len(w) != 1 {
		t.Fatalf("writes = %+v, want the session's end alone", w)
	}
	if stored(t, "auth-key") != testVaultAuthKeyNext {
		t.Fatal("the pasted key was not stored")
	}
	h.mustNotContain(testVaultAuthKey, testVaultAuthKeyNext)
}

// A sign-in whose key cannot be written leaves this device signed out,
// and nothing would ever turn off what it held: the device before is
// signed out, and so is the one the approval just made, which nobody
// holds.
func TestLoginThatCannotBeStoredSignsTheDevicesOut(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to any folder")
	}
	const oldKey = "oc_device_olddev_OLD456"
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{DeviceKey: oldKey, DeviceID: "dev_gone"})
	browserSignIn(h, signInAnswer(testDeviceKey, true))
	h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	dir := filepath.Dir(storedKeyFile(t))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	e := h.fails(exitcode.CodeError, exitcode.Error, "login", "--no-open")
	if !strings.Contains(e.Error, "could not be stored") || !strings.Contains(e.Error, "signed out") || !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("error = %+v", e)
	}
	// The next step names the folder this sign-in is kept in.
	if !strings.Contains(e.Action, "(~/.onecli/credentials)") {
		t.Fatalf("action = %q", e.Action)
	}
	var got []string
	for _, c := range h.api.callsTo("DELETE /v2/me/device") {
		got = append(got, strings.TrimPrefix(c.Auth, "Bearer "))
	}
	if !slices.Equal(got, []string{oldKey, testDeviceKey}) {
		t.Errorf("DELETE /v2/me/device was called by %d keys, want the old key then the new one", len(got))
	}
	if stored(t, "device-key") == testDeviceKey {
		t.Fatal("a key was stored")
	}
	h.mustNotContain(testDeviceKey, oldKey)
}

// With the sign-in kept in the folder ONECLI_CREDENTIALS_DIR names, the
// next step of one that cannot be stored names that folder. The default
// one is not where this sign-in goes, so making it writable would change
// nothing.
func TestLoginThatCannotBeStoredNamesItsOwnFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to any folder")
	}
	h := ownerHarness(t)
	named := filepath.Join(t.TempDir(), "my-app", "onecli")
	t.Setenv(config.CredentialsDirVar, named)
	storeSignIn(t, h, auth.SignIn{DeviceKey: "oc_device_olddev_OLD456", DeviceID: "dev_gone"})
	browserSignIn(h, signInAnswer(testDeviceKey, true))
	h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	if err := os.Chmod(named, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(named, 0o700) })
	e := h.fails(exitcode.CodeError, exitcode.Error, "login", "--no-open")
	if !strings.Contains(e.Error, "could not be stored") || !strings.Contains(e.Action, "("+named+")") || strings.Contains(e.Action, "~/.onecli") {
		t.Fatalf("error = %+v", e)
	}
}

// The folder an error names is the one in use: the named one, dev's, or
// the default.
func TestCredentialsFolderShown(t *testing.T) {
	t.Setenv(config.CredentialsDirVar, "")
	t.Setenv("ONECLI_ENV", "")
	if got := credentialsFolderShown(); got != "~/.onecli/credentials" {
		t.Errorf("default: %q", got)
	}
	t.Setenv("ONECLI_ENV", "dev")
	if got := credentialsFolderShown(); got != "~/.onecli/credentials-dev" {
		t.Errorf("dev: %q", got)
	}
	// The named folder wins over dev's, as it does for the sign-in itself.
	named := filepath.Join(t.TempDir(), "my-app", "onecli")
	t.Setenv(config.CredentialsDirVar, named)
	if got := credentialsFolderShown(); got != named {
		t.Errorf("named: %q, want %q", got, named)
	}
}

// The line a person reads never needs a part of the answer that a
// sign-in may lack.
func TestLoginViewWithNoDeviceAndNoPerson(t *testing.T) {
	h := newHarness(t).terminal()
	f := h.factory()
	if err := f.Printer().Print(loginResult{Status: "ok"}, loginView); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.stdout.String(), "Signed in") {
		t.Fatalf("text = %q", h.stdout)
	}
}

// Every kind of sign-in ends its text with the same next steps: each
// only starts agent sessions, so each works for all of them. The JSON
// has none.
func TestLoginViewEndsWithNextSteps(t *testing.T) {
	steps := []string{"onecli exec -- <command>", "onecli run -- claude", "onecli sessions create --services all"}
	for name, r := range map[string]loginResult{
		"a device that manages": {Status: "ok", Email: "ada@example.com", Device: &refOut{ID: "dev_1", Name: "ada-mbp"}, Manages: true},
		"a --use-only device":   {Status: "ok", Email: "ada@example.com", Device: &refOut{ID: "dev_1", Name: "ada-mbp"}},
		"a machine's auth key":  {Status: "ok", Machine: &refOut{ID: "mch_1", Name: "ci"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t).terminal()
			if err := h.factory().Printer().Print(r, loginView); err != nil {
				t.Fatal(err)
			}
			text := h.stdout.String()
			for _, s := range steps {
				if !strings.Contains(text, s) {
					t.Fatalf("text has no %q: %q", s, text)
				}
			}
			h = newHarness(t)
			if err := h.factory().Printer().Print(r, loginView); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(h.stdout.String(), "onecli exec") {
				t.Fatalf("JSON = %s", h.stdout)
			}
		})
	}
}
