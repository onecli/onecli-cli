package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"
	"github.com/onecli/onecli-cli/pkg/exitcode"
)

func runOnboarding(t *testing.T, args ...string) (*CLI, *bytes.Buffer, *bytes.Buffer, error) {
	t.Helper()
	cli := &CLI{}
	out, stdout, stderr := newOut()
	k, err := kong.New(cli, kong.Bind(out))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := k.Parse(args)
	if err != nil {
		return cli, stdout, stderr, err
	}
	return cli, stdout, stderr, ctx.Run(out)
}

func TestOnboardingParsingAndHiddenAlias(t *testing.T) {
	agentEnv(t)
	for _, args := range [][]string{{"login", "--dry-run"}, {"connect", "--dry-run"}, {"signup", "--dry-run"}} {
		cli, stdout, _, err := runOnboarding(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if decodeOut(t, stdout)["dry_run"] != true {
			t.Fatal("not a preview")
		}
		if cli.Login.Timeout != 5*time.Minute || cli.Connect.Timeout != 15*time.Minute {
			t.Fatal("wrong defaults")
		}
	}
	entries := kongLeafEntries(t)
	if _, ok := entries["signup"]; ok {
		t.Fatal("signup must be hidden")
	}
	if _, ok := helpListEntries(t)["signup"]; ok {
		t.Fatal("signup in top-level help")
	}
}

func TestConnectExplicitEmptyFailsBeforeRequests(t *testing.T) {
	agentEnv(t)
	f := newFakeAPI(t)
	orig := stdin
	t.Cleanup(func() { stdin = orig })
	for _, args := range [][]string{{"connect", ""}, {"connect", "-"}, {"connect", "--vault", ""}, {"connect", "--name", ""}, {"connect", "--provider", ""}, {"connect", "--credential", ""}, {"connect", "--credential", "-"}} {
		stdin = strings.NewReader("\n")
		_, _, _, err := runOnboarding(t, args...)
		wantAgentErr(t, err, exitcode.CodeValidation, exitcode.Error)
	}
	if len(f.calls) != 0 {
		t.Fatal("empty input made requests")
	}
}

func TestConnectVaultAndProvider(t *testing.T) {
	_, dir := agentEnv(t)
	f := newFakeAPI(t)
	t.Setenv("ONECLI_API_HOST", f.srv.URL)
	orig := loadPersonKey
	loadPersonKey = func() string { return "oc_manager" }
	t.Cleanup(func() { loadPersonKey = orig })
	f.on("POST /v2/agents", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oc_manager" {
			t.Error("not a manager bearer")
		}
		writeAgentJSON(w, 201, map[string]any{"id": "agt_2", "name": "helper", "vaultId": "vlt_1", "credential": testCred, "gateway": map[string]string{"scheme": "http", "address": "gw.example.com:10255"}})
	})
	_, stdout, _, err := runOnboarding(t, "connect", "--vault", "vlt_1", "--name", "helper", "--provider", "boat", "--no-profile")
	if err != nil {
		t.Fatal(err)
	}
	if decodeOut(t, stdout)["agent_id"] != "agt_2" {
		t.Fatal(stdout)
	}
	credentialWritten(t, dir)
	calls := f.callsTo("POST /v2/agents")
	if len(calls) != 1 || calls[0].Body["vaultId"] != "vlt_1" || calls[0].Body["provider"] != "boat" {
		t.Fatalf("calls: %+v", calls)
	}
}

func TestConnectApprovalUsesSignup(t *testing.T) {
	_, dir := agentEnv(t)
	f := newFakeAPI(t)
	orig := sleep
	sleep = func(time.Duration) {}
	t.Cleanup(func() { sleep = orig })
	f.on("POST /v2/agent-signups", func(w http.ResponseWriter, r *http.Request) {
		writeAgentJSON(w, 201, map[string]any{"id": "sgn_2", "userCode": "ABCD-EFGH", "verificationUrl": "https://app.example.com/approve", "pollToken": "poll_private", "interval": 1})
	})
	out, stdout, stderr := newOut()
	f.on("POST /v2/agent-signups/sgn_2/token", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(stderr.String(), "ABCD-EFGH") || stdout.Len() != 0 {
			t.Error("approval notice must be visible before polling")
		}
		writeAgentJSON(w, 200, map[string]any{"id": "agt_2", "name": "helper", "vaultId": "vlt_1", "credential": testCred, "gateway": map[string]string{"scheme": "http", "address": "gw.example.com:10255"}})
	})
	if err := (&ConnectCmd{Name: "helper", Timeout: time.Minute, NoProfile: true}).Run(out); err != nil {
		t.Fatal(err)
	}
	credentialWritten(t, dir)
	if strings.Contains(stdout.String()+stderr.String(), "poll_private") {
		t.Fatal("poll token leaked")
	}
	if len(f.callsTo("POST /v2/agents")) != 0 {
		t.Fatal("approval traded a token")
	}
}

