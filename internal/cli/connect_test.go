package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/testnet"
)

// ---- connect ----

const pollSecret = "oc_poll_SECRET"

// requestStarted answers a new agent session request.
func requestStarted(expiresAt string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "asr_1", "userCode": "KTRM-DQWX", "verificationUrl": "https://app.example.com/connect-agent",
			"pollToken": pollSecret, "expiresAt": expiresAt, "interval": 5})
	}
}

// startedSession is the answer that ends a wait: the session, with its
// token and the gateway.
func startedSession() map[string]any {
	return map[string]any{"id": "ses_9", "name": "bot", "vaultId": "vlt_1", "status": "live", "serviceCount": 2,
		"expiresAt": "2026-12-08T10:00:00Z", "token": testToken,
		"gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"}}
}

const (
	routeRequests = "POST /v2/agent-session-requests"
	routePoll     = "POST /v2/agent-session-requests/asr_1/token"
)

// With no token and no vault, connect asks a person: it shows the link
// and the code, polls, and writes agent.env with the session's token. The
// poll token and the session's token are in no output.
func TestConnectAsksAPersonAndWritesAgentEnv(t *testing.T) {
	home, dir := sessionHome(t)
	t.Setenv("CLAUDECODE", "1")
	h := newHarness(t)
	h.api.on(routeRequests, requestStarted(time.Now().Add(15*time.Minute).UTC().Format(time.RFC3339)))
	polls := 0
	h.api.on(routePoll, func(w http.ResponseWriter, _ *http.Request) {
		polls++
		switch polls {
		case 1:
			writeV2Error(w, 400, "authorization_pending", "Not yet.")
		case 2:
			writeV2Error(w, 400, "slow_down", "Too soon.")
		default:
			writeJSON(w, 200, startedSession())
		}
	})
	h.ok("connect", "--name", "bot", "--timeout", "1h")
	res := h.object()
	if res["session_id"] != "ses_9" || res["vault_id"] != "vlt_1" || res["expires_at"] != "2026-12-08T10:00:00Z" ||
		res["gateway"] != "http://gw.example.com:10255" {
		t.Fatalf("result = %v", res)
	}
	started := h.api.callsTo(routeRequests)
	if len(started) != 1 || started[0].Body["kind"] != "claude" || started[0].Body["name"] != "bot" || started[0].Auth != "" {
		t.Fatalf("request = %+v", started)
	}
	// No terminal: one JSON line on stderr for the program to relay.
	var waiting connectWaiting
	if err := json.Unmarshal([]byte(strings.SplitN(h.stderr.String(), "\n", 2)[0]), &waiting); err != nil ||
		waiting.UserCode != "KTRM-DQWX" || !strings.Contains(waiting.VerificationURL, "connect-agent") {
		t.Fatalf("the person is not shown the link and code: %s", h.stderr)
	}
	h.mustNotContain(pollSecret, testToken)
	want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}
	if len(h.slept) != 3 || h.slept[0] != want[0] || h.slept[2] != want[2] {
		t.Fatalf("sleeps = %v, want %v", h.slept, want)
	}
	for _, c := range h.api.callsTo(routePoll) {
		if c.Body["pollToken"] != pollSecret {
			t.Fatalf("poll body = %v", c.Body)
		}
	}

	envPath := filepath.Join(dir, sessionenv.FileName)
	st, err := os.Stat(envPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("agent.env: %v mode %v", err, st)
	}
	vals, _ := sessionenv.Read(envPath)
	if vals[sessionenv.TokenVar] != testToken || vals["HTTPS_PROXY"] != "http://x:"+testToken+"@gw.example.com:10255" ||
		vals[sessionenv.SessionIDVar] != "ses_9" || vals[sessionenv.VaultIDVar] != "vlt_1" {
		t.Fatalf("agent.env = %v", vals)
	}
	// The api that started the session, so the agent's own calls go back
	// to it and not to the hosted default.
	if vals[sessionenv.APIHostVar] != h.api.sessionSrv.URL {
		t.Fatalf("%s = %q, want %q", sessionenv.APIHostVar, vals[sessionenv.APIHostVar], h.api.sessionSrv.URL)
	}
	// The poll token is in no file.
	for _, p := range []string{envPath, filepath.Join(dir, sessionenv.CAFileName), filepath.Join(home, ".profile")} {
		data, _ := os.ReadFile(p)
		if strings.Contains(string(data), pollSecret) {
			t.Fatalf("%s holds the poll token", p)
		}
	}
	profile, _ := os.ReadFile(filepath.Join(home, ".profile"))
	if !strings.Contains(string(profile), sessionenv.ProfileLine(envPath)) {
		t.Fatalf("the profile does not read agent.env: %q", profile)
	}
}

func TestConnectShowsAPersonPlainWords(t *testing.T) {
	sessionHome(t)
	h := newHarness(t).terminal()
	h.api.on(routeRequests, requestStarted(""))
	h.api.on(routePoll, func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 400, "access_denied", "No.") })
	h.run("connect", "--timeout", "1m")
	if !strings.Contains(h.stderr.String(), "The page shows a code. It must be KTRM-DQWX: if it shows another, they should not go on.") || strings.Contains(h.stderr.String(), `"user_code"`) {
		t.Fatalf("stderr = %q", h.stderr)
	}
	if !strings.Contains(h.stderr.String(), "✗ your person did not start the session") {
		t.Fatalf("the error is not for a person: %q", h.stderr)
	}
}

