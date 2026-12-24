package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// runDryRun runs `onecli run --dry-run` with args and returns its payload.
func runDryRun(t *testing.T, h *harness, args ...string) map[string]any {
	t.Helper()
	h.ok(append([]string{"run", "--dry-run"}, args...)...)
	h.mustNotContain(testToken, testKey, testPEM)
	payload, _ := h.object()["payload"].(map[string]any)
	return payload
}

// With a session held here, run uses its token. Nothing else is asked of
// the server but the session itself.
func TestRunWithTheSessionHeldHere(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{name: "agent.env", setup: func(t *testing.T, dir string) { writeEnvFile(t, dir) }},
		{name: "token variable", setup: func(t *testing.T, _ string) { t.Setenv(sessionenv.TokenVar, testToken) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			tc.setup(t, dir)
			h := newHarness(t)
			payload := runDryRun(t, h, "sh")
			if payload["config"] != "session-token" {
				t.Fatalf("config = %v", payload["config"])
			}
			if _, has := payload["vault"]; has {
				t.Fatalf("payload names a vault: %v", payload)
			}
			names := []string{}
			for _, n := range payload["env_injected"].([]any) {
				names = append(names, n.(string))
			}
			for _, want := range []string{"HTTPS_PROXY", "SSL_CERT_FILE", "GH_TOKEN", "ONECLI_GIT_CONFIG_AT", "GIT_CONFIG_COUNT"} {
				if !slices.Contains(names, want) {
					t.Fatalf("env_injected = %v lacks %s", names, want)
				}
			}
			for _, c := range h.api.allCalls() {
				if strings.HasPrefix(c.Path, "/v1/") && c.Path != "/v1/gateway/ca" {
					t.Fatalf("run called %s", c.Path)
				}
			}
			// Its services are already picked.
			h.fails(exitcode.CodeValidation, exitcode.Error, "run", "--services", "github", "--", "sh")
		})
	}
}

func TestRunWithNoWayInNamesLoginAndSignup(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "run", "--", "sh")
	if !strings.Contains(e.Action, "onecli login") || !strings.Contains(e.Action, "onecli signup --computer agent") {
		t.Fatalf("action = %q", e.Action)
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls with no way in", n)
	}
}

// --enforce is refused for a run whose sign-in is kept in the folder
// ONECLI_CREDENTIALS_DIR names: the sandbox hides the folders keys are
// kept in by default, and would leave that one readable. It is refused
// before a session is started or the API is called, whichever sandbox the
// agent would get, and the folder is no reason to refuse a run without
// --enforce.
func TestRunEnforceRefusesASignInKeptInANamedFolder(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	t.Setenv(config.CredentialsDirVar, filepath.Join(t.TempDir(), "my-app", "onecli"))
	// claude gets its own sandbox and codex the OneCLI one: both are refused.
	for _, args := range [][]string{
		{"run", "--enforce", "--", "claude"},
		{"run", "--enforce", "--", "codex"},
		{"run", "--enforce", "--dry-run", "--", "sh"},
	} {
		e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		if !strings.Contains(e.Error, "--enforce cannot be used with "+config.CredentialsDirVar) ||
			!strings.Contains(e.Action, "unset "+config.CredentialsDirVar) {
			t.Fatalf("%v: error = %+v", args, e)
		}
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls for a refused run", n)
	}

	// Without --enforce the folder refuses nothing: this run fails only for
	// having no sign-in there. Nor does --enforce with no folder named.
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "run", "--", "sh")
	t.Setenv(config.CredentialsDirVar, "")
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "run", "--enforce", "--", "sh")
}

// Flags after the command belong to the command, as for exec.
func TestRunLeavesTheCommandsFlags(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	payload := runDryRun(t, h, "sh", "-c", "x", "--json", "--dry-run")
	args, _ := json.Marshal(payload["args"])
	if string(args) != `["sh","-c","x","--json","--dry-run"]` {
		t.Fatalf("args = %s", args)
	}
}