func TestConnectRefusesUnusedApprovalFlags(t *testing.T) {
	agentEnv(t)
	f := newFakeAPI(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"connect", "--provider", "boat"}, "--provider needs a connect token or --vault"},
		{[]string{"connect", "--replace"}, "--replace needs a connect token or --vault"},
		{[]string{"connect", "--credential", testCred, "--provider", "boat"}, "--provider needs a connect token or --vault"},
	} {
		_, _, _, err := runOnboarding(t, tc.args...)
		ae := wantAgentErr(t, err, exitcode.CodeValidation, exitcode.Error)
		if ae.msg != tc.want {
			t.Fatalf("message=%q want=%q", ae.msg, tc.want)
		}
	}
	if len(f.calls) != 0 {
		t.Fatal("unused flags made requests")
	}
	if err := checkAgentName("   "); err == nil || !strings.Contains(err.Error(), "only whitespace") {
		t.Fatalf("name error: %v", err)
	}
}

func TestConnectTokenProvider(t *testing.T) {
	agentEnv(t)
	f := newFakeAPI(t)
	_, _, _, err := runOnboarding(t, "connect", testToken, "--provider", "boat", "--no-profile")
	if err != nil {
		t.Fatal(err)
	}
	if f.callsTo("POST /v2/agents")[0].Body["provider"] != "boat" {
		t.Fatal("missing provider")
	}
}

func TestLoginStoresKeyWithoutEcho(t *testing.T) {
	for _, mode := range []string{"browser", "key", "stdin"} {
		t.Run(mode, func(t *testing.T) {
			home, _ := agentEnv(t)
			t.Setenv("ONECLI_ENV", "")
			t.Setenv("ONECLI_API_KEY", "")
			key := "oc_login_private"
			expiry := "2027-02-28T11:00:00Z"
			opened := 0
			orig := openBrowser
			openBrowser = func(string) error { opened++; return nil }
			t.Cleanup(func() { openBrowser = orig })
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/health":
					writeAgentJSON(w, 200, map[string]any{})
				case "/v1/auth/cli/session":
					writeAgentJSON(w, 200, map[string]string{"code": "12345678abcd", "auth_url": "https://app.example.com/approve"})
				case "/v1/auth/cli/poll":
					writeAgentJSON(w, 200, map[string]string{"status": "ok", "api_key": key, "expires_at": expiry})
				case "/v1/user":
					if r.Header.Get("Authorization") != "Bearer "+key {
						t.Error("wrong key")
					}
					writeAgentJSON(w, 200, map[string]string{"email": "person@example.com", "name": "Person"})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			t.Setenv("ONECLI_API_HOST", srv.URL)
			args := []string{"login", "--no-open"}
			if mode == "key" {
				args = []string{"login", "--api-key", key}
			}
			if mode == "stdin" {
				args = []string{"login", "--api-key", "-"}
				orig := stdin
				stdin = strings.NewReader(key + "\n")
				t.Cleanup(func() { stdin = orig })
			}
			_, stdout, stderr, err := runOnboarding(t, args...)
			if err != nil {
				t.Fatal(err)
			}
			res := decodeOut(t, stdout)
			if res["status"] != "ok" {
				t.Fatal(res)
			}
			if mode == "browser" && res["expires_at"] != expiry {
				t.Fatal("missing expiry")
			}
			if mode == "browser" {
				keys := []string{`"status"`, `"email"`, `"name"`, `"expires_at"`}
				for i := 1; i < len(keys); i++ {
					if strings.Index(stdout.String(), keys[i-1]) >= strings.Index(stdout.String(), keys[i]) {
						t.Fatalf("wrong login output order: %s", stdout)
					}
				}
			}
			if opened != 0 || strings.Contains(stdout.String()+stderr.String(), key) {
				t.Fatal("opened browser or echoed key")
			}
			data, err := os.ReadFile(filepath.Join(home, ".onecli", "credentials", "api-key"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(data)) != key {
				t.Fatal("key not stored")
			}
		})
	}
}

func TestLoginDryRunAndInvalidInput(t *testing.T) {
	agentEnv(t)
	for _, args := range [][]string{{"login", "--timeout", "0"}, {"login", "--api-key", ""}, {"login", "--api-key", "invalid"}, {"login", "--api-key", "oc_x", "--no-open"}} {
		_, _, _, err := runOnboarding(t, args...)
		wantAgentErr(t, err, exitcode.CodeValidation, exitcode.Error)
	}
	_, stdout, _, err := runOnboarding(t, "login", "--api-key", "oc_private", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(stdout.Bytes()) || strings.Contains(stdout.String(), "oc_private") {
		t.Fatal("bad dry-run")
	}
}