func TestConnectEndsOfAWait(t *testing.T) {
	cases := []struct {
		name   string
		answer func(w http.ResponseWriter)
		code   string
		exit   int
	}{
		{"denied", func(w http.ResponseWriter) { writeV2Error(w, 400, "access_denied", "No.") }, exitcode.CodeAccessDenied, exitcode.Forbidden},
		{"expired", func(w http.ResponseWriter) { writeV2Error(w, 400, "expired_token", "Over.") }, exitcode.CodeExpired, exitcode.Error},
		{"bad poll token", func(w http.ResponseWriter) { writeV2Error(w, 401, "unauthenticated", "Invalid poll token.") }, exitcode.CodeAuthRequired, exitcode.AuthRequired},
		{"timeout", func(w http.ResponseWriter) { writeV2Error(w, 400, "authorization_pending", "Not yet.") }, exitcode.CodeExpired, exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			h := newHarness(t)
			h.api.on(routeRequests, requestStarted(""))
			h.api.on(routePoll, func(w http.ResponseWriter, _ *http.Request) { tc.answer(w) })
			h.fails(tc.code, tc.exit, "connect", "--timeout", "1m")
			if _, serr := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(serr) {
				t.Fatal("agent.env written")
			}
		})
	}
}

// Too many requests came from this address: connect shows the server's
// words as they are, and the wait in minutes with the commands to run.
// Nothing is written.
func TestConnectRateLimitedSaysTheWaitAndTheOtherWay(t *testing.T) {
	const serverWords = "Too many requests from this address. Try again in 59 minutes. Or your person can start the agent session in the dashboard and give you its token (ONECLI_AGENT_TOKEN): that needs no request."
	_, dir := sessionHome(t)
	h := newHarness(t)
	h.api.on(routeRequests, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3497")
		writeV2Error(w, 429, "rate_limited", serverWords)
	})
	e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "connect")
	want := "wait 59 minutes (3497 seconds), then run 'onecli connect' again. With a token from whoever can manage your session, run 'ONECLI_API_HOST=<api> onecli connect --token -' with the API that issued it"
	if e.Action != want || e.Error != serverWords {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	if _, serr := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(serr) {
		t.Fatal("agent.env written")
	}
}

// connectForms are the ways connect starts a session that is not held
// yet: asking a person, where there is no sign-in, and with the sign-in,
// on the vault it picks or the one --vault names.
var connectForms = map[string]struct {
	harness func(*testing.T) *harness
	args    []string
}{
	"asking": {func(t *testing.T) *harness {
		h := ownerHarness(t)
		h.key = ""
		return h
	}, []string{"connect", "--timeout", "1m"}},
	"the sign-in": {func(t *testing.T) *harness {
		h := ownerHarness(t)
		t.Setenv(vaultEnvVar, "vlt_1")
		return h
	}, []string{"connect"}},
	"a vault": {ownerHarness, []string{"connect", "--vault", "vlt_1"}},
}

// One session per place: a place that holds a live one must disconnect
// first, whichever way it connects.
func TestConnectRefusesWhenThisPlaceHoldsASession(t *testing.T) {
	for name, tc := range connectForms {
		t.Run(name, func(t *testing.T) {
			h := tc.harness(t)
			writeEnvFile(t, os.Getenv(sessionenv.HomeVar))
			e := h.fails(exitcode.CodeConflict, exitcode.Conflict, tc.args...)
			if !strings.Contains(e.Action, "onecli disconnect") {
				t.Fatalf("action = %q", e.Action)
			}
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes while a session is held", n)
			}
		})
	}
}

func TestConnectRefusesAnUnsafeID(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	h.api.on(routeRequests, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "../agent-sessions", "userCode": "A", "verificationUrl": "u", "pollToken": "p", "expiresAt": "", "interval": 5})
	})
	if h.run("connect", "--timeout", "1m") == 0 {
		t.Fatal("polled an unsafe id")
	}
	for _, c := range h.api.allCalls() {
		if strings.Contains(c.Path, "/token") {
			t.Fatalf("polled with an unsafe id: %s", c.Path)
		}
	}
}

// A token already held comes from standard input or the environment,
// never the command line. It is checked, written to agent.env, and never
// printed.
func TestConnectWithATokenAlreadyHeld(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		stdin string
		env   string
	}{
		{name: "from standard input", args: []string{"connect", "--token", "-"}, stdin: testToken + "\n"},
		{name: "from the environment", args: []string{"connect", "--from-env"}, env: testToken},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			t.Setenv(sessionenv.TokenVar, tc.env)
			h := newHarness(t)
			h.in = tc.stdin
			h.ok(tc.args...)
			if res := h.object(); res["session_id"] != "ses_1" || res["vault_id"] != "vlt_1" {
				t.Fatalf("result = %v", res)
			}
			h.mustNotContain(testToken)
			vals, _ := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
			if vals[sessionenv.TokenVar] != testToken {
				t.Fatalf("agent.env = %v", vals)
			}
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes: a held token starts nothing", n)
			}
		})
	}
}

