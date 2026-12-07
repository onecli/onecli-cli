package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// ---- connect ----

func TestConnectWritesAgentEnvAndNeverTheToken(t *testing.T) {
	home, dir := agentEnv(t)
	h := newHarness(t)
	h.ok("connect", testToken, "--name", "bot")
	res := h.object()
	if res["agent_id"] != "agt_1" || res["created"] != true {
		t.Fatalf("result = %v", res)
	}
	envPath := filepath.Join(dir, agentenv.FileName)
	st, err := os.Stat(envPath)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("agent.env: %v mode %v", err, st)
	}
	vals, _ := agentenv.Read(envPath)
	if vals[agentenv.CredentialVar] != testCred || vals["HTTPS_PROXY"] != "http://x:"+testCred+"@gw.example.com:10255" {
		t.Fatalf("agent.env = %v", vals)
	}
	// The api that minted the credential, so the agent's own calls go back
	// to it and not to the hosted default.
	if vals[agentenv.APIHostVar] != h.api.srv.URL {
		t.Fatalf("%s = %q, want %q", agentenv.APIHostVar, vals[agentenv.APIHostVar], h.api.srv.URL)
	}
	// The token is in no file and not in the output.
	for _, p := range []string{envPath, filepath.Join(dir, agentenv.CAFileName), filepath.Join(home, ".profile")} {
		data, _ := os.ReadFile(p)
		if strings.Contains(string(data), testToken) {
			t.Fatalf("%s holds the connect token", p)
		}
	}
	for _, s := range []string{h.stdout.String(), h.stderr.String()} {
		if strings.Contains(s, testToken) || strings.Contains(s, testCred) {
			t.Fatalf("the output holds a secret: %s", s)
		}
	}
	calls := h.api.callsTo("POST /v2/agents")
	if len(calls) != 1 || calls[0].Auth != "Bearer "+testToken || calls[0].Body["name"] != "bot" || calls[0].Held != "" {
		t.Fatalf("trade calls = %+v", calls)
	}
	profile, _ := os.ReadFile(filepath.Join(home, ".profile"))
	if !strings.Contains(string(profile), agentenv.ProfileLine(envPath)) {
		t.Fatalf("profile = %q", profile)
	}
}

func TestConnectReadsForAPersonAtATerminal(t *testing.T) {
	agentEnv(t)
	h := newHarness(t).terminal()
	h.ok("connect", testToken, "--no-profile")
	out := h.stdout.String()
	if !strings.HasPrefix(out, "✓ Connected as linux-ab12 (agt_1) to vault vlt_1\n") || !strings.Contains(out, "gw.example.com:10255") {
		t.Fatalf("text = %q", out)
	}
	if strings.Contains(out, testCred) || strings.Contains(out, "{") {
		t.Fatalf("the terminal got JSON or a secret: %q", out)
	}
}

func TestConnectSendsTheHeldCredential(t *testing.T) {
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.api.on("POST /v2/agents", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"id": "agt_1", "name": "linux-ab12", "vaultId": "vlt_1", "runtime": "linux",
			"createdAt": "x", "expiresAt": nil, "gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"}})
	})
	h.ok("connect", testToken, "--no-profile")
	if res := h.object(); res["created"] != false {
		t.Fatalf("result = %v", res)
	}
	if calls := h.api.callsTo("POST /v2/agents"); calls[0].Held != testCred {
		t.Fatalf("held header = %q", calls[0].Held)
	}
	vals, _ := agentenv.Read(filepath.Join(dir, agentenv.FileName))
	if vals[agentenv.CredentialVar] != testCred {
		t.Fatal("a kept agent must leave agent.env as it is")
	}
}

func TestConnectSendsTheKind(t *testing.T) {
	cases := []struct {
		name string
		sign string // an agent sign set for the run, or ""
		flag string
		want any // the body's kind; nil when none is sent
	}{
		{name: "guessed from the agent's sign", sign: "CLAUDECODE", want: "claude"},
		{name: "--kind wins over the sign", sign: "CLAUDECODE", flag: "codex", want: "codex"},
		{name: "nothing says", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentEnv(t)
			if tc.sign != "" {
				t.Setenv(tc.sign, "1")
			}
			h := newHarness(t)
			args := []string{"connect", testToken, "--no-profile"}
			if tc.flag != "" {
				args = append(args, "--kind", tc.flag)
			}
			h.ok(args...)
			if got := h.api.callsTo("POST /v2/agents")[0].Body["kind"]; got != tc.want {
				t.Fatalf("kind = %v, want %v", got, tc.want)
			}
		})
	}
}

// With no token or vault, connect asks for approval through a sign-up,
// which carries the kind too.
func TestConnectWithApprovalSendsTheKind(t *testing.T) {
	cases := []struct {
		name, flag, want string
	}{
		{name: "guessed", want: "openclaw"},
		{name: "--kind wins over the sign", flag: "hermes", want: "hermes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentEnv(t)
			t.Setenv("OPENCLAW_SHELL", "exec")
			h := newHarness(t)
			args := []string{"connect", "--timeout", "1m", "--dry-run"}
			if tc.flag != "" {
				args = append(args, "--kind", tc.flag)
			}
			h.ok(args...)
			var res struct {
				Payload struct {
					Request struct {
						Path string
						Body map[string]any
					}
				}
			}
			if err := json.Unmarshal(h.stdout.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			if res.Payload.Request.Path != "/v2/agent-signups" || res.Payload.Request.Body["kind"] != tc.want {
				t.Fatalf("request = %+v, want a sign-up with kind %s", res.Payload.Request, tc.want)
			}
			if n := len(h.api.allCalls()); n != 0 {
				t.Fatalf("dry run made %d calls", n)
			}
		})
	}
}

