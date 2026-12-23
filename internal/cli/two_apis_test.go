package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/testnet"
)

// seenAt lists the calls that came in by door, as "METHOD path".
func (f *fakeAPI) seenAt(door string) []recorded {
	var out []recorded
	for _, c := range f.allCalls() {
		if c.Door == door {
			out = append(out, c)
		}
	}
	return out
}

// carried reports whether a call in calls carried credential.
func carried(calls []recorded, credential string) bool {
	for _, c := range calls {
		if strings.Contains(c.Auth, credential) {
			return true
		}
	}
	return false
}

// The session a place holds was started by one API (agent.env names it)
// and a person's sign-in may name another (the config file). Each
// credential goes to its own server and never to the other: a
// self-hosted session's token must not reach the hosted API.
func TestAHeldSessionsTokenGoesOnlyToItsOwnAPI(t *testing.T) {
	cases := []struct {
		name string
		args []string
		// route is a call the command must make with the session's token,
		// or "" when it makes none.
		route string
		// code and exit are what the command answers; "" and 0 for success.
		code string
		exit int
		// key says the command also signs in as the person.
		key bool
	}{
		// A run sends the token to no API: the proxy settings it gives
		// the agent carry it to the gateway. The skill it puts in place
		// is read with no credential (see skill_sync_test.go).
		{name: "run", args: []string{"run", "--", "sh"}},
		{name: "exec", args: []string{"exec", "--service-id", "svc_1", "--", "true"}, route: "GET /v2/agent-sessions/me/services"},
		{name: "status", args: []string{"status"}, route: "GET /v2/agent-sessions/me"},
		{name: "services", args: []string{"services"}, route: "GET /v2/agent-sessions/me/services"},
		{name: "check", args: []string{"check", "GET", "https://api.github.com/user"}, route: routeCheck},
		{name: "disconnect", args: []string{"disconnect"}, route: "DELETE /v2/agent-sessions/me"},
		{name: "connect --vault over it", args: []string{"connect", "--vault", "vlt_1"}, route: "GET /v2/agent-sessions/me",
			code: exitcode.CodeConflict, exit: exitcode.Conflict, key: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var h *harness
			if tc.key {
				h = ownerHarness(t)
			} else {
				sessionHome(t)
				h = newHarness(t)
			}
			writeEnvFile(t, os.Getenv(sessionenv.HomeVar))
			if tc.code == "" {
				h.ok(tc.args...)
			} else {
				h.fails(tc.code, tc.exit, tc.args...)
			}
			own, persons := h.api.seenAt(doorSession), h.api.seenAt(doorPerson)
			if carried(persons, testToken) {
				t.Errorf("the person's API saw the session's token: %+v", persons)
			}
			if carried(own, testKey) {
				t.Errorf("the session's API saw the person's key: %+v", own)
			}
			found := tc.route == ""
			for _, c := range own {
				if c.Method+" "+c.Path == tc.route && c.Auth == "Bearer "+testToken {
					found = true
				}
			}
			if !found {
				t.Errorf("the session's API saw no %s with the session's token: %+v", tc.route, own)
			}
			if tc.key && !carried(persons, testKey) {
				t.Errorf("the person's API saw no call with the person's key: %+v", persons)
			}
			if tc.name == "run" && len(h.execed) != 1 {
				t.Errorf("run started %d commands", len(h.execed))
			}
		})
	}
}

// A shell holds another token than agent.env does (set by hand, or left
// from an earlier session). The file's session is still asked of the API
// the file names, with the file's token: not of the API the shell's
// token goes to.
func TestTheFilesSessionIsAskedOfTheFilesAPI(t *testing.T) {
	_, dir := sessionHome(t)
	var seen []string
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		writeJSON(w, 200, map[string]any{"id": "ses_1", "name": "linux", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
			"expiresAt": nil, "gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"}})
	}))
	t.Cleanup(own.Close)
	if _, err := sessionenv.Write(dir, sessionenv.Settings{
		SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: own.URL,
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sessionenv.TokenVar, testRunToken)
	h := newHarness(t)
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "connect", "--from-env")
	if len(seen) != 1 || seen[0] != "GET /v2/agent-sessions/me Bearer "+testToken {
		t.Fatalf("the file's API saw %v", seen)
	}
	if calls := h.api.allCalls(); carried(calls, testToken) {
		t.Fatalf("another API saw the file's token: %+v", calls)
	}
}

// hostedAPI is the hosted API, where calls go when no API is named.
const hostedAPI = "https://api.onecli.sh"