func TestConnectRefusals(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		stdin string
		env   string
		code  string
		exit  int
	}{
		{name: "a token on the command line", args: []string{"connect", "--token", testToken}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "not a token on stdin", args: []string{"connect", "--token", "-"}, stdin: "oc_key_nope\n", code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "nothing on stdin", args: []string{"connect", "--token", "-"}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "from-env with nothing set", args: []string{"connect", "--from-env"}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "a token the server refuses", args: []string{"connect", "--from-env"}, env: "oc_agent_ended", code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
		{name: "token and vault", args: []string{"connect", "--token", "-", "--vault", "vlt_1"}, code: exitcode.CodeUsage, exit: exitcode.Error},
		{name: "services without a vault", args: []string{"connect", "--services", "github"}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "a life without a vault", args: []string{"connect", "--for", "7d"}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "a name with a held token", args: []string{"connect", "--from-env", "--name", "bot"}, env: testToken, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "an empty vault", args: []string{"connect", "--vault", ""}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "a kind that is not a label", args: []string{"connect", "--kind", "Claude Code!"}, code: exitcode.CodeValidation, exit: exitcode.Error},
		{name: "a vault with no sign-in", args: []string{"connect", "--vault", "vlt_1"}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
		{name: "an argument", args: []string{"connect", testToken}, code: exitcode.CodeUsage, exit: exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			t.Setenv(sessionenv.TokenVar, tc.env)
			h := newHarness(t)
			h.in = tc.stdin
			h.fails(tc.code, tc.exit, tc.args...)
			// A value that may be a secret is never repeated.
			h.mustNotContain(testToken, "oc_key_nope", "oc_agent_ended")
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes before the refusal", n)
			}
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
				t.Fatal("agent.env written")
			}
		})
	}
}

// With --vault, the person's own key starts the session: for all the
// vault's services, or the ones named, for as long as --for says.
func TestConnectWithVaultStartsASessionWithThePersonsKey(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]any
	}{
		{name: "all services, the server's hour", args: nil, want: map[string]any{"services": "all"}},
		{name: "named services, for a week", args: []string{"--services", "github,Stripe", "--for", "7d", "--name", "bot"},
			want: map[string]any{"services": []any{"svc_1", "svc_2"}, "expiresIn": 604800.0, "name": "bot"}},
		{name: "until ended", args: []string{"--no-expiry"}, want: map[string]any{"services": "all", "noExpiry": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			dir := os.Getenv(sessionenv.HomeVar)
			h.ok(append([]string{"connect", "--vault", "Team", "--no-profile"}, tc.args...)...)
			if res := h.object(); res["session_id"] != "ses_new" || res["vault_id"] != "vlt_1" {
				t.Fatalf("result = %v", res)
			}
			h.mustNotContain(sessionCanary, testKey)
			calls := h.api.callsTo("POST /v2/agent-sessions")
			if len(calls) != 1 || calls[0].Auth != "Bearer "+testKey || calls[0].Body["vaultId"] != "vlt_1" || calls[0].Idempotency != "" {
				t.Fatalf("calls = %+v", calls)
			}
			for _, k := range []string{"services", "expiresIn", "noExpiry", "name"} {
				got, want := calls[0].Body[k], tc.want[k]
				if gj, _ := json.Marshal(got); string(gj) != string(mustJSON(t, want)) {
					t.Errorf("%s = %s, want %s", k, gj, mustJSON(t, want))
				}
			}
			vals, _ := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
			if vals[sessionenv.TokenVar] != sessionCanary || vals[sessionenv.SessionIDVar] != "ses_new" {
				t.Fatalf("agent.env = %v", vals)
			}
		})
	}
}