func TestConnectRefusals(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		handler http.HandlerFunc
		code    string // "" when any failure will do
		exit    int
		noCall  bool
		action  string
	}{
		{name: "explicit empty token", args: []string{""}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "not a token", args: []string{"oc_key_abc"}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "token with a quote", args: []string{"oc_connect_a'b"}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "both token and credential", args: []string{testToken, "--credential", testCred}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "name with a quote", args: []string{testToken, "--name", `a"b`}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "empty name", args: []string{testToken, "--name", ""}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "a kind that is not a label", args: []string{testToken, "--kind", "Claude Code!"}, code: exitcode.CodeValidation, exit: exitcode.Error, noCall: true},
		{name: "two tokens", args: []string{testToken, testToken}, code: exitcode.CodeUsage, exit: exitcode.Error, noCall: true},
		{name: "unknown flag", args: []string{testToken, "--bogus"}, code: exitcode.CodeUsage, exit: exitcode.Error, noCall: true},
		{name: "token refused", args: []string{testToken},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			},
			code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
		{name: "on another vault", args: []string{testToken},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 409, "conflict", "This agent is connected to Work. Send replace.", map[string]string{"field": "replace", "issue": "agent_on_other_vault", "message": "x"})
			},
			code: exitcode.CodeConflict, exit: exitcode.Conflict, action: "--replace"},
		{name: "answer with an unsafe credential", args: []string{testToken},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 201, map[string]any{"id": "agt_1", "name": "n", "vaultId": "v", "credential": "oc_agent_x';id;'",
					"gateway": map[string]any{"address": "gw:1", "scheme": "http"}})
			}},
		{name: "answer with an unsafe address", args: []string{testToken},
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 201, map[string]any{"id": "agt_1", "name": "n", "vaultId": "v", "credential": testCred,
					"gateway": map[string]any{"address": "evil.com/$(id)", "scheme": "http"}})
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := agentEnv(t)
			h := newHarness(t)
			if tc.handler != nil {
				h.api.on("POST /v2/agents", tc.handler)
			}
			args := append([]string{"connect"}, tc.args...)
			if tc.code == "" {
				if h.run(args...) == 0 {
					t.Fatal("connect succeeded")
				}
			} else {
				e := h.fails(tc.code, tc.exit, args...)
				if tc.action != "" && !strings.Contains(e.Action, tc.action) {
					t.Fatalf("action = %q, want it to name %q", e.Action, tc.action)
				}
				if strings.Contains(e.Error, "oc_connect_") || strings.Contains(e.Error, "oc_key_") {
					t.Fatalf("the error echoes the argument: %q", e.Error)
				}
			}
			if _, serr := os.Stat(filepath.Join(dir, agentenv.FileName)); !os.IsNotExist(serr) {
				t.Fatal("agent.env was written on a refusal")
			}
			if n := len(h.api.allCalls()); tc.noCall && n != 0 {
				t.Fatalf("%d calls made before validation", n)
			}
		})
	}
}

func TestConnectNoCertificateMakesNothing(t *testing.T) {
	_, dir := agentEnv(t)
	h := newHarness(t)
	h.api.on("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") })
	if h.run("connect", testToken) == 0 {
		t.Fatal("connect succeeded with no certificate")
	}
	if len(h.api.callsTo("POST /v2/agents")) != 0 {
		t.Fatal("the token was traded before the certificate was had")
	}
	if _, err := os.Stat(filepath.Join(dir, agentenv.FileName)); !os.IsNotExist(err) {
		t.Fatal("agent.env written")
	}
}

func TestConnectDryRunSendsNothing(t *testing.T) {
	_, dir := agentEnv(t)
	h := newHarness(t)
	h.ok("connect", testToken, "--dry-run")
	if res := h.object(); res["dry_run"] != true {
		t.Fatalf("result = %v", res)
	}
	if strings.Contains(h.stdout.String(), testToken) {
		t.Fatal("dry run prints the token")
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("dry run made %d calls", n)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("dry run made the folder")
	}
}

func TestConnectReadsTheTokenFromStdin(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.in = testToken + "\n"
	h.ok("connect", "-", "--no-profile")
	if calls := h.api.callsTo("POST /v2/agents"); len(calls) != 1 || calls[0].Auth != "Bearer "+testToken {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestConnectWithVaultUsesThePersonsKey(t *testing.T) {
	for ref, id := range map[string]string{"vlt_1": "vlt_1", "Production": "vlt_2", "production": "vlt_2"} {
		h := ownerHarness(t)
		h.ok("connect", "--vault", ref, "--provider", "anthropic", "--no-profile")
		calls := h.api.callsTo("POST /v2/agents")
		if len(calls) != 1 || calls[0].Auth != "Bearer "+testKey || calls[0].Body["vaultId"] != id || calls[0].Body["provider"] != "anthropic" {
			t.Fatalf("%s: calls = %+v", ref, calls)
		}
	}
	h := ownerHarness(t)
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "connect", "--vault", "Shared")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "connect", "--vault", "Nope")
	if len(h.api.callsTo("POST /v2/agents")) != 0 {
		t.Fatal("connected to a vault it could not name")
	}
	h.key = ""
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "connect", "--vault", "vlt_1")
	h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--vault", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--provider", "anthropic", "--timeout", "1m")
	h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--replace", "--timeout", "1m")
}