// setConfigAPI names host as api-host in the config file of this test's home.
func setConfigAPI(t *testing.T, host string) {
	t.Helper()
	if err := config.SetConfigValue("api-host", host); err != nil {
		t.Fatal(err)
	}
}

// A session token with no API named beside it goes where a key goes:
// ONECLI_API_HOST, else api-host in the config file, else a stored
// sign-in's API, else the hosted API. Here the config file names the
// stand-in session API, so the calls must reach it with the token.
func TestATokenWithNoAPINamedGoesWhereAKeyGoes(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		route string
	}{
		{name: "connect --from-env", args: []string{"connect", "--from-env"}, route: "GET /v2/agent-sessions/me"},
		{name: "status", args: []string{"status"}, route: "GET /v2/agent-sessions/me"},
		{name: "disconnect", args: []string{"disconnect"}, route: "DELETE /v2/agent-sessions/me"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.args[0] == "connect" {
				t.Skip("'onecli connect' does not work on Windows yet")
			}
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			setConfigAPI(t, h.api.sessionSrv.URL)
			f := realHosts(h)
			if code := Run(t.Context(), f, tc.args); code != 0 {
				t.Fatalf("exit %d: %s", code, h.stderr)
			}
			found := false
			for _, c := range h.api.seenAt(doorSession) {
				if c.Method+" "+c.Path == tc.route && c.Auth == "Bearer "+testToken {
					found = true
				}
			}
			if !found {
				t.Fatalf("the config's API saw no %s with the token: %+v", tc.route, h.api.allCalls())
			}
		})
	}
}

// With no API named anywhere, a session token goes to the hosted API.
// The tests never reach it: the loopback guard refuses the dial, so the
// proof is the client's address and that refusal, not a real call.
func TestATokenWithNoAPINamedAtAllGoesToTheHostedAPI(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	f := realHosts(h)
	if got := f.SessionAPI().BaseURL(); got != hostedAPI {
		t.Fatalf("the session client is for %q, want the hosted API", got)
	}
	code := Run(t.Context(), f, []string{"status"})
	if code == 0 || !strings.Contains(h.stderr.String(), testnet.Refusal) {
		t.Fatalf("exit %d, want the guard's refusal: %s", code, h.stderr)
	}
	if calls := h.api.allCalls(); len(calls) != 0 {
		t.Fatalf("a stand-in was called: %+v", calls)
	}
}

// agent.env that names a self-hosted API and holds the token in use
// sends that token to its own API: not to the config's, not to the
// hosted one.
func TestAFilesTokenStillGoesToTheFilesAPI(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	setConfigAPI(t, h.api.srv.URL)
	if _, err := sessionenv.Write(dir, sessionenv.Settings{
		SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: h.api.sessionSrv.URL,
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	}); err != nil {
		t.Fatal(err)
	}
	f := realHosts(h)
	if got := f.SessionAPI().BaseURL(); got != h.api.sessionSrv.URL {
		t.Fatalf("the session client is for %q, want agent.env's API", got)
	}
	if code := Run(t.Context(), f, []string{"status"}); code != 0 {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	if !carried(h.api.seenAt(doorSession), testToken) {
		t.Fatalf("agent.env's API did not see its token: %+v", h.api.allCalls())
	}
	if carried(h.api.seenAt(doorPerson), testToken) {
		t.Fatal("the config's API saw agent.env's token")
	}
}

// A token set by hand that is not agent.env's goes to the config's API,
// or the hosted one, and never to the API of a leftover agent.env.
func TestAHandSetTokenNeverGoesToALeftoverFilesAPI(t *testing.T) {
	setup := func(t *testing.T) (*harness, *[]string) {
		_, dir := sessionHome(t)
		var fileAPI []string
		own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fileAPI = append(fileAPI, r.Method+" "+r.URL.Path)
			w.WriteHeader(500)
		}))
		t.Cleanup(own.Close)
		if _, err := sessionenv.Write(dir, sessionenv.Settings{
			SessionID: "ses_1", VaultID: "vlt_1", Token: testRunToken, APIHost: own.URL,
			Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
			BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
		}); err != nil {
			t.Fatal(err)
		}
		t.Setenv(sessionenv.TokenVar, testToken)
		return newHarness(t), &fileAPI
	}
	t.Run("config names an API", func(t *testing.T) {
		h, fileAPI := setup(t)
		setConfigAPI(t, h.api.sessionSrv.URL)
		if code := Run(t.Context(), realHosts(h), []string{"status"}); code != 0 {
			t.Fatalf("exit %d: %s", code, h.stderr)
		}
		if !carried(h.api.seenAt(doorSession), testToken) {
			t.Fatalf("the config's API did not see the token: %+v", h.api.allCalls())
		}
		if len(*fileAPI) != 0 {
			t.Fatalf("the leftover agent.env's API was called: %v", *fileAPI)
		}
	})
	t.Run("nothing named", func(t *testing.T) {
		h, fileAPI := setup(t)
		if got := realHosts(h).SessionAPI().BaseURL(); got != hostedAPI {
			t.Fatalf("the session client is for %q, want the hosted API", got)
		}
		if len(*fileAPI) != 0 {
			t.Fatalf("the leftover agent.env's API was called: %v", *fileAPI)
		}
	})
}