// Plain connect on a computer with a sign-in starts the session with it,
// as connect --vault does: nobody is asked, no link and no code are
// shown. The vault is the one the sign-in's other commands use, and the
// end is left to the server.
func TestPlainConnectStartsASessionWithTheSignIn(t *testing.T) {
	cases := []struct {
		name string
		// key and authKey are the sign-in. vaults are the ones it reaches,
		// env what ONECLI_VAULT names and project what .onecli.json does.
		key, authKey string
		vaults       []api.Vault
		env, project string
		want         string
	}{
		{name: "the only vault", key: testKey, vaults: sessionVaults[:1], want: "vlt_1"},
		{name: "a machine's auth key", authKey: testAuthKey, vaults: sessionVaults[:1], want: "vlt_1"},
		{name: "the vault ONECLI_VAULT names", key: testKey, vaults: sessionVaults, env: "production", want: "vlt_2"},
		{name: "the vault .onecli.json names", key: testKey, vaults: sessionVaults, project: "Production", want: "vlt_2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, s := sessionHarness(t, tc.vaults)
			h.key, h.authKey = tc.key, tc.authKey
			dir := os.Getenv(sessionenv.HomeVar)
			t.Setenv(vaultEnvVar, tc.env)
			if tc.project != "" {
				writeFile(t, projectFileName, `{"vault": "`+tc.project+`"}`)
			}
			h.ok("connect", "--no-profile")
			if res := h.object(); res["session_id"] != "ses_s1" || res["vault_id"] != tc.want {
				t.Fatalf("result = %v", res)
			}
			h.mustNotContain(testRunToken, testKey, testAuthKey)
			if n := len(h.api.callsTo(routeRequests)); n != 0 {
				t.Fatalf("%d requests to a person although this computer has a sign-in", n)
			}
			if strings.Contains(h.stderr.String(), "user_code") || !strings.Contains(h.stderr.String(), "Using vault ") {
				t.Fatalf("stderr = %q", h.stderr)
			}
			if s.count() != 1 || s.starters[0] != tc.key+tc.authKey {
				t.Fatalf("%d sessions started, by %q", s.count(), s.starters)
			}
			body := s.started[0]
			if body["vaultId"] != tc.want || body["services"] != "all" {
				t.Fatalf("body = %v", body)
			}
			// No end is named: the server's default holds, not one of the CLI's.
			for _, k := range []string{"expiresIn", "expiresAt", "noExpiry"} {
				if _, named := body[k]; named {
					t.Fatalf("the request names an end (%s): %v", k, body)
				}
			}
			vals, _ := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
			if vals[sessionenv.TokenVar] != testRunToken || vals[sessionenv.SessionIDVar] != "ses_s1" {
				t.Fatalf("agent.env = %v", vals)
			}
		})
	}
}

// A sign-in that reaches several vaults, with none named and nobody at a
// terminal to pick: connect lists them and starts nothing. It never
// falls back to asking a person with a link.
func TestPlainConnectWithSeveralVaultsListsThemAndAsksNobody(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	dir := os.Getenv(sessionenv.HomeVar)
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "connect")
	if !strings.Contains(e.Error, "Team (vlt_1)") || !strings.Contains(e.Error, "Production (vlt_2)") ||
		!strings.Contains(e.Action, "--vault <vault>") {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	if n := len(h.api.writes()); n != 0 || s.count() != 0 {
		t.Fatalf("%d writes, %d sessions started", n, s.count())
	}
	if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
		t.Fatal("agent.env written")
	}
}

// With a sign-in, the services, the password managers and the end go
// with plain connect too: the vault is the one the sign-in picks.
func TestPlainConnectWithASignInTakesServicesAndAnEnd(t *testing.T) {
	h := ownerHarness(t)
	t.Chdir(t.TempDir())
	t.Setenv(vaultEnvVar, "Team")
	h.ok("connect", "--no-profile", "--services", "github,Stripe", "--sources", "bitwarden", "--for", "7d")
	calls := h.api.callsTo("POST /v2/agent-sessions")
	if len(calls) != 1 || calls[0].Body["vaultId"] != "vlt_1" || calls[0].Body["expiresIn"] != 604800.0 {
		t.Fatalf("calls = %+v", calls)
	}
	if got := string(mustJSON(t, calls[0].Body["services"])) + string(mustJSON(t, calls[0].Body["sourceIds"])); got != `["svc_1","svc_2"]["src_1"]` {
		t.Fatalf("services and sources = %s", got)
	}
	h.mustNotContain(sessionCanary, testKey)
}

// With no sign-in, what a session can use and when it ends are not the
// agent's to say, and the refusal says who decides.
func TestConnectSaysWhyServicesAndAnEndAreRefused(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  string
		want string
	}{
		{name: "no sign-in", args: []string{"connect", "--services", "github"},
			want: "--services, --sources, --for and --no-expiry need a sign-in ('onecli login'): with none, your person picks them on the page the link opens"},
		{name: "a held token", args: []string{"connect", "--from-env", "--for", "7d"}, env: testToken,
			want: "--services, --sources, --for and --no-expiry do not go with a token you already hold: its session has them already"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, tc.env)
			h := newHarness(t)
			if e := h.fails(exitcode.CodeValidation, exitcode.Error, tc.args...); e.Error != tc.want {
				t.Fatalf("error = %q", e.Error)
			}
			if n := len(h.api.allCalls()); n != 0 {
				t.Fatalf("%d calls before the refusal", n)
			}
		})
	}
}