// ---- status, items, check ----

func TestStatus(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, dir string)
		code   string
		exit   int
		source string
	}{
		{name: "from agent.env", setup: func(t *testing.T, dir string) { writeEnvFile(t, dir) }, source: "file"},
		{name: "from the variable", setup: func(t *testing.T, _ string) { t.Setenv(agentenv.CredentialVar, testCred) }, source: "env"},
		{name: "not connected", setup: func(*testing.T, string) {}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
		{name: "credential stopped", setup: func(t *testing.T, _ string) { t.Setenv(agentenv.CredentialVar, "oc_agent_revoked") },
			code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := agentEnv(t)
			tc.setup(t, dir)
			h := newHarness(t)
			if tc.code != "" {
				e := h.fails(tc.code, tc.exit, "status")
				if !strings.Contains(e.Action, "onecli connect") {
					t.Fatalf("action = %q", e.Action)
				}
				return
			}
			h.ok("status")
			res := h.object()
			if res["vault_name"] != "Personal" || res["credential_source"] != tc.source || res["gateway"] != "http://gw.example.com:10255" {
				t.Fatalf("status = %v", res)
			}
			if strings.Contains(h.stdout.String(), testCred) {
				t.Fatal("status prints the credential")
			}
		})
	}
}

func TestStatusQuietAndFields(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.ok("status", "--quiet", "vault_id")
	if h.stdout.String() != "vlt_1\n" {
		t.Fatalf("quiet = %q", h.stdout)
	}
	h.ok("status", "--fields", "vault_id,name")
	if h.stdout.String() != `{"vault_id":"vlt_1","name":"linux-ab12"}`+"\n" {
		t.Fatalf("fields = %q", h.stdout)
	}
}

func TestItemsWalksEveryPage(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.ok("items", "--quiet", "id")
	if h.stdout.String() != "itm_1\nitm_2\n" {
		t.Fatalf("items = %q", h.stdout)
	}
	if n := len(h.api.callsTo("GET /v2/agents/me/items")); n != 2 {
		t.Fatalf("pages fetched = %d", n)
	}
	h.ok("items")
	if l := h.list(); len(l) != 2 || l[1]["needsApproval"] != true {
		t.Fatalf("items JSON = %v", l)
	}
}

// At a terminal the table shows each item's id, the one exec --item takes,
// next to its name.
func TestItemsTableShowsEachID(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t).terminal()
	h.ok("items")
	lines := strings.Split(strings.TrimSpace(h.stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("table %q", h.stdout)
	}
	if head := strings.Fields(lines[0]); len(head) < 2 || head[0] != "NAME" || head[1] != "ID" {
		t.Fatalf("header %q", lines[0])
	}
	for i, id := range []string{"itm_1", "itm_2"} {
		if row := strings.Fields(lines[i+1]); len(row) < 2 || row[1] != id {
			t.Fatalf("row %q, want the id %s second", lines[i+1], id)
		}
	}
}

func TestItemsStopsAnEndlessCursor(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.api.on("GET /v2/agents/me/items", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": "again"})
	})
	if h.run("items") == 0 {
		t.Fatal("an endless list did not stop")
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name, method, url string
		handler           http.HandlerFunc
		decision          string
		code              string
		refusal           string
		noCall            bool
	}{
		{name: "allowed", method: "get", url: "https://api.github.com/user", decision: "allowed"},
		{name: "refused by a usage limit keeps the code", method: "GET", url: "https://api.github.com/user",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "blocked", "reason": "The monthly limit is used up.", "code": "limit_used_up"})
			}, decision: "blocked", refusal: "limit_used_up"},
		{name: "bad method", method: "G E T", url: "https://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "long method", method: strings.Repeat("A", 17), url: "https://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "bad url", method: "GET", url: "ftp://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "unknown is never allowed", method: "GET", url: "https://x.com",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 503, map[string]any{"decision": "unknown", "reason": "The gateway did not answer."})
			}, decision: "unknown", code: exitcode.CodeUnavailable},
		{name: "throttled", method: "GET", url: "https://x.com",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "7")
				writeV2Error(w, 429, "rate_limited", "Too many checks.")
			}, code: exitcode.CodeRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agentEnv(t)
			t.Setenv(agentenv.CredentialVar, testCred)
			h := newHarness(t)
			if tc.handler != nil {
				h.api.on("POST /v2/agents/me/check", tc.handler)
			}
			if tc.code != "" {
				e := h.fails(tc.code, exitcode.Error, "check", tc.method, tc.url)
				if tc.code == exitcode.CodeRateLimited && !strings.Contains(e.Action, "7 seconds") {
					t.Fatalf("action = %q", e.Action)
				}
			} else {
				h.ok("check", tc.method, tc.url)
			}
			if tc.decision != "" {
				res := h.object()
				if res["decision"] != tc.decision {
					t.Fatalf("result = %v", res)
				}
				if got, _ := res["code"].(string); got != tc.refusal {
					t.Fatalf("code = %q, want %q", got, tc.refusal)
				}
			}
			calls := h.api.callsTo("POST /v2/agents/me/check")
			if tc.noCall {
				if len(calls) != 0 {
					t.Fatal("checked a call that failed validation")
				}
				return
			}
			if len(calls) != 1 || calls[0].Body["method"] != strings.ToUpper(tc.method) {
				t.Fatalf("calls = %+v", calls)
			}
		})
	}
}