// A key and a session token with no API named beside it pick the same
// API, by the same rule, in each way an API can be named.
func TestAKeyAndATokenPickTheSameAPI(t *testing.T) {
	cases := []struct {
		name string
		set  func(t *testing.T)
		want string
	}{
		{name: "nothing named", set: func(*testing.T) {}, want: hostedAPI},
		{name: "variable", set: func(t *testing.T) { t.Setenv("ONECLI_API_HOST", "http://127.0.0.1:3") }, want: "http://127.0.0.1:3"},
		{name: "config file", set: func(t *testing.T) { setConfigAPI(t, "http://127.0.0.1:4") }, want: "http://127.0.0.1:4"},
		{name: "stored sign-in", set: func(t *testing.T) {
			store, err := auth.Default()
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.Replace(auth.SignIn{APIKey: testKey}, "http://127.0.0.1:5"); err != nil {
				t.Fatal(err)
			}
		}, want: "http://127.0.0.1:5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			tc.set(t)
			real := NewFactory("test")
			key, session := real.APIHost(), real.SessionAPI().BaseURL()
			if key != tc.want || session != tc.want {
				t.Fatalf("key goes to %q, token to %q, want both %q", key, session, tc.want)
			}
		})
	}
}

// The certificate beside agent.env is the one of the gateway of the
// session the file holds. With another session's token in the shell it
// is another gateway's: the certificate is fetched from the API in use,
// and the file's is left alone.
func TestTheFilesCertificateGoesWithTheFilesToken(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	const filePEM = "-----BEGIN CERTIFICATE-----\nOFTHEFILE\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(filepath.Join(dir, sessionenv.CAFileName), []byte(filePEM), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	f := h.factory()
	got, err := f.gatewayPEM(t.Context(), f.SessionAPI(), dir)
	if err != nil || string(got) != filePEM {
		t.Fatalf("the file's token in use: %q, %v", got, err)
	}
	if n := len(h.api.callsTo("GET /v1/gateway/ca")); n != 0 {
		t.Fatalf("%d fetches with the file's own certificate there", n)
	}
	t.Setenv(sessionenv.TokenVar, testRunToken)
	got, err = f.gatewayPEM(t.Context(), f.SessionAPI(), dir)
	if err != nil || string(got) != testPEM {
		t.Fatalf("another token in the shell: %q, %v", got, err)
	}
	if n := len(h.api.callsTo("GET /v1/gateway/ca")); n != 1 {
		t.Fatalf("%d fetches", n)
	}
}

// A command run with a shell token that is not the file's acts as the
// shell's session: the file's token is sent nowhere.
func TestAShellTokenThatIsNotTheFilesActsAlone(t *testing.T) {
	for _, args := range [][]string{{"status"}, {"services"}} {
		t.Run(args[0], func(t *testing.T) {
			_, dir := sessionHome(t)
			var fileAPI []string
			own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fileAPI = append(fileAPI, r.Method+" "+r.URL.Path)
				w.WriteHeader(500)
			}))
			t.Cleanup(own.Close)
			if _, err := sessionenv.Write(dir, sessionenv.Settings{
				SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: own.URL,
				Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
				BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
			}); err != nil {
				t.Fatal(err)
			}
			const shell = "oc_agent_test_SHELL321"
			t.Setenv(sessionenv.TokenVar, shell)
			h := newHarness(t)
			for _, route := range []string{"GET /v2/agent-sessions/me", "GET /v2/agent-sessions/me/services"} {
				inner := h.api.defaults(route)
				h.api.on(route, func(w http.ResponseWriter, r *http.Request) {
					// The stand-in knows the shell's session as it knows the held one.
					r.Header.Set("Authorization", "Bearer "+testToken)
					inner(w, r)
				})
			}
			h.ok(args...)
			calls := h.api.allCalls()
			if len(calls) == 0 || !carried(calls, shell) || carried(calls, testToken) {
				t.Fatalf("calls = %+v, want the shell's token and never the file's", calls)
			}
			if len(fileAPI) != 0 {
				t.Fatalf("the file's API was called: %v", fileAPI)
			}
		})
	}
}