// Each tool finds the gateway's certificate under a name of its own, so one
// name left out is one tool that cannot reach the gateway: the AWS CLI's S3
// transfer commands (s3 cp, s3 rm) read AWS_CA_BUNDLE alone and, without it,
// try again for minutes. A command onecli starts must get every name
// agent.env points at a certificate.
func TestChildEnvSetsEveryTrustNameOfAgentEnv(t *testing.T) {
	const bundle = "/tmp/bundle.pem"
	agentEnv := sessionenv.Settings{
		Token: testToken, Scheme: "http", Address: "gw.example.com:10255",
		CAFile: "/session/ca.pem", BundleFile: "/session/bundle.pem",
	}
	cfg := &api.GatewayConfig{Env: map[string]string{"HTTPS_PROXY": "http://x:t@gw.example.com:10255"}}
	env := NewFactory("test").childEnv(cfg, bundle, true)

	var names []string
	for _, kv := range agentEnv.Pairs() {
		if kv[1] == agentEnv.CAFile || kv[1] == agentEnv.BundleFile {
			names = append(names, kv[0])
		}
	}
	if !slices.Contains(names, "AWS_CA_BUNDLE") || len(names) < 8 {
		t.Fatalf("agent.env's certificate names = %v", names)
	}
	for _, name := range names {
		if got := envLookup(env, name); got != bundle {
			t.Errorf("%s = %q, want the bundle the command trusts", name, got)
		}
	}
}

func TestHeldRunConfigMatchesAgentEnv(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	f := h.factory()
	cfg, err := f.heldRunConfig(t.Context(), f.SessionAPI(), true, sessionenv.ProxyName{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Env["HTTPS_PROXY"] != "http://x:"+testToken+"@gw.example.com:10255" || cfg.CACertificate != testPEM {
		t.Fatalf("cfg = %+v", cfg)
	}
	for _, k := range caTrustKeys {
		if _, ok := cfg.Env[k]; ok {
			t.Fatalf("%s must be set from the combined bundle, not agent.env", k)
		}
	}
	env := NewFactory("test").childEnv(cfg, "/tmp/bundle.pem", true)
	for _, want := range []string{"SSL_CERT_FILE=/tmp/bundle.pem", "PGSSLROOTCERT=/tmp/bundle.pem", "NODE_USE_ENV_PROXY=1"} {
		if !slices.Contains(env, want) {
			t.Fatalf("child env lacks %s", want)
		}
	}
	if !slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, "NODE_OPTIONS=") && strings.Contains(kv, undiciWarningFlag)
	}) {
		t.Fatal("the Node proxy warning is not muted")
	}
	if _, err := os.Stat(filepath.Join(dir, sessionenv.CAFileName)); err != nil && len(h.api.callsTo("GET /v1/gateway/ca")) == 0 {
		t.Fatal("the certificate came from nowhere")
	}
}

func TestUpsertProxyURLRefreshesASessionToken(t *testing.T) {
	content := "[network]\nproxy_url = \"http://x:oc_agent_old@gw:1\"\n"
	updated, status := upsertGatewayProxyURL(content, "http://x:oc_agent_new@gw:1")
	if status != proxyURLRefreshed || !strings.Contains(updated, "oc_agent_new") {
		t.Fatalf("status = %v, content = %q", status, updated)
	}
}

// The local forwarder of an earlier run with a sign-in is onecli's own
// value too: its port and password change on every run.
func TestUpsertProxyURLRefreshesALocalForwarder(t *testing.T) {
	content := "[network]\nproxy_url = \"http://onecli:oldpw@127.0.0.1:40001\"\n"
	updated, status := upsertGatewayProxyURL(content, "http://onecli:newpw@127.0.0.1:40002")
	if status != proxyURLRefreshed || !strings.Contains(updated, "newpw@127.0.0.1:40002") {
		t.Fatalf("status = %v, content = %q", status, updated)
	}
	// A proxy of the person's own on loopback is left alone.
	mine := "[network]\nproxy_url = \"http://127.0.0.1:8080\"\n"
	if _, status := upsertGatewayProxyURL(mine, "http://onecli:newpw@127.0.0.1:40002"); status != proxyURLForeign {
		t.Fatalf("status = %v, want the person's proxy left alone", status)
	}
}