// ---- signup ----

func signupStarted(expiresAt string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "sgn_1", "userCode": "KTRM-DQWX", "verificationUrl": "https://app.example.com/connect-agent",
			"pollToken": "poll_SECRET", "expiresAt": expiresAt, "interval": 5})
	}
}

func TestSignupPollsUntilApproved(t *testing.T) {
	for _, use := range [][]string{{"connect"}, {"signup"}} {
		t.Run(use[0], func(t *testing.T) {
			_, dir := agentEnv(t)
			t.Setenv("CLAUDECODE", "1")
			h := newHarness(t)
			h.api.on("POST /v2/agent-signups", signupStarted(time.Now().Add(15*time.Minute).UTC().Format(time.RFC3339)))
			polls := 0
			h.api.on("POST /v2/agent-signups/sgn_1/token", func(w http.ResponseWriter, _ *http.Request) {
				polls++
				switch polls {
				case 1:
					writeV2Error(w, 400, "authorization_pending", "Not yet.")
				case 2:
					writeV2Error(w, 400, "slow_down", "Too soon.")
				default:
					writeJSON(w, 200, map[string]any{"id": "agt_9", "name": "bot", "vaultId": "vlt_1", "runtime": "linux", "createdAt": "x",
						"expiresAt": nil, "credential": testCred, "gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"}})
				}
			})
			h.ok(append(use, "--name", "bot", "--timeout", "1h", "--no-profile")...)
			if res := h.object(); res["agent_id"] != "agt_9" {
				t.Fatalf("result = %v", res)
			}
			if got := h.api.callsTo("POST /v2/agent-signups")[0].Body["kind"]; got != "claude" {
				t.Fatalf("sign-up kind = %v, want claude", got)
			}
			// No terminal: one JSON line on stderr for the program to relay.
			var waiting signupWaiting
			if err := json.Unmarshal([]byte(strings.SplitN(h.stderr.String(), "\n", 2)[0]), &waiting); err != nil ||
				waiting.UserCode != "KTRM-DQWX" || !strings.Contains(waiting.VerificationURL, "connect-agent") {
				t.Fatalf("the person is not shown the link and code: %s", h.stderr)
			}
			for _, s := range []string{h.stdout.String(), h.stderr.String()} {
				if strings.Contains(s, "poll_SECRET") || strings.Contains(s, testCred) {
					t.Fatal("a secret was printed")
				}
			}
			want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}
			if len(h.slept) != 3 || h.slept[0] != want[0] || h.slept[2] != want[2] {
				t.Fatalf("sleeps = %v, want %v", h.slept, want)
			}
			for _, c := range h.api.callsTo("POST /v2/agent-signups/sgn_1/token") {
				if c.Body["pollToken"] != "poll_SECRET" {
					t.Fatalf("poll body = %v", c.Body)
				}
			}
			data, _ := os.ReadFile(filepath.Join(dir, agentenv.FileName))
			if strings.Contains(string(data), "poll_SECRET") || !strings.Contains(string(data), testCred) {
				t.Fatalf("agent.env = %s", data)
			}
		})
	}
}

func TestSignupShowsAPersonPlainWords(t *testing.T) {
	agentEnv(t)
	h := newHarness(t).terminal()
	h.api.on("POST /v2/agent-signups", signupStarted(""))
	h.api.on("POST /v2/agent-signups/sgn_1/token", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 400, "access_denied", "No.")
	})
	h.run("connect", "--timeout", "1m")
	if !strings.Contains(h.stderr.String(), "type the code KTRM-DQWX") || strings.Contains(h.stderr.String(), `"user_code"`) {
		t.Fatalf("stderr = %q", h.stderr)
	}
	if !strings.Contains(h.stderr.String(), "✗ your person did not approve the sign-up") {
		t.Fatalf("the error is not for a person: %q", h.stderr)
	}
}

func TestSignupEnds(t *testing.T) {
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
			_, dir := agentEnv(t)
			h := newHarness(t)
			h.api.on("POST /v2/agent-signups", func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 201, map[string]any{"id": "sgn_1", "userCode": "A", "verificationUrl": "u", "pollToken": "p", "expiresAt": "", "interval": 5})
			})
			h.api.on("POST /v2/agent-signups/sgn_1/token", func(w http.ResponseWriter, _ *http.Request) { tc.answer(w) })
			h.fails(tc.code, tc.exit, "signup", "--timeout", "1m")
			if _, serr := os.Stat(filepath.Join(dir, agentenv.FileName)); !os.IsNotExist(serr) {
				t.Fatal("agent.env written")
			}
		})
	}
}

func TestSignupRefusesWhenConnected(t *testing.T) {
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "signup", "--timeout", "1m")
	if len(h.api.callsTo("POST /v2/agent-signups")) != 0 {
		t.Fatal("started a sign-up while connected")
	}
}

func TestSignupRefusesAnUnsafeID(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.api.on("POST /v2/agent-signups", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "../agents", "userCode": "A", "verificationUrl": "u", "pollToken": "p", "expiresAt": "", "interval": 5})
	})
	if h.run("signup", "--timeout", "1m") == 0 {
		t.Fatal("polled an unsafe id")
	}
	for _, c := range h.api.allCalls() {
		if strings.Contains(c.Path, "/token") {
			t.Fatalf("polled with an unsafe id: %s", c.Path)
		}
	}
}