// Where there is no agent session, the next step says what plain connect
// does in that place: with a sign-in it starts one, with none it asks.
func TestTheNextStepSaysWhatConnectDoesHere(t *testing.T) {
	for name, tc := range map[string]struct{ key, want string }{
		"a sign-in":  {testKey, actionConnectSignIn},
		"no sign-in": {"", actionConnectAsk},
	} {
		t.Run(name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key = tc.key
			if e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "disconnect"); e.Action != tc.want {
				t.Fatalf("action = %q, want %q", e.Action, tc.want)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestConnectNoCertificateStartsNothing(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	h.api.on("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	if h.run("connect", "--timeout", "1m") == 0 {
		t.Fatal("connected with no certificate")
	}
	if n := len(h.api.callsTo(routeRequests)); n != 0 {
		t.Fatalf("%d requests started with no certificate", n)
	}
	if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
		t.Fatal("agent.env written with no certificate")
	}
}

func TestConnectDryRunSendsNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		// key is the person's key ("" for a place with no sign-in), and
		// vault what ONECLI_VAULT names.
		key, vault, path string
	}{
		"asking":       {[]string{"connect", "--dry-run"}, "", "", "/v2/agent-session-requests"},
		"the sign-in":  {[]string{"connect", "--services", "github", "--dry-run"}, testKey, "Team", "/v2/agent-sessions"},
		"a vault":      {[]string{"connect", "--vault", "Team", "--services", "github", "--dry-run"}, testKey, "", "/v2/agent-sessions"},
		"a held token": {[]string{"connect", "--from-env", "--dry-run"}, testKey, "", "/v2/agent-sessions/me"},
	} {
		t.Run(name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key = tc.key
			t.Setenv(vaultEnvVar, tc.vault)
			t.Setenv(sessionenv.TokenVar, testToken)
			dir := os.Getenv(sessionenv.HomeVar)
			h.ok(tc.args...)
			res := h.object()
			req, _ := res["payload"].(map[string]any)["request"].(map[string]any)
			if res["dry_run"] != true || req["path"] != tc.path {
				t.Fatalf("dry run = %v", res)
			}
			h.mustNotContain(testToken, testKey)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("a dry run made %d writes", n)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("a dry run wrote files")
			}
		})
	}
}

// An agent.env with no session token in it is no session. Every agent
// command says to connect, none crashes on it, and nothing in it is sent.
func TestAnAgentEnvWithNoTokenIsNoSession(t *testing.T) {
	_, dir := sessionHome(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const other = "not_a_session_token_SECRET"
	body := "export ONECLI_VAULT_ID='vlt_1'\nexport HTTPS_PROXY='http://x:" + other + "@gw.example.com:10255'\n"
	envPath := filepath.Join(dir, sessionenv.FileName)
	if err := os.WriteFile(envPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	for _, args := range [][]string{{"status"}, {"services"}, {"check", "GET", "https://api.github.com/user"},
		{"exec", "--", "true"}} {
		e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, args...)
		if !strings.Contains(e.Error, "holds no session token") || !strings.Contains(e.Action, "onecli connect") {
			t.Fatalf("%v: %+v", args, e)
		}
		h.mustNotContain(other)
	}
	for _, c := range h.api.allCalls() {
		if strings.Contains(c.Auth, other) {
			t.Fatalf("a value that is no token was sent: %s %s", c.Method, c.Path)
		}
	}
	h.ok("disconnect")
	if res := h.object(); res["ended"] != false || res["agent_env_deleted"] != true {
		t.Fatalf("disconnect = %v", res)
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Fatal("agent.env is still there")
	}
}

// ---- status, services, check ----

// ---- request ----

// ---- disconnect ----

func TestConnectRefusesASharedDirBeforeWritingTheCertificate(t *testing.T) {
	_, dir := sessionHome(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	if h.run("connect", "--from-env", "--no-profile") == 0 || !strings.Contains(h.stderr.String(), "writable by group or others") {
		t.Fatalf("stderr = %s, want a refusal of the shared dir", h.stderr)
	}
	if _, err := os.Lstat(filepath.Join(dir, sessionenv.CAFileName)); !os.IsNotExist(err) {
		t.Fatal("the gateway certificate was written into a shared dir")
	}
	if n := len(h.api.callsTo("GET /v2/agent-sessions/me")); n != 0 {
		t.Fatalf("the token was sent %d times", n)
	}
}

func TestGatewayPEMIgnoresACertificateInASharedDir(t *testing.T) {
	_, dir := sessionHome(t)
	h := newHarness(t)
	f := h.factory()
	client := f.SessionAPI()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := "-----BEGIN CERTIFICATE-----\nplanted\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(filepath.Join(dir, sessionenv.CAFileName), []byte(planted), 0o644); err != nil {
		t.Fatal(err)
	}
	// Private dir: the file next to agent.env is used.
	got, err := f.gatewayPEM(t.Context(), client, dir)
	if err != nil || string(got) != planted {
		t.Fatalf("private dir: got %q, %v; want the local file", got, err)
	}
	// Shared dir: the file may be planted, so the server's is fetched.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	got, err = f.gatewayPEM(t.Context(), client, dir)
	if err != nil || string(got) != testPEM {
		t.Fatalf("shared dir: got %q, %v; want the server's certificate", got, err)
	}
}

func TestConnectWritesTheBundleAndPointsAgentEnvAtIt(t *testing.T) {
	_, dir := sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	newHarness(t).ok("connect", "--from-env", "--no-profile")
	bundle := filepath.Join(dir, sessionenv.CABundleFileName)
	data, err := os.ReadFile(bundle)
	if err != nil || string(data) != testRootPEM+testPEM {
		t.Fatalf("bundle = %q, %v; want roots then the gateway certificate", data, err)
	}
	vals, _ := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
	if vals["SSL_CERT_FILE"] != bundle || vals["REQUESTS_CA_BUNDLE"] != bundle || vals["GIT_SSL_CAINFO"] != bundle || vals["CURL_CA_BUNDLE"] != bundle {
		t.Fatalf("agent.env does not point the replacing clients at the bundle: %v", vals)
	}
	if vals["NODE_EXTRA_CA_CERTS"] != filepath.Join(dir, sessionenv.CAFileName) {
		t.Fatalf("NODE_EXTRA_CA_CERTS = %q", vals["NODE_EXTRA_CA_CERTS"])
	}
}

func TestConnectWithNoSystemRootsFailsBeforeAnyCall(t *testing.T) {
	_, dir := sessionHome(t)
	sessionenv.SystemCAPaths = []string{"/no/such/file"}
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	if h.run("connect", "--from-env", "--no-profile") == 0 || !strings.Contains(h.stderr.String(), sessionenv.ErrNoSystemRoots.Error()) {
		t.Fatalf("stderr = %s, want ErrNoSystemRoots", h.stderr)
	}
	if n := len(h.api.callsTo("GET /v2/agent-sessions/me")); n != 0 {
		t.Fatalf("the token was sent %d times", n)
	}
	for _, name := range []string{sessionenv.FileName, sessionenv.CABundleFileName} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was written", name)
		}
	}
}