// A run owns its session: never the shared one, short, with the services
// --services names, extended while the agent runs and ended when it exits.
func TestRunOwnsAShortSessionAndEndsIt(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	h.api.on("GET /v2/vaults/vlt_1/services", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		page(w, fixServices[:2])
	}))
	h.ok("exec", "--", "true") // the shared session, which a run leaves alone
	c := &runOptions{f: h.factory(), Services: []string{"github", "Stripe"}, Args: []string{"claude"}}
	src, err := c.runSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s.count() != 2 || sess.SessionID != "ses_s2" {
		t.Fatalf("started %d, run holds %s: want a session of its own", s.count(), sess.SessionID)
	}
	b := s.started[1]
	if host, _ := os.Hostname(); string(mustJSON(t, b["services"])) != `["svc_1","svc_2"]` || b["expiresIn"] != 900.0 ||
		b["name"] != "claude · "+host {
		t.Fatalf("body %v", b)
	}
	if cached, _ := heldSource(t, h, sessionstore.Session{}).store.Lookup(sess.Key); cached.SessionID != "ses_s1" {
		t.Fatalf("the shared cache holds %s", cached.SessionID)
	}

	// The forwarder gets the session and the choices, and holds them.
	// They come in its settings alone: a round trip through the pipe's
	// JSON, with no key in its environment.
	data, _ := json.Marshal(forwarderSettings{Password: "pw", Key: testKey,
		Session: &forwarderSession{Secret: "SECRET", API: src.api, Ref: src.ref, Services: src.services, Name: src.name, Session: sess}})
	settings, err := readForwarderSettings(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	keyless := h.factory()
	keyless.SignIn = func() auth.SignIn { return auth.SignIn{} }
	fwd, password, secret, err := sessionForwarder(keyless, settings)
	if err != nil || password != "pw" || secret != "SECRET" {
		t.Fatalf("forwarder: %v", err)
	}
	if fwd.name != src.name || fwd.store != nil || fwd.life != runSessionLife || fwd.cur.SessionID != "ses_s2" || len(fwd.services) != 2 {
		t.Fatalf("forwarder source = %+v", fwd.cur)
	}
	// Running low: the same session, extended by the run's short life.
	fwd.cur.ExpiresAt = time.Now().Add(2 * time.Minute)
	if again, err := fwd.Session(t.Context()); err != nil || again.SessionID != "ses_s2" || s.count() != 2 {
		t.Fatalf("keep-alive: %v, %d starts", err, s.count())
	}
	if c := h.api.callsTo("PATCH /v2/agent-sessions/ses_s2"); len(c) != 1 || c[0].Body["expiresIn"] != 900.0 {
		t.Fatalf("extend = %+v", c)
	}
	// The agent exits: the session ends, and nothing starts another.
	fwd.end(t.Context())
	if len(s.ended) != 1 || s.ended[0] != "ses_s2" {
		t.Fatalf("ended %v", s.ended)
	}
	if _, err := fwd.Upstream(t.Context()); err == nil || s.count() != 2 {
		t.Fatal("a call went through after the run's session ended")
	}
}

func TestRunDryRunWithASignIn(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.api.on("GET /v2/vaults/vlt_2/services", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		page(w, []api.Service{fixServices[2]})
	}))
	payload := runDryRun(t, h, "--vault", "Production", "--services", fixServices[2].Name, "sh")
	if payload["config"] != "sign-in" || payload["vault"] != "Production" ||
		string(mustJSON(t, payload["services"])) != `["`+fixServices[2].Name+`"]` {
		t.Fatalf("payload %v", payload)
	}
	payload = runDryRun(t, h, "--vault", "Production", "sh")
	if payload["services"] != "all" {
		t.Fatalf("payload %v", payload)
	}
	if s.count() != 0 {
		t.Fatal("a dry run started a session")
	}
	// A service the vault lacks stops the run before any session starts.
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "run", "--vault", "Production", "--services", "nope", "--", "sh")
	if s.count() != 0 {
		t.Fatal("a session started for a service the vault lacks")
	}
}