func TestSignupRefusesAKindThatIsNotALabel(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "signup", "--kind", "Claude Code!", "--timeout", "1m")
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls made before validation", n)
	}
}

// ---- request ----

func TestRequest(t *testing.T) {
	cases := []struct {
		service, want string
		ok            bool
	}{
		{"github", "https://app.example.com/w/vlt_1/connections?agent_id=agt_1&agent_name=linux-ab12&connect=github&source=agent", true},
		{"GitHub", "https://app.example.com/w/vlt_1/connections?agent_id=agt_1&agent_name=linux-ab12&connect=github&source=agent", true},
		{"google-calendar", "https://app.example.com/w/vlt_1/connections?agent_id=agt_1&agent_name=linux-ab12&connect=google-calendar&source=agent", true},
		{"api.example.com", "https://app.example.com/w/vlt_1", true},
		{"../x", "", false},
		{"a b", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.service, func(t *testing.T) {
			agentEnv(t)
			t.Setenv(agentenv.CredentialVar, testCred)
			h := newHarness(t)
			if !tc.ok {
				h.fails(exitcode.CodeValidation, exitcode.Error, "request", tc.service)
				return
			}
			h.ok("request", tc.service)
			res := h.object()
			msg := res["message"].(string)
			if res["url"] != tc.want || res["vault_id"] != "vlt_1" || !strings.Contains(msg, strings.ToLower(tc.service)) || !strings.Contains(msg, "browser") {
				t.Fatalf("request = %v, want url %s", res, tc.want)
			}
			// The url holds &: unquoted, a shell cuts it there.
			if !strings.Contains(msg, `open "<url>"`) {
				t.Fatalf("the message must quote the url: %s", msg)
			}
		})
	}
}

func TestRequestRefusesAnOddOrigin(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.api.on("GET /v1/instance", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"origins": map[string]any{"external": "javascript:alert(1)"}})
	})
	h.ok("request", "github")
	res := h.object()
	if _, has := res["url"]; has || !strings.HasPrefix(res["path"].(string), "/w/vlt_1/connections?") || res["note"] == nil {
		t.Fatalf("an odd origin must give the path alone: %v", res)
	}
}

// ---- disconnect ----

func TestDisconnect(t *testing.T) {
	cases := []struct {
		name       string
		key        string
		localOnly  bool
		del        http.HandlerFunc
		removed    bool
		keepsEnv   bool
		wantDelete bool
		wantAuth   string
		code       string
	}{
		{name: "with a key", key: testKey, removed: true, wantDelete: true},
		{name: "gone already", key: testKey, removed: true, wantDelete: true,
			del: func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 404, "not_found", "No such agent.") }},
		{name: "no key agent credential refused", key: "", removed: false, wantDelete: true, wantAuth: "Bearer " + testCred,
			del: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			}},
		{name: "no key agent credential accepted", key: "", removed: true, wantDelete: true, wantAuth: "Bearer " + testCred},
		{name: "local only", key: testKey, localOnly: true, removed: false},
		{name: "refused keeps agent.env", key: testKey, wantDelete: true, keepsEnv: true, code: exitcode.CodeForbidden,
			del: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 403, "forbidden", "You cannot use this agent's vault.")
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := agentEnv(t)
			writeEnvFile(t, dir)
			envPath := filepath.Join(dir, agentenv.FileName)
			if _, err := agentenv.EnsureProfileLine(filepath.Join(home, ".profile"), envPath); err != nil {
				t.Fatal(err)
			}
			h := newHarness(t)
			h.key = tc.key
			h.api.on("DELETE /v2/agents/agt_1", func(w http.ResponseWriter, r *http.Request) {
				if tc.del != nil {
					tc.del(w, r)
					return
				}
				w.WriteHeader(204)
			})
			args := []string{"disconnect"}
			if tc.localOnly {
				args = append(args, "--local-only")
			}
			code := h.run(args...)
			dels := h.api.callsTo("DELETE /v2/agents/agt_1")
			if tc.wantDelete != (len(dels) == 1) {
				t.Fatalf("delete calls = %+v", dels)
			}
			wantAuth := tc.wantAuth
			if wantAuth == "" {
				wantAuth = "Bearer " + tc.key
			}
			if len(dels) == 1 && dels[0].Auth != wantAuth {
				t.Fatalf("delete sent %q, want the person's key", dels[0].Auth)
			}
			_, statErr := os.Stat(envPath)
			if tc.keepsEnv {
				if code != exitcode.Forbidden || !strings.Contains(h.stderr.String(), tc.code) {
					t.Fatalf("exit %d, stderr %s", code, h.stderr)
				}
				if statErr != nil {
					t.Fatal("agent.env deleted though the agent still exists")
				}
				return
			}
			if code != 0 {
				t.Fatalf("exit %d: %s", code, h.stderr)
			}
			if !os.IsNotExist(statErr) {
				t.Fatal("agent.env still there")
			}
			res := h.object()
			if res["remote_removed"] != tc.removed || res["agent_env_deleted"] != true || res["profile_updated"] != true {
				t.Fatalf("result = %v", res)
			}
		})
	}
}