func TestFetchCAWarnsOnPlainHTTPOnly(t *testing.T) {
	h := newHarness(t)
	f := h.factory()
	if _, err := f.fetchCA(t.Context(), sessionapi.New(h.api.srv.URL)); err != nil {
		t.Fatal(err)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("loopback warned: %s", h.stderr)
	}
	// A plain http host that is not loopback warns once, before any call.
	// The fetch itself fails (the host does not exist); only the warning counts.
	_, _ = f.fetchCA(t.Context(), sessionapi.New("http://onecli.invalid"))
	if strings.Count(h.stderr.String(), "plain http") != 1 {
		t.Fatalf("warned = %q", h.stderr)
	}
}

// A session is held here, and connect asks the server about it. Only
// "session_over" says it is over, so only then is another started. Any
// other answer (too many requests, a server fault, a token the server
// does not know, no answer at all) leaves it as it is: starting another
// over it would leave the held one live with no holder.
func TestConnectStartsNothingUnlessTheHeldSessionIsOver(t *testing.T) {
	cases := []struct {
		name string
		me   http.HandlerFunc
		code string
		exit int
	}{
		{name: "too many requests", code: exitcode.CodeRateLimited, exit: exitcode.Error,
			me: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "30")
				writeV2Error(w, 429, "rate_limited", "Too many requests.")
			}},
		{name: "a server fault", code: exitcode.CodeError, exit: exitcode.Error,
			me: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 500, "internal", "Something went wrong.")
			}},
		{name: "the server cannot answer", code: exitcode.CodeUnavailable, exit: exitcode.Error,
			me: func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 503, "unavailable", "Try again later.") }},
		{name: "a token the server does not know", code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			me: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			}},
		{name: "no answer", code: exitcode.CodeError, exit: exitcode.Error,
			me: func(w http.ResponseWriter, _ *http.Request) {
				conn, _, _ := w.(http.Hijacker).Hijack()
				_ = conn.Close()
			}},
	}
	for _, tc := range cases {
		for name, form := range connectForms {
			t.Run(tc.name+" "+name, func(t *testing.T) {
				h := form.harness(t)
				dir := os.Getenv(sessionenv.HomeVar)
				writeEnvFile(t, dir)
				before, _ := os.ReadFile(filepath.Join(dir, sessionenv.FileName))
				h.api.on("GET /v2/agent-sessions/me", tc.me)
				e := h.fails(tc.code, tc.exit, form.args...)
				if !strings.Contains(e.Action, "onecli disconnect") || !strings.Contains(e.Action, "no other was started") {
					t.Fatalf("action = %q", e.Action)
				}
				if n := len(h.api.writes()); n != 0 {
					t.Fatalf("%d writes over a held session that was not said to be over", n)
				}
				if after, _ := os.ReadFile(filepath.Join(dir, sessionenv.FileName)); string(after) != string(before) {
					t.Fatal("agent.env changed")
				}
			})
		}
	}

	// Over: another is started in its place.
	t.Run("session_over", func(t *testing.T) {
		h := ownerHarness(t)
		dir := os.Getenv(sessionenv.HomeVar)
		writeEnvFile(t, dir)
		h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 401, "session_over", "This agent session has ended or run out.")
		})
		h.ok("connect", "--vault", "vlt_1")
		if n := len(h.api.callsTo("POST /v2/agent-sessions")); n != 1 {
			t.Fatalf("%d sessions started", n)
		}
	})
}