// With an auth key, a run and an exec start their sessions as the
// identity: the auth key starts and ends them, and the API key beside it
// is used for none of that. With an API key alone, the API key starts
// them, as it did before identities.
func TestTheAuthKeyStartsTheSessions(t *testing.T) {
	for _, tc := range []struct {
		name, key, authKey, starter string
	}{
		{name: "both keys", key: testKey, authKey: testAuthKey, starter: testAuthKey},
		{name: "an auth key alone", authKey: testAuthKey, starter: testAuthKey},
		{name: "an API key alone", key: testKey, starter: testKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s := sessionHarness(t, sessionVaults[:1])
			h.key, h.authKey = tc.key, tc.authKey
			h.ok("exec", "--", "true")
			c := &runOptions{f: h.factory(), Args: []string{"claude"}}
			src, err := c.runSource(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			sess, err := src.Session(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if len(s.starters) != 2 || s.starters[0] != tc.starter || s.starters[1] != tc.starter {
				t.Fatalf("started with %q, want %q", s.starters, tc.starter)
			}
			// The run's helper is handed that one key, and ends the
			// session with it.
			if src.key != tc.starter {
				t.Fatalf("the run's source holds another key")
			}
			src.end(t.Context())
			if len(s.ended) != 1 || s.ended[0] != sess.SessionID {
				t.Fatalf("ended %v", s.ended)
			}
			// Every call that starts, changes or ends a session is the
			// starter's. (A read of the vaults is the API key's, when
			// there is one.)
			for _, call := range h.api.allCalls() {
				if strings.HasPrefix(call.Path, "/v2/agent-sessions") && call.Auth != "Bearer "+tc.starter {
					t.Fatalf("%s %s carried another key", call.Method, call.Path)
				}
			}
		})
	}
}

// The helper of a run takes the key the run started its session with,
// whatever its kind. A sign-in with 'onecli login' is a device key: a
// helper that refused it left the agent a proxy nothing listens on.
func TestTheRunHelperTakesEveryKindOfKeyARunStartsWith(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	sess := sessionstore.Session{SessionID: "ses_1", Token: testToken, VaultID: "vlt_1", VaultName: "Team",
		ExpiresAt: time.Now().Add(time.Hour), Gateway: sessionstore.Gateway{Address: "gw.example.com:10255", Scheme: "http"}, CAPEM: testPEM}
	settingsFor := func(key string) forwarderSettings {
		return forwarderSettings{Password: "pw", Key: key,
			Session: &forwarderSession{Secret: "SECRET", API: h.api.srv.URL, Ref: "vlt_1", Name: "claude", Session: sess}}
	}
	if err := sess.Check(); err != nil {
		t.Fatalf("the test's session is not one the helper takes: %v", err)
	}
	for name, key := range map[string]string{"a device key": testDeviceKey, "an auth key": testAuthKey, "an API key": testKey} {
		if _, _, _, err := sessionForwarder(h.factory(), settingsFor(key)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, key := range map[string]string{"a session's token": testToken, "some text": "not a key", "no key": "oc_"} {
		_, _, _, err := sessionForwarder(h.factory(), settingsFor(key))
		if err == nil || !strings.Contains(err.Error(), "is not a OneCLI key") {
			t.Errorf("%s was taken as a key: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%s: the refusal repeats the value", name)
		}
	}
}

// Every command onecli starts with gateway access gets the git rewrites
// after the settings the shell passes git, each once, and GH_TOKEN is
// always the placeholder: a token of the shell never reaches it. run and
// exec build their child's environment with the same two functions, one
// per kind of session.
func TestChildEnvSetsGitAndGHOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  func(t *testing.T, f *Factory) []string
	}{
		{"held session for run and exec", func(t *testing.T, f *Factory) []string {
			cfg, err := f.heldRunConfig(t.Context(), f.SessionAPI(), false, sessionenv.ProxyName{})
			if err != nil {
				t.Fatal(err)
			}
			return f.childEnv(cfg, "/tmp/bundle.pem", true)
		}},
		{"signed in for run and exec", func(_ *testing.T, f *Factory) []string {
			sess := sessionstore.Session{VaultID: "vlt_1", Token: testRunToken, CAPEM: testPEM}
			cfg := runForwarderConfig(sess, "http://onecli:pw@127.0.0.1:4242", runHandle(4242, rand.Text()), true)
			return f.sessionChildEnv(cfg, "/tmp/bundle.pem")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			writeEnvFile(t, dir)
			t.Setenv("GH_TOKEN", "ghp_fromTheShell")
			// One setting of the shell's own, which the rewrites go after.
			t.Setenv("GIT_CONFIG_COUNT", "1")
			t.Setenv("GIT_CONFIG_KEY_0", "safe.directory")
			t.Setenv("GIT_CONFIG_VALUE_0", "/work")
			h := newHarness(t)
			env := tc.env(t, h.factory())
			want := [][2]string{
				{"GH_TOKEN", sessionenv.GHTokenPlaceholder},
				{"GIT_CONFIG_KEY_0", "safe.directory"},
				{"GIT_CONFIG_VALUE_0", "/work"},
				{"ONECLI_GIT_CONFIG_AT", "1"},
				{"GIT_CONFIG_KEY_1", "url.https://github.com/.insteadOf"},
				{"GIT_CONFIG_VALUE_1", "git@github.com:"},
				{"GIT_CONFIG_KEY_4", "url.https://gist.github.com/.insteadOf"},
				{"GIT_CONFIG_VALUE_4", "ssh://git@gist.github.com/"},
				{"GIT_CONFIG_COUNT", "5"},
			}
			if runtime.GOOS == "windows" { // one more, for git with Windows' own TLS
				want[len(want)-1][1] = "6"
			}
			for _, kv := range want {
				var got []string
				for _, e := range env {
					if name, value, _ := strings.Cut(e, "="); name == kv[0] {
						got = append(got, value)
					}
				}
				if len(got) != 1 || got[0] != kv[1] {
					t.Errorf("%s = %q, want once %q", kv[0], got, kv[1])
				}
			}
		})
	}
}