func TestDisconnectNothing(t *testing.T) {
	agentEnv(t)
	newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "disconnect")
}

func TestDisconnectDryRunKeepsEverything(t *testing.T) {
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.key = testKey
	h.ok("disconnect", "--dry-run")
	if h.object()["dry_run"] != true {
		t.Fatal("no dry run answer")
	}
	if len(h.api.callsTo("DELETE /v2/agents/agt_1")) != 0 {
		t.Fatal("dry run deleted")
	}
	if _, err := os.Stat(filepath.Join(dir, agentenv.FileName)); err != nil {
		t.Fatal("dry run removed agent.env")
	}
}

// ---- attach ----

func TestAttachClaudeAndDisconnectUndoesIt(t *testing.T) {
	home, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"model":"x","env":{"MINE":"1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("attach", "claude")
	if res := h.object(); len(res["attached"].([]any)) != 1 {
		t.Fatalf("result = %v", res)
	}
	skill, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(skill), "---\nname: onecli\n") || !strings.Contains(string(skill), "# OneCLI for agents") {
		t.Fatalf("skill = %q %v", skill, err)
	}
	var s map[string]any
	data, _ := os.ReadFile(settings)
	_ = json.Unmarshal(data, &s)
	env := s["env"].(map[string]any)
	if s["model"] != "x" || env["MINE"] != "1" || env["HTTPS_PROXY"] != "http://x:"+testCred+"@gw.example.com:10255" {
		t.Fatalf("settings = %v", s)
	}

	// The person changes one value attach wrote: disconnect must keep it.
	env["NO_PROXY"] = "localhost,mine.internal"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(settings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("disconnect", "--local-only")
	data, _ = os.ReadFile(settings)
	if strings.Contains(string(data), testCred) {
		t.Fatalf("the credential stays in settings.json after disconnect: %s", data)
	}
	s = nil
	_ = json.Unmarshal(data, &s)
	if s["model"] != "x" || s["env"].(map[string]any)["MINE"] != "1" || s["env"].(map[string]any)["NO_PROXY"] != "localhost,mine.internal" {
		t.Fatalf("disconnect removed what attach did not write: %v", s)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("skill still there")
	}
}

func TestAttachRefusals(t *testing.T) {
	t.Run("unknown agent", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		newHarness(t).fails(exitcode.CodeValidation, exitcode.Error, "attach", "vim")
	})
	t.Run("none found", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		newHarness(t).fails(exitcode.CodeNotFound, exitcode.NotFound, "attach")
	})
	t.Run("settings not plain JSON is left alone", func(t *testing.T) {
		home, _ := agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		settings := filepath.Join(home, ".claude", "settings.json")
		_ = os.MkdirAll(filepath.Dir(settings), 0o700)
		_ = os.WriteFile(settings, []byte("{ // comment\n}"), 0o600)
		if h.run("attach", "claude") == 0 {
			t.Fatal("attach wrote into a file it cannot read")
		}
		data, _ := os.ReadFile(settings)
		if string(data) != "{ // comment\n}" {
			t.Fatal("the file was changed")
		}
	})
	t.Run("not connected", func(t *testing.T) {
		agentEnv(t)
		newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "attach", "claude")
	})
}

func TestAttachDryRunWritesNothing(t *testing.T) {
	home, _ := agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.ok("attach", "codex", "--dry-run")
	if h.object()["dry_run"] != true {
		t.Fatal("no dry run answer")
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote")
	}
}

// ---- exec ----

func TestExecSetsTheProxyForTheCommandOnly(t *testing.T) {
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	if err := os.WriteFile(filepath.Join(dir, agentenv.CAFileName), []byte(testPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	t.Setenv("HTTPS_PROXY", "http://corp-proxy:3128")
	h.ok("exec", "--", "env")
	env := h.stdout.String()
	for _, want := range []string{
		"HTTPS_PROXY=http://x:" + testCred + "@gw.example.com:10255",
		"SSL_CERT_FILE=", "NODE_EXTRA_CA_CERTS=", "ONECLI_AGENT_CREDENTIAL=" + testCred,
	} {
		if !strings.Contains(env, want) {
			t.Errorf("child env lacks %q", want)
		}
	}
	if strings.Contains(env, "corp-proxy") {
		t.Error("the inherited proxy shadows the gateway")
	}
	if os.Getenv("HTTPS_PROXY") != "http://corp-proxy:3128" {
		t.Error("exec changed its own environment")
	}
}

// Flags after the command belong to the command.
func TestExecPassesFlagsAndTheExitCode(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	if code := h.run("exec", "--no-ca", "sh", "-c", "echo $0 $1; exit 7", "--json", "x"); code != 7 {
		t.Fatalf("exit %d, want the command's 7: %s", code, h.stderr)
	}
	if h.stdout.String() != "--json x\n" {
		t.Fatalf("the command's flags were taken by onecli: %q", h.stdout)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("onecli wrote over the command's exit: %q", h.stderr)
	}
}

func TestExecRefusals(t *testing.T) {
	t.Run("no command", func(t *testing.T) {
		agentEnv(t)
		newHarness(t).fails(exitcode.CodeValidation, exitcode.Error, "exec", "--")
	})
	t.Run("unknown command", func(t *testing.T) {
		agentEnv(t)
		newHarness(t).fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "no-such-binary-onecli")
	})
	t.Run("not connected", func(t *testing.T) {
		agentEnv(t)
		newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "exec", "true")
	})
	t.Run("dry run runs nothing and prints no secret", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		marker := filepath.Join(t.TempDir(), "ran")
		h.ok("exec", "--dry-run", "touch", marker)
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("dry run ran the command")
		}
		if strings.Contains(h.stdout.String(), testCred) {
			t.Fatal("dry run printed the credential")
		}
	})
}