// A server that runs in Docker may name its gateway by a Docker-internal
// host, which resolves only inside a container. agent.env gets the gateway
// as this machine reaches it: at the API's own host, on the gateway's
// port. A gateway named any other way is written as the server gave it.
func TestConnectWritesTheGatewayAsThisMachineReachesIt(t *testing.T) {
	cases := []struct {
		name, served, gateway, want string
	}{
		{"a Docker-internal host: the API's own", "host.docker.internal:10255", "", "127.0.0.1:10255"},
		{"a real host", "gw.example.com:10255", "", "gw.example.com:10255"},
		{"--gateway: written as the person gave it", "host.docker.internal:10255", "gateway:20255", "gateway:20255"},
		{"--gateway with a host alone keeps the port", "gw.example.com:10255", "10.0.0.7", "10.0.0.7:10255"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			before := testnet.Lookups()
			h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"id": "ses_1", "name": "linux", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
					"expiresAt": nil, "gateway": map[string]any{"address": tc.served, "scheme": "http"}})
			})
			args := []string{"connect", "--from-env"}
			if tc.gateway != "" {
				args = append(args, "--gateway", tc.gateway)
			}
			h.ok(args...)
			if n := testnet.Lookups() - before; n != 0 {
				t.Fatalf("%d names were looked up to pick the gateway's address", n)
			}
			if got := h.object()["gateway"]; got != "http://"+tc.want {
				t.Fatalf("gateway = %v, want http://%s", got, tc.want)
			}
			vals, err := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
			if err != nil {
				t.Fatal(err)
			}
			if want := "http://x:" + testToken + "@" + tc.want; vals["HTTPS_PROXY"] != want {
				t.Fatalf("HTTPS_PROXY = %q, want %q", strings.ReplaceAll(vals["HTTPS_PROXY"], testToken, "<token>"), strings.ReplaceAll(want, testToken, "<token>"))
			}
		})
	}
}

// The same rule where there is no agent.env: a token set by hand in the
// shell, for `onecli exec` and the agent settings. The gateway the server
// names is used as this machine reaches it.
func TestAShellTokensGatewayIsAsThisMachineReachesIt(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"id": "ses_1", "name": "linux", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
			"expiresAt": nil, "gateway": map[string]any{"address": "host.docker.internal:10255", "scheme": "http"}})
	})
	f := h.factory()
	cfg, err := f.heldRunConfig(t.Context(), f.SessionAPI(), false, sessionenv.ProxyUser)
	if err != nil {
		t.Fatal(err)
	}
	if want := "http://x:" + testToken + "@127.0.0.1:10255"; cfg.Env["HTTPS_PROXY"] != want {
		t.Fatalf("HTTPS_PROXY = %q", strings.ReplaceAll(cfg.Env["HTTPS_PROXY"], testToken, "<token>"))
	}
}

// A gateway address in the server's answer that cannot work is refused,
// with words that blame the answer and name the way on, and agent.env is
// not written. With --gateway naming a host and a port the person's word
// is used, whatever the server sent.
func TestConnectRefusesAServedGatewayThatCannotWork(t *testing.T) {
	for name, served := range map[string]string{
		"a port over 65535": "gw.example.com:99999", "port 0": "gw.example.com:0", "an empty port": "gw.example.com:",
		"an empty host": ":10255", "a host that is a hyphen": "-:1", "no port": "gw.example.com", "nothing": "", "IPv6": "[::1]:10255", "a user in it": "x:1@evil:2",
	} {
		t.Run(name, func(t *testing.T) {
			_, dir := sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			serve := func(h *harness) {
				h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
					writeJSON(w, 200, map[string]any{"id": "ses_1", "name": "linux", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
						"expiresAt": nil, "gateway": map[string]any{"address": served, "scheme": "http"}})
				})
			}
			h := newHarness(t)
			serve(h)
			e := h.fails(exitcode.CodeError, exitcode.Error, "connect", "--from-env", "--no-profile")
			if !strings.Contains(e.Error, "the server's answer named a gateway address that cannot be used") || !strings.Contains(e.Action, "by a host name or an IPv4 address: --gateway <host:port>") {
				t.Fatalf("the refusal must blame the server's answer and name --gateway: %+v", e)
			}
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
				t.Fatalf("agent.env was written: %v", err)
			}
			// A token with no agent.env learns the address the same way.
			h = newHarness(t)
			serve(h)
			e = h.fails(exitcode.CodeError, exitcode.Error, "exec", "--", "sh", "-c", "true")
			if !strings.Contains(e.Error, "the server's answer named a gateway address that cannot be used") {
				t.Fatalf("exec: %+v", e)
			}
			// So does a signed-in run, for the session it starts or holds.
			sh, s := sessionHarness(t, sessionVaults[:1])
			s.gateway = served
			c := &runOptions{f: sh.factory(), Args: []string{"claude"}}
			src, err := c.runSource(t.Context())
			if err == nil {
				_, err = src.Session(t.Context())
			}
			if err == nil || !strings.Contains(err.Error(), "the server's answer named a gateway address that cannot be used") {
				t.Fatalf("a run took the address: %v", err)
			}
			// CR-35: the session that run started is ended, once.
			if s.count() != 1 || len(s.ended) != 1 {
				t.Fatalf("the run started %d sessions and ended %v: want the one it started ended", s.count(), s.ended)
			}
			// The same run with the gateway named uses the person's word.
			c = &runOptions{f: sh.factory(), Args: []string{"claude"}, Gateway: "onecli_gateway:10255"}
			if src, err = c.runSource(t.Context()); err != nil {
				t.Fatal(err)
			}
			if up, err := src.Upstream(t.Context()); err != nil || up.Address != "onecli_gateway:10255" {
				t.Fatalf("a run with --gateway: %q, %v", up.Address, err)
			}
			if len(s.ended) != 1 {
				t.Fatalf("a run with --gateway ended a session: %v", s.ended)
			}

			_, dir = sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h = newHarness(t)
			serve(h)
			h.ok("connect", "--from-env", "--no-profile", "--gateway", "10.0.0.7:10255")
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); err != nil {
				t.Fatalf("with --gateway agent.env is written: %v", err)
			}
			if got := h.object()["gateway"]; got != "http://10.0.0.7:10255" {
				t.Fatalf("with --gateway the address written is %v", got)
			}
		})
	}
}

