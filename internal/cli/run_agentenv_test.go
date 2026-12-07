package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/api"
)

// oldContainerConfig answers GET /v1/container-config the way an older
// setup does, with a credential in the proxy address.
func oldContainerConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, api.ContainerConfig{
		Env: map[string]string{
			"HTTPS_PROXY": "http://x:aoc_old_SECRET@gw.example.com:10255",
			"HTTP_PROXY":  "http://x:aoc_old_SECRET@gw.example.com:10255",
		},
		CACertificate: testPEM,
	})
}

// runDryRun runs `onecli run --dry-run` with args and returns its payload.
func runDryRun(t *testing.T, h *harness, args ...string) map[string]any {
	t.Helper()
	h.ok(append([]string{"run", "--dry-run"}, args...)...)
	for _, secret := range []string{testCred, "aoc_old_SECRET", testPEM} {
		if strings.Contains(h.stdout.String(), secret) || strings.Contains(h.stderr.String(), secret) {
			t.Fatalf("the dry run printed a secret: %s%s", h.stdout, h.stderr)
		}
	}
	payload, _ := h.object()["payload"].(map[string]any)
	return payload
}

func TestRunPicksItsConfig(t *testing.T) {
	cases := []struct {
		name       string
		setup      func(t *testing.T, dir string)
		agentFlag  string
		wantSource string
		wantOld    int
	}{
		{name: "agent.env", setup: func(t *testing.T, dir string) { writeEnvFile(t, dir) }, wantSource: "agent-credential"},
		{name: "credential variable", setup: func(t *testing.T, _ string) { t.Setenv(agentenv.CredentialVar, testCred) }, wantSource: "agent-credential"},
		{name: "old setup", setup: func(*testing.T, string) {}, wantSource: "container-config", wantOld: 1},
		{name: "agent flag keeps the old call", setup: func(t *testing.T, dir string) { writeEnvFile(t, dir) },
			agentFlag: "old-agent", wantSource: "container-config", wantOld: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := agentEnv(t)
			tc.setup(t, dir)
			h := newHarness(t)
			h.api.on("GET /v1/container-config", oldContainerConfig)
			args := []string{}
			if tc.agentFlag != "" {
				args = append(args, "--agent", tc.agentFlag)
			}
			payload := runDryRun(t, h, append(args, "sh")...)
			if payload["config"] != tc.wantSource {
				t.Fatalf("config = %v, want %s", payload["config"], tc.wantSource)
			}
			if n := len(h.api.callsTo("GET /v1/container-config")); n != tc.wantOld {
				t.Fatalf("container-config calls = %d, want %d", n, tc.wantOld)
			}
			names := []string{}
			for _, n := range payload["env_injected"].([]any) {
				names = append(names, n.(string))
			}
			for _, want := range []string{"HTTPS_PROXY", "SSL_CERT_FILE"} {
				if !slices.Contains(names, want) {
					t.Fatalf("env_injected = %v lacks %s", names, want)
				}
			}
		})
	}
}

// Flags after the command belong to the command, as for exec.
func TestRunLeavesTheCommandsFlags(t *testing.T) {
	agentEnv(t)
	t.Setenv(agentenv.CredentialVar, testCred)
	h := newHarness(t)
	payload := runDryRun(t, h, "sh", "-c", "x", "--json", "--dry-run")
	args, _ := json.Marshal(payload["args"])
	if string(args) != `["sh","-c","x","--json","--dry-run"]` {
		t.Fatalf("args = %s", args)
	}
}

func TestAgentRunConfigMatchesAgentEnv(t *testing.T) {
	_, dir := agentEnv(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	f := h.factory()
	cfg, err := f.agentRunConfig(t.Context(), f.AgentAPI(), true, agentenv.ProxyUser)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Env["HTTPS_PROXY"] != "http://x:"+testCred+"@gw.example.com:10255" || cfg.CACertificate != testPEM {
		t.Fatalf("cfg = %+v", cfg)
	}
	for _, k := range caTrustKeys {
		if _, ok := cfg.Env[k]; ok {
			t.Fatalf("%s must be set from the combined bundle, not agent.env", k)
		}
	}
	env := childEnv(cfg, "/tmp/bundle.pem", true)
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
	if _, err := os.Stat(filepath.Join(dir, agentenv.CAFileName)); err != nil && len(h.api.callsTo("GET /v1/gateway/ca")) == 0 {
		t.Fatal("the certificate came from nowhere")
	}
}

func TestChildEnvOldPathUnchanged(t *testing.T) {
	t.Setenv("PGSSLROOTCERT", "/mine.pem")
	cfg := &api.ContainerConfig{Env: map[string]string{"HTTPS_PROXY": "http://x:aoc_old@gw:1"}}
	got := childEnv(cfg, "/b.pem", false)
	want := suppressUndiciProxyWarning(buildChildEnv(os.Environ(), cfg.Env, "/b.pem"))
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatal("the old path's child env changed")
	}
}

func TestUpsertProxyURLRefreshesAnAgentCredential(t *testing.T) {
	content := "[network]\nproxy_url = \"http://x:oc_agent_old@gw:1\"\n"
	updated, status := upsertGatewayProxyURL(content, "http://x:oc_agent_new@gw:1")
	if status != proxyURLRefreshed || !strings.Contains(updated, "oc_agent_new") {
		t.Fatalf("status = %v, content = %q", status, updated)
	}
}