// ---- exec --item ----

// The proxy variables of a command run with --item: every one carries the
// item's proxy user name, so every call the command makes names the item.
func TestExecItemNamesTheItemForEveryCall(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	h.ok("exec", "--no-ca", "--item", "itm_2", "--", "env")
	env := strings.Split(h.stdout.String(), "\n")
	for _, k := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		want := k + "=http://connection-itm_2:" + testCred + "@gw.example.com:10255"
		if !slices.Contains(env, want) {
			t.Errorf("child env lacks %q", want)
		}
	}
	if len(h.api.callsTo("GET /v2/agents/me/items")) == 0 {
		t.Fatal("the item was not looked for among the agent's items")
	}
}

func TestExecItemRefusals(t *testing.T) {
	t.Run("an id the gateway could not read is never sent", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		for _, id := range []string{"itm.1", "../itm_1", "itm 1", strings.Repeat("a", 129)} {
			h := newHarness(t)
			h.fails(exitcode.CodeValidation, exitcode.Error, "exec", "--item", id, "--", "true")
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Fatalf("%q: calls were made: %v", id, calls)
			}
			if strings.Contains(h.stderr.String(), id) {
				t.Fatalf("%q: the error repeats what was typed", id)
			}
		}
	})
	t.Run("an item that is not yours runs nothing", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		marker := filepath.Join(t.TempDir(), "ran")
		res := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--no-ca", "--item", "itm_9", "--", "touch", marker)
		if !strings.Contains(res.Action, "onecli items") {
			t.Fatalf("action %q does not point at the list", res.Action)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("the command ran")
		}
	})
	t.Run("a dry run names the item and looks for nothing", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.ok("exec", "--dry-run", "--item", "itm_9", "--", "true")
		payload, _ := h.object()["payload"].(map[string]any)
		if payload["item"] != "itm_9" {
			t.Fatalf("payload %v", payload)
		}
		if n := len(h.api.callsTo("GET /v2/agents/me/items")); n != 0 {
			t.Fatalf("a dry run listed the items %d times", n)
		}
		if strings.Contains(h.stdout.String(), testCred) {
			t.Fatal("dry run printed the credential")
		}
	})
	t.Run("without --item a dry run is as before", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.ok("exec", "--dry-run", "--", "true")
		payload, _ := h.object()["payload"].(map[string]any)
		if _, ok := payload["item"]; ok {
			t.Fatalf("payload %v has an item", payload)
		}
	})
}

// ---- the gateway certificate's folder ----

func TestConnectRefusesASharedDirBeforeWritingTheCertificate(t *testing.T) {
	_, dir := agentEnv(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	if h.run("connect", testToken, "--no-profile") == 0 || !strings.Contains(h.stderr.String(), "writable by group or others") {
		t.Fatalf("stderr = %s, want a refusal of the shared dir", h.stderr)
	}
	if _, err := os.Lstat(filepath.Join(dir, agentenv.CAFileName)); !os.IsNotExist(err) {
		t.Fatal("the gateway certificate was written into a shared dir")
	}
	if n := len(h.api.callsTo("POST /v2/agents")); n != 0 {
		t.Fatalf("the connect token was traded %d times", n)
	}
}

func TestGatewayPEMIgnoresACertificateInASharedDir(t *testing.T) {
	_, dir := agentEnv(t)
	h := newHarness(t)
	f := h.factory()
	client := f.AgentAPI()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	planted := "-----BEGIN CERTIFICATE-----\nplanted\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(filepath.Join(dir, agentenv.CAFileName), []byte(planted), 0o644); err != nil {
		t.Fatal(err)
	}
	// Private dir: the file next to agent.env is used.
	got, err := f.gatewayPEM(context.Background(), client, dir)
	if err != nil || string(got) != planted {
		t.Fatalf("private dir: got %q, %v; want the local file", got, err)
	}
	// Shared dir: the file may be planted, so the server's is fetched.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	got, err = f.gatewayPEM(context.Background(), client, dir)
	if err != nil || string(got) != testPEM {
		t.Fatalf("shared dir: got %q, %v; want the server's certificate", got, err)
	}
}

// ---- the certificate bundle ----

func TestConnectWritesTheBundleAndPointsAgentEnvAtIt(t *testing.T) {
	_, dir := agentEnv(t)
	newHarness(t).ok("connect", testToken, "--no-profile")
	bundle := filepath.Join(dir, agentenv.CABundleFileName)
	data, err := os.ReadFile(bundle)
	if err != nil || string(data) != testRootPEM+testPEM {
		t.Fatalf("bundle = %q, %v; want roots then the gateway certificate", data, err)
	}
	vals, _ := agentenv.Read(filepath.Join(dir, agentenv.FileName))
	if vals["SSL_CERT_FILE"] != bundle || vals["REQUESTS_CA_BUNDLE"] != bundle || vals["GIT_SSL_CAINFO"] != bundle || vals["CURL_CA_BUNDLE"] != bundle {
		t.Fatalf("agent.env does not point the replacing clients at the bundle: %v", vals)
	}
	if vals["NODE_EXTRA_CA_CERTS"] != filepath.Join(dir, agentenv.CAFileName) {
		t.Fatalf("NODE_EXTRA_CA_CERTS = %q", vals["NODE_EXTRA_CA_CERTS"])
	}
}