// CR-35: a session held from an earlier command, whose address cannot be
// used, is refused in the same words and never ended: this call did not
// start it.
func TestAHeldSessionWithAnAddressThatCannotBeUsedIsNotEnded(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	storedSession(t, h, time.Hour)
	dir, _ := config.CredentialsDir()
	file := filepath.Join(dir, sessionstore.FileName)
	held, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, file, strings.Replace(string(held), `"address":"gw:1"`, `"address":"gw:99999"`, 1))
	e := h.fails(exitcode.CodeError, exitcode.Error, "services")
	if !strings.Contains(e.Error, "the server's answer named a gateway address that cannot be used") {
		t.Fatalf("error = %+v", e)
	}
	if s.count() != 0 || len(s.ended) != 0 {
		t.Fatalf("started %d, ended %v: want the held session left as it is", s.count(), s.ended)
	}
}

// CR-36: a gateway named with an underscore, as a compose service is,
// is written to agent.env and read back by exec.
func TestAGatewayNameWithAnUnderscoreIsWrittenAndReadBack(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("connect", "--from-env", "--no-profile", "--gateway", "onecli_gateway:10255")
	if got := h.object()["gateway"]; got != "http://onecli_gateway:10255" {
		t.Fatalf("connect wrote %v", got)
	}
	t.Setenv(sessionenv.TokenVar, "")
	h = newHarness(t)
	h.ok("exec", "--", "sh", "-c", `printf %s "$HTTPS_PROXY"`)
	if got := h.stdout.String(); got != "http://x:"+testToken+"@onecli_gateway:10255" {
		t.Fatalf("exec: the proxy is %q", strings.ReplaceAll(got, testToken, "<token>"))
	}
}

// A refused sign-in never falls back to asking a person. Stored keys
// need a new login, while an environment key must be replaced there.
func TestConnectWithARefusedSignInSaysWhatStoppedWorking(t *testing.T) {
	for _, tc := range []struct{ name, device, auth, key, env, want string }{
		{name: "saved device", device: testDeviceKey, want: "your saved sign-in no longer works"},
		{name: "saved API key", key: testKey, want: "your saved sign-in no longer works"},
		{name: "auth key in environment", auth: testAuthKey, env: config.AuthKeyVar, want: config.AuthKeyVar},
		{name: "API key in environment", key: testKey, env: config.APIKeyVar, want: config.APIKeyVar},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.deviceKey, h.authKey, h.key = tc.device, tc.auth, tc.key
			if tc.env != "" {
				t.Setenv(tc.env, tc.auth+tc.key)
			}
			h.api.on("POST /v2/agent-sessions", func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			})
			e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "connect", "--vault", "Team")
			if !strings.Contains(e.Action, tc.want) || (tc.env == "" && !strings.Contains(e.Action, "onecli login")) {
				t.Fatalf("action = %q", e.Action)
			}
			if len(h.api.callsTo(routeRequests)) != 0 {
				t.Fatal("asked a person after the sign-in was refused")
			}
			h.mustNotContain(testDeviceKey, testAuthKey, testKey)
		})
	}
}

func TestConnectFromEnvReplacesAnOverSession(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	const fresh = "oc_agent_replacement_CANARY123"
	t.Setenv(sessionenv.TokenVar, fresh)
	h := newHarness(t)
	_, err := sessionenv.Write(dir, sessionenv.Settings{SessionID: "ses_1", VaultID: "vlt_1", Token: testToken,
		APIHost: h.api.sessionSrv.URL, Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName), BundleFile: filepath.Join(dir, sessionenv.CABundleFileName)})
	if err != nil {
		t.Fatal(err)
	}
	h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+testToken {
			writeV2Error(w, 401, sessionOverCode, "This agent session has ended or run out.")
			return
		}
		writeJSON(w, 200, map[string]any{"id": "ses_fresh", "vault": map[string]any{"id": "vlt_1"}, "gateway": fixGateway})
	})
	h.ok("connect", "--from-env")
	if got := sessionenv.HeldToken(dir); got != fresh {
		t.Fatal("the old token was not replaced")
	}
	h.mustNotContain(testToken, fresh)
}
