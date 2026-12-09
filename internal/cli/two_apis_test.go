package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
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
		// route is a call the command must make with the session's token.
		route string
		// code and exit are what the command answers; "" and 0 for success.
		code string
		exit int
		// key says the command also signs in as the person.
		key bool
	}{
		{name: "run", args: []string{"run", "--", "sh"}, route: "GET /v1/skill/gateway"},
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
			found := false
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
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "connect")
	if len(seen) != 1 || seen[0] != "GET /v2/agent-sessions/me Bearer "+testToken {
		t.Fatalf("the file's API saw %v", seen)
	}
	if calls := h.api.allCalls(); carried(calls, testToken) {
		t.Fatalf("another API saw the file's token: %+v", calls)
	}
}

// A session's token is good only at the API that issued it, and the CLI
// cannot know that API unless it is named. A token with no API named
// anywhere (not ONECLI_API_HOST, not a config with api-host, not an
// agent.env that holds this token and names its API) is refused before
// any call: otherwise it would go to the hosted API, and a self-hosted
// session's token would be sent to a server that never issued it.
func TestATokenThatNamesNoAPIIsSentNowhere(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		stdin string
		// shell says the token is in ONECLI_AGENT_TOKEN.
		shell bool
	}{
		{name: "status", args: []string{"status"}, shell: true},
		{name: "services", args: []string{"services"}, shell: true},
		{name: "check", args: []string{"check", "GET", "https://api.github.com/user"}, shell: true},
		{name: "request", args: []string{"request", "svc_2", "--no-wait"}, shell: true},
		{name: "exec", args: []string{"exec", "--", "true"}, shell: true},
		{name: "run", args: []string{"run", "--", "sh"}, shell: true},
		{name: "attach", args: []string{"attach", "claude"}, shell: true},
		{name: "disconnect", args: []string{"disconnect"}, shell: true},
		{name: "connect --from-env", args: []string{"connect", "--from-env"}, shell: true},
		{name: "connect --token -", args: []string{"connect", "--token", "-"}, stdin: testToken + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			if tc.shell {
				t.Setenv(sessionenv.TokenVar, testToken)
			}
			h := newHarness(t)
			h.noAPINamed, h.in = true, tc.stdin
			e := h.fails(exitcode.CodeValidation, exitcode.Error, tc.args...)
			if e.Error != "This token names no API." || !strings.Contains(e.Action, "set ONECLI_API_HOST to the API that issued it") {
				t.Fatalf("error = %+v", e)
			}
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Fatalf("calls were made with a token that names no API: %+v", calls)
			}
			if len(h.execed) != 0 {
				t.Fatal("a command was started")
			}
			h.mustNotContain(testToken)
		})
	}

	// agent.env names the API of the token it holds: that is named.
	t.Run("agent.env names its API", func(t *testing.T) {
		_, dir := sessionHome(t)
		h := newHarness(t)
		h.noAPINamed = true
		if _, err := sessionenv.Write(dir, sessionenv.Settings{
			SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: h.api.sessionSrv.URL,
			Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
			BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
		}); err != nil {
			t.Fatal(err)
		}
		h.ok("status")
		// Another token in the shell is not the file's: the file's API
		// does not speak for it.
		t.Setenv(sessionenv.TokenVar, testRunToken)
		before := len(h.api.allCalls())
		h.fails(exitcode.CodeValidation, exitcode.Error, "status")
		if len(h.api.allCalls()) != before {
			t.Fatal("a call was made with the shell's token")
		}
	})

	// Removing only what is here sends nothing, so it needs no API.
	t.Run("disconnect --local-only", func(t *testing.T) {
		_, dir := sessionHome(t)
		writeEnvFile(t, dir)
		h := newHarness(t)
		h.noAPINamed = true
		h.fails(exitcode.CodeValidation, exitcode.Error, "disconnect")
		if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); err != nil {
			t.Fatal("agent.env was removed by a refused disconnect")
		}
		h.ok("disconnect", "--local-only")
		if len(h.api.allCalls()) != 0 {
			t.Fatalf("calls: %+v", h.api.allCalls())
		}
	})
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