func TestConnectWithNoSystemRootsFailsBeforeTheTrade(t *testing.T) {
	_, dir := agentEnv(t)
	agentenv.SystemCAPaths = []string{"/no/such/file"}
	h := newHarness(t)
	if h.run("connect", testToken, "--no-profile") == 0 || !strings.Contains(h.stderr.String(), agentenv.ErrNoSystemRoots.Error()) {
		t.Fatalf("stderr = %s, want ErrNoSystemRoots", h.stderr)
	}
	if n := len(h.api.callsTo("POST /v2/agents")); n != 0 {
		t.Fatalf("the connect token was traded %d times", n)
	}
	for _, name := range []string{agentenv.FileName, agentenv.CABundleFileName} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was written", name)
		}
	}
}

// ---- the credential's input ----

func credentialWritten(t *testing.T, dir string) {
	t.Helper()
	vals, _ := agentenv.Read(filepath.Join(dir, agentenv.FileName))
	if vals[agentenv.CredentialVar] != testCred {
		t.Fatalf("agent.env = %v", vals)
	}
}

func TestConnectCredentialInputs(t *testing.T) {
	t.Run("stdin", func(t *testing.T) {
		_, dir := agentEnv(t)
		h := newHarness(t)
		h.in = testCred + "\n"
		h.ok("connect", "--credential", "-", "--no-profile")
		credentialWritten(t, dir)
		if strings.Contains(h.stderr.String(), "warning") {
			t.Fatal("stdin input got the deprecation note")
		}
	})
	t.Run("from_env", func(t *testing.T) {
		_, dir := agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.ok("connect", "--from-env", "--no-profile")
		credentialWritten(t, dir)
		if strings.Contains(h.stderr.String(), "warning") {
			t.Fatal("env input got the deprecation note")
		}
	})
	// Control: the old form keeps working, with the note, and the note never
	// holds the credential.
	t.Run("argv_still_works_with_a_note", func(t *testing.T) {
		_, dir := agentEnv(t)
		h := newHarness(t)
		h.ok("connect", "--credential", testCred, "--no-profile")
		credentialWritten(t, dir)
		if !strings.Contains(h.stderr.String(), "--credential -") {
			t.Fatalf("no deprecation note: %q", h.stderr.String())
		}
		if strings.Contains(h.stderr.String(), testCred) {
			t.Fatal("the note printed the credential")
		}
	})
	t.Run("refusals", func(t *testing.T) {
		agentEnv(t)
		h := newHarness(t)
		h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--from-env")
		h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--from-env", "--credential", "-")
		h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "-", "--credential", "-")
		h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--credential", "")
		t.Setenv(agentenv.CredentialVar, testCred)
		h.fails(exitcode.CodeValidation, exitcode.Error, "connect", testToken, "--from-env")
	})
}

func TestFetchCAWarnsOnPlainHTTPOnly(t *testing.T) {
	h := newHarness(t)
	f := h.factory()
	if _, err := f.fetchCA(context.Background(), agentapi.New(h.api.srv.URL)); err != nil {
		t.Fatal(err)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("loopback warned: %s", h.stderr)
	}
	// A plain http host that is not loopback warns once, before any call.
	// The fetch itself fails (the host does not exist); only the warning counts.
	_, _ = f.fetchCA(context.Background(), agentapi.New("http://onecli.invalid"))
	if strings.Count(h.stderr.String(), "plain http") != 1 {
		t.Fatalf("warned = %q", h.stderr)
	}
}

// An agent's calls go to the api that minted its credential, even from a
// shell that never read agent.env: its credential is read from the file,
// so its api is too.
func TestAgentAPIHostPrefersTheEnvThenAgentEnv(t *testing.T) {
	_, dir := agentEnv(t)
	if got := agentAPIHost(); got != "https://api.onecli.sh" {
		t.Fatalf("no agent.env: %q, want the default", got)
	}

	_, err := agentenv.Write(dir, agentenv.Settings{
		AgentID: "agt_1", VaultID: "vlt_1", Credential: testCred, APIHost: "http://10.0.0.5:10254",
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, agentenv.CAFileName),
		BundleFile: filepath.Join(dir, agentenv.CABundleFileName),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := agentAPIHost(); got != "http://10.0.0.5:10254" {
		t.Fatalf("agent.env names its api: got %q", got)
	}

	t.Setenv("ONECLI_API_HOST", "http://override.example:1")
	if got := agentAPIHost(); got != "http://override.example:1" {
		t.Fatalf("ONECLI_API_HOST wins: got %q", got)
	}

	// A planted value that is not a plain URL is ignored.
	t.Setenv("ONECLI_API_HOST", "")
	envPath := filepath.Join(dir, agentenv.FileName)
	data, _ := os.ReadFile(envPath)
	bad := strings.Replace(string(data), "http://10.0.0.5:10254", "http://evil.example/$(id)", 1)
	if err := os.WriteFile(envPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := agentAPIHost(); got != "https://api.onecli.sh" {
		t.Fatalf("an unsafe agent.env host must be ignored: got %q", got)
	}
}
