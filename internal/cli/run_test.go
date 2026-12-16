package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/testnet"

	"gopkg.in/yaml.v3"
)

func TestFindProxyURL(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{"HTTPS_PROXY", []string{"HOME=/home", "HTTPS_PROXY=https://proxy:8080"}, "https://proxy:8080"},
		{"HTTP_PROXY fallback", []string{"HTTP_PROXY=http://proxy:3128"}, "http://proxy:3128"},
		{"lowercase", []string{"https_proxy=https://lower:9090"}, "https://lower:9090"},
		{"HTTPS takes priority over HTTP", []string{"HTTP_PROXY=http://fallback", "HTTPS_PROXY=https://primary"}, "https://primary"},
		{"with credentials", []string{"HTTPS_PROXY=https://user:pass@proxy:8080"}, "https://user:pass@proxy:8080"},
		{"no proxy set", []string{"HOME=/home", "PATH=/usr/bin"}, ""},
		{"empty env", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findProxyURL(tt.env)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStripProxyCredentials(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want []string
	}{
		{
			"strips from HTTPS_PROXY",
			[]string{"HOME=/home", "HTTPS_PROXY=https://user:pass@proxy:8080/path"},
			[]string{"HOME=/home", "HTTPS_PROXY=https://proxy:8080/path"},
		},
		{
			"strips from all proxy vars",
			[]string{
				"HTTPS_PROXY=https://u:p@h:1",
				"HTTP_PROXY=http://u:p@h:2",
				"https_proxy=https://u:p@h:3",
				"http_proxy=http://u:p@h:4",
			},
			[]string{
				"HTTPS_PROXY=https://h:1",
				"HTTP_PROXY=http://h:2",
				"https_proxy=https://h:3",
				"http_proxy=http://h:4",
			},
		},
		{
			"preserves non-proxy vars",
			[]string{"HOME=/home", "PATH=/usr/bin"},
			[]string{"HOME=/home", "PATH=/usr/bin"},
		},
		{
			"preserves proxy without credentials",
			[]string{"HTTPS_PROXY=https://proxy:8080"},
			[]string{"HTTPS_PROXY=https://proxy:8080"},
		},
		{
			"handles entry without equals",
			[]string{"NOEQUALSSIGN"},
			[]string{"NOEQUALSSIGN"},
		},
		{
			"empty",
			[]string{},
			[]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripProxyCredentials(tt.env)
			if len(got) != len(tt.want) {
				t.Fatalf("len = %d, want %d\ngot:  %v\nwant: %v", len(got), len(tt.want), got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("[%d] got %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestAgentSkillDir(t *testing.T) {
	tests := []struct {
		cmd  string
		want agentSpec
		ok   bool
	}{
		{"claude", agentSpec{agentName: "Claude Code", baseDir: ".claude"}, true},
		{"cursor", agentSpec{agentName: "Cursor", baseDir: ".cursor", configDir: "Cursor"}, true},
		{"agent", agentSpec{agentName: "Cursor", baseDir: ".cursor", configDir: "Cursor"}, true},
		{"codex", agentSpec{agentName: "Codex", baseDir: ".agents", skipHook: true, nativeProxyConfig: ".codex", ownDir: ".codex"}, true},
		{"hermes", agentSpec{agentName: "Hermes", baseDir: ".hermes", skipHook: true, pluginGateway: true, dockerSandbox: true}, true},
		{"jcode", agentSpec{agentName: "jcode", baseDir: ".jcode", skipHook: true}, true},
		{"opencode", agentSpec{agentName: "OpenCode", baseDir: ".opencode", skillsDir: ".config/opencode", ownDir: ".opencode"}, true},
		{"openclaw", agentSpec{agentName: "OpenClaw", baseDir: ".openclaw", skipHook: true, needsAnthropicKey: true}, true},
		{"/usr/local/bin/cursor", agentSpec{agentName: "Cursor", baseDir: ".cursor", configDir: "Cursor"}, true},
		{"unknown", agentSpec{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			got, ok := agentSkillDir(tt.cmd)
			if ok != tt.ok {
				t.Fatalf("ok = %v, want %v", ok, tt.ok)
			}
			if got != tt.want {
				t.Errorf("spec = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEnsureEnv(t *testing.T) {
	t.Run("appends when absent", func(t *testing.T) {
		env := ensureEnv([]string{"HOME=/h"}, "ANTHROPIC_API_KEY", anthropicKeyPlaceholder)
		if v, ok := envValue(env, "ANTHROPIC_API_KEY"); !ok || v != anthropicKeyPlaceholder {
			t.Errorf("ANTHROPIC_API_KEY = %q, want placeholder", v)
		}
	})
	t.Run("an existing value wins (the user's shell key)", func(t *testing.T) {
		env := ensureEnv([]string{"ANTHROPIC_API_KEY=sk-ant-real"}, "ANTHROPIC_API_KEY", anthropicKeyPlaceholder)
		if len(env) != 1 {
			t.Fatalf("env grew to %d entries; a duplicate would be ambiguous under POSIX first-match", len(env))
		}
		if v, _ := envValue(env, "ANTHROPIC_API_KEY"); v != "sk-ant-real" {
			t.Errorf("ANTHROPIC_API_KEY = %q, want the existing value", v)
		}
	})
	t.Run("does not match on key prefix", func(t *testing.T) {
		env := ensureEnv([]string{"ANTHROPIC_API_KEY_BACKUP=x"}, "ANTHROPIC_API_KEY", anthropicKeyPlaceholder)
		if v, ok := envValue(env, "ANTHROPIC_API_KEY"); !ok || v != anthropicKeyPlaceholder {
			t.Errorf("ANTHROPIC_API_KEY = %q, want placeholder despite the prefixed sibling", v)
		}
	})
}

func TestCodexSkipsGatewayHook(t *testing.T) {
	// Codex renders injected hook context visibly in its transcript
	// (Claude injects it silently), so `onecli run` must NOT register the
	// gateway hook for Codex: the auto-loaded onecli-gateway skill carries
	// the same guidance without the per-prompt noise.
	spec, ok := agentSkillDir("codex")
	if !ok {
		t.Fatal("codex spec not found")
	}
	if !spec.skipHook {
		t.Error("codex must set skipHook so the gateway hook is not registered")
	}
	if spec.hooksFile != "" {
		t.Errorf("codex hooksFile = %q, want empty (hook is skipped)", spec.hooksFile)
	}
	// Claude, by contrast, keeps the hook (silent injection there).
	if claude, _ := agentSkillDir("claude"); claude.skipHook {
		t.Error("claude must keep the gateway hook (skipHook should be false)")
	}
}

func TestSuppressUndiciProxyWarning(t *testing.T) {
	t.Run("no-op without NODE_USE_ENV_PROXY", func(t *testing.T) {
		in := []string{"HOME=/h", "NODE_OPTIONS=--foo"}
		out := suppressUndiciProxyWarning(in)
		if v, _ := envValue(out, "NODE_OPTIONS"); v != "--foo" {
			t.Errorf("NODE_OPTIONS = %q, want untouched --foo", v)
		}
	})

	t.Run("adds NODE_OPTIONS when proxy flag present and none set", func(t *testing.T) {
		out := suppressUndiciProxyWarning([]string{"NODE_USE_ENV_PROXY=1"})
		if v, ok := envValue(out, "NODE_OPTIONS"); !ok || v != undiciWarningFlag {
			t.Errorf("NODE_OPTIONS = %q (present=%v), want %q", v, ok, undiciWarningFlag)
		}
	})

	t.Run("appends to existing NODE_OPTIONS in place", func(t *testing.T) {
		out := suppressUndiciProxyWarning([]string{"NODE_USE_ENV_PROXY=1", "NODE_OPTIONS=--max-old-space-size=4096"})
		v, _ := envValue(out, "NODE_OPTIONS")
		if v != "--max-old-space-size=4096 "+undiciWarningFlag {
			t.Errorf("NODE_OPTIONS = %q, want existing flag preserved + suppression", v)
		}
		// Must not create a second NODE_OPTIONS (POSIX first-match ambiguity).
		n := 0
		for _, kv := range out {
			if strings.HasPrefix(kv, "NODE_OPTIONS=") {
				n++
			}
		}
		if n != 1 {
			t.Errorf("NODE_OPTIONS entries = %d, want 1", n)
		}
	})

	t.Run("idempotent when already present", func(t *testing.T) {
		in := []string{"NODE_USE_ENV_PROXY=1", "NODE_OPTIONS=" + undiciWarningFlag}
		out := suppressUndiciProxyWarning(in)
		v, _ := envValue(out, "NODE_OPTIONS")
		if v != undiciWarningFlag {
			t.Errorf("NODE_OPTIONS = %q, want unchanged (no double-add)", v)
		}
	})

	t.Run("fills an empty NODE_OPTIONS", func(t *testing.T) {
		out := suppressUndiciProxyWarning([]string{"NODE_USE_ENV_PROXY=1", "NODE_OPTIONS="})
		if v, _ := envValue(out, "NODE_OPTIONS"); v != undiciWarningFlag {
			t.Errorf("NODE_OPTIONS = %q, want %q", v, undiciWarningFlag)
		}
	})
}

// The gateway is reached where this machine can reach it: the person's
// --gateway first. Else a Docker-internal name becomes the API's own
// host, and any other name is the server's, byte for byte.
//
// This pins a safety property, not a convenience: the address is where
// the session's token is sent, so it is only ever the server's exact
// name or the API's own host, and NO name is looked up to pick it. A
// lookup lets whoever answers it choose where the token goes. The test
// fails if one is made (testnet counts them).
func TestLocalGatewayAddress(t *testing.T) {
	tests := []struct{ name, address, flag, api, want string }{
		{"not a Docker-internal name: the server's, byte for byte", "Gw.Example.com:10255", "", "https://app.example.com", "Gw.Example.com:10255"},
		{"an address: kept", "10.1.2.3:10255", "", "https://app.example.com", "10.1.2.3:10255"},
		{"a Docker-internal name: the API's own host", "host.docker.internal:10255", "", "http://localhost:10254", "localhost:10255"},
		{"the other Docker-internal name", "gateway.docker.internal:10255", "", "http://10.0.0.5:10254", "10.0.0.5:10255"},
		{"a Docker-internal name with a compose service as the API", "host.docker.internal:10255", "", "http://api:10254", "api:10255"},
		{"--gateway with a host keeps the port", "gw.example.com:10255", "127.0.0.1", "https://app.example.com", "127.0.0.1:10255"},
		{"--gateway with a host and port wins over a Docker-internal name", "host.docker.internal:10255", "gateway:20255", "http://api:20256", "gateway:20255"},
		{"an address with no port is left alone", "gw.example.com", "", "https://app.example.com", "gw.example.com"},
	}
	before := testnet.Lookups()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := localGatewayAddress(tt.address, tt.flag, tt.api); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if n := testnet.Lookups() - before; n != 0 {
		t.Fatalf("%d names were looked up to pick the gateway's address: none may be", n)
	}
}

// A signed-in run's forwarder dials the gateway at that same address.
func TestASignedInRunReachesTheGatewayNamedByTheFlag(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName, src.gateway = "vlt_1", "Team", "127.0.0.1:20255"
	up, err := src.Upstream(t.Context())
	if err != nil || up.Address != "127.0.0.1:20255" {
		t.Fatalf("upstream %q (%v)", up.Address, err)
	}
}

func TestProxyURLWithHost(t *testing.T) {
	tests := []struct{ name, raw, host, want string }{
		{"rewrites host keeping port+creds", "http://oc_agent_tok:x@127.0.0.1:10255", "host.docker.internal", "http://oc_agent_tok:x@host.docker.internal:10255"},
		{"no port", "http://oc_agent_tok@localhost", "host.docker.internal", "http://oc_agent_tok@host.docker.internal"},
		{"empty input", "", "host.docker.internal", ""},
		{"a host with its own port keeps it", "http://oc_agent_tok:x@host.docker.internal:10255", "gw.example.com:8443", "http://oc_agent_tok:x@gw.example.com:8443"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := proxyURLWithHost(tt.raw, tt.host); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrependPythonPath(t *testing.T) {
	sep := string(os.PathListSeparator)
	t.Run("absent appends", func(t *testing.T) {
		got := prependPythonPath([]string{"HOME=/h"}, "/shim")
		if v, _ := envValue(got, "PYTHONPATH"); v != "/shim" {
			t.Errorf("PYTHONPATH = %q, want /shim", v)
		}
	})
	t.Run("existing prepends", func(t *testing.T) {
		got := prependPythonPath([]string{"PYTHONPATH=/a" + sep + "/b"}, "/shim")
		want := "/shim" + sep + "/a" + sep + "/b"
		if v, _ := envValue(got, "PYTHONPATH"); v != want {
			t.Errorf("PYTHONPATH = %q, want %q", v, want)
		}
	})
	t.Run("idempotent when already present", func(t *testing.T) {
		got := prependPythonPath([]string{"PYTHONPATH=/shim" + sep + "/a"}, "/shim")
		if v, _ := envValue(got, "PYTHONPATH"); v != "/shim"+sep+"/a" {
			t.Errorf("PYTHONPATH = %q", v)
		}
	})
}

func TestHermesSandboxEnv(t *testing.T) {
	var cfg hermesConfig
	// The user's own git setting, which the rewrites go after.
	cfg.Terminal.DockerEnv = map[string]any{
		"FOO": "bar", "GIT_CONFIG_COUNT": 1, "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "/work",
	}
	cfg.Terminal.DockerVolumes = []string{"/data:/data"}

	env := hermesSandboxEnv(cfg, "/home/u/.onecli/ca-bundle.pem", "/home/u/.onecli/pyca",
		"http://oc_agent_t:x@host.docker.internal:10255")

	if v, _ := envValue(env, "TERMINAL_DOCKER_PERSIST_ACROSS_PROCESSES"); v != "false" {
		t.Errorf("persist = %q, want false", v)
	}

	rawEnv, ok := envValue(env, "TERMINAL_DOCKER_ENV")
	if !ok {
		t.Fatal("TERMINAL_DOCKER_ENV missing")
	}
	var de map[string]string
	if err := json.Unmarshal([]byte(rawEnv), &de); err != nil {
		t.Fatalf("docker_env not valid JSON: %v", err)
	}
	if de["FOO"] != "bar" {
		t.Errorf("user docker_env clobbered: FOO=%q", de["FOO"])
	}
	if de["HTTPS_PROXY"] != "http://oc_agent_t:x@host.docker.internal:10255" {
		t.Errorf("HTTPS_PROXY = %q", de["HTTPS_PROXY"])
	}
	if de["SSL_CERT_FILE"] != "/etc/ssl/onecli-ca.pem" {
		t.Errorf("SSL_CERT_FILE = %q", de["SSL_CERT_FILE"])
	}
	if de["PYTHONPATH"] != "/opt/onecli-pyca" {
		t.Errorf("PYTHONPATH = %q", de["PYTHONPATH"])
	}
	if de["ONECLI_GATEWAY"] != "true" {
		t.Errorf("ONECLI_GATEWAY = %q", de["ONECLI_GATEWAY"])
	}
	// git and gh, as for a command onecli starts.
	for k, want := range map[string]string{
		"GH_TOKEN":             "onecli-gateway-placeholder",
		"GIT_CONFIG_KEY_0":     "safe.directory",
		"ONECLI_GIT_CONFIG_AT": "1",
		"GIT_CONFIG_KEY_1":     "url.https://github.com/.insteadOf",
		"GIT_CONFIG_VALUE_4":   "ssh://git@gist.github.com/",
		"GIT_CONFIG_COUNT":     "5",
	} {
		if de[k] != want {
			t.Errorf("%s = %q, want %q", k, de[k], want)
		}
	}

	rawVol, _ := envValue(env, "TERMINAL_DOCKER_VOLUMES")
	var vols []string
	if err := json.Unmarshal([]byte(rawVol), &vols); err != nil {
		t.Fatalf("volumes not valid JSON: %v", err)
	}
	if !slices.Contains(vols, "/data:/data") {
		t.Errorf("user volume dropped: %v", vols)
	}
	if !slices.Contains(vols, "/home/u/.onecli/ca-bundle.pem:/etc/ssl/onecli-ca.pem:ro") {
		t.Errorf("CA mount missing: %v", vols)
	}
}

func TestHermesSandboxEnv_NoCA(t *testing.T) {
	env := hermesSandboxEnv(hermesConfig{}, "", "", "")
	rawEnv, _ := envValue(env, "TERMINAL_DOCKER_ENV")
	var de map[string]string
	_ = json.Unmarshal([]byte(rawEnv), &de)
	if _, ok := de["SSL_CERT_FILE"]; ok {
		t.Errorf("should not set CA env when caPath empty: %v", de)
	}
	// With no way to the gateway, nothing for git and gh either.
	if _, ok := de["GH_TOKEN"]; ok {
		t.Errorf("GH_TOKEN set with no proxy: %v", de)
	}
	if de["ONECLI_GATEWAY"] != "true" {
		t.Error("ONECLI_GATEWAY should still be set")
	}
}

func TestContainerProxyURLForKeepsRealGatewayHost(t *testing.T) {
	const cloud = "https://x:aoc_tok@gateway.onecli.sh:443"
	if got := containerProxyURLFor(cloud, "api.onecli.sh"); got != cloud {
		t.Errorf("cloud gateway URL was rewritten: %q", got)
	}
	if got, want := containerProxyURLFor("http://x:t@127.0.0.1:10255", "127.0.0.1"), "http://x:t@host.docker.internal:10255"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestContainerProxyURLFor(t *testing.T) {
	const server = "http://oc_agent_tok:x@host.docker.internal:10255"
	tests := []struct{ name, gatewayHost, want string }{
		{"loopback 127.0.0.1 → host.docker.internal", "127.0.0.1", "http://oc_agent_tok:x@host.docker.internal:10255"},
		{"loopback localhost → host.docker.internal", "localhost", "http://oc_agent_tok:x@host.docker.internal:10255"},
		{"routable cloud host kept as-is", "api.onecli.sh", "http://oc_agent_tok:x@api.onecli.sh:10255"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := containerProxyURLFor(server, tt.gatewayHost); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHermesSandboxEnv_AddHost(t *testing.T) {
	addHostPresent := func(env []string) bool {
		raw, _ := envValue(env, "TERMINAL_DOCKER_EXTRA_ARGS")
		var args []string
		_ = json.Unmarshal([]byte(raw), &args)
		return slices.Contains(args, "host.docker.internal:host-gateway")
	}

	// host.docker.internal proxy → --add-host only on Linux.
	hdi := hermesSandboxEnv(hermesConfig{}, "/ca.pem", "/shim", "http://t@host.docker.internal:10255")
	if got, want := addHostPresent(hdi), runtime.GOOS == "linux"; got != want {
		t.Errorf("host.docker.internal proxy: --add-host=%v, want %v (GOOS=%s)", got, want, runtime.GOOS)
	}

	// Routable gateway host → never --add-host (container connects directly).
	if addHostPresent(hermesSandboxEnv(hermesConfig{}, "/ca.pem", "/shim", "http://t@api.onecli.sh:10255")) {
		t.Error("routable gateway host should not get --add-host")
	}
}

func TestHermesSandboxEnv_PythonPath(t *testing.T) {
	// User's docker_env PYTHONPATH is preserved (shim prepended), not clobbered.
	var cfg hermesConfig
	cfg.Terminal.DockerEnv = map[string]any{"PYTHONPATH": "/app/libs"}
	env := hermesSandboxEnv(cfg, "/ca.pem", "/shim", "")
	raw, _ := envValue(env, "TERMINAL_DOCKER_ENV")
	var de map[string]string
	if err := json.Unmarshal([]byte(raw), &de); err != nil {
		t.Fatalf("docker_env not valid JSON: %v", err)
	}
	if de["PYTHONPATH"] != "/opt/onecli-pyca:/app/libs" {
		t.Errorf("PYTHONPATH = %q, want shim prepended to user value", de["PYTHONPATH"])
	}

	// No shim installed (shimDir=="") → don't point PYTHONPATH at an unmounted dir.
	env = hermesSandboxEnv(hermesConfig{}, "/ca.pem", "", "")
	raw, _ = envValue(env, "TERMINAL_DOCKER_ENV")
	de = nil
	_ = json.Unmarshal([]byte(raw), &de)
	if _, ok := de["PYTHONPATH"]; ok {
		t.Errorf("PYTHONPATH should be unset when shim absent: %q", de["PYTHONPATH"])
	}
}

func TestEnableHermesPlugin(t *testing.T) {
	t.Run("creates minimal config when absent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		assertPluginEnabled(t, path)
	})

	t.Run("adds to existing config preserving other keys", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, path, "terminal:\n  backend: docker\nsecurity:\n  redact_secrets: true\n")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		data, _ := os.ReadFile(path)
		if s := string(data); !strings.Contains(s, "backend: docker") || !strings.Contains(s, "redact_secrets") {
			t.Errorf("existing keys lost:\n%s", s)
		}
		assertPluginEnabled(t, path)
	})

	t.Run("idempotent when already enabled", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, path, "plugins:\n  enabled:\n    - onecli-gateway\n")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err != nil {
			t.Fatal(err)
		}
		if changed {
			t.Error("should be a no-op when already enabled")
		}
	})

	t.Run("adds enabled list under existing plugins", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, path, "plugins:\n  disabled:\n    - noisy\n")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		assertPluginEnabled(t, path)
		if data, _ := os.ReadFile(path); !strings.Contains(string(data), "noisy") {
			t.Errorf("existing plugins.disabled lost:\n%s", data)
		}
	})

	t.Run("promotes scalar enabled, keeping the user's value", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, path, "plugins:\n  enabled: my-plugin\n")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		assertPluginEnabled(t, path)
		if data, _ := os.ReadFile(path); !strings.Contains(string(data), "my-plugin") {
			t.Errorf("user's scalar plugin value was dropped:\n%s", data)
		}
	})

	t.Run("explicit null enabled becomes a clean sequence, no literal null entry", func(t *testing.T) {
		for _, nullForm := range []string{"null", "~", ""} {
			path := filepath.Join(t.TempDir(), "config.yaml")
			writeFile(t, path, "plugins:\n  enabled: "+nullForm+"\n")
			changed, err := enableHermesPlugin(path, "onecli-gateway")
			if err != nil || !changed {
				t.Fatalf("nullForm=%q: changed=%v err=%v", nullForm, changed, err)
			}
			assertPluginEnabled(t, path)
			data, _ := os.ReadFile(path)
			var cfg struct {
				Plugins struct {
					Enabled []string `yaml:"enabled"`
				} `yaml:"plugins"`
			}
			if err := yaml.Unmarshal(data, &cfg); err != nil {
				t.Fatalf("nullForm=%q: result not valid YAML: %v", nullForm, err)
			}
			if want := []string{"onecli-gateway"}; !slices.Equal(cfg.Plugins.Enabled, want) {
				t.Errorf("nullForm=%q: enabled = %v, want %v (a null scalar must not become a list entry)", nullForm, cfg.Plugins.Enabled, want)
			}
		}
	})

	t.Run("errors on duplicate plugins keys instead of false success", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, path, "plugins:\n  enabled:\n    - a\nplugins:\n  enabled:\n    - b\n")
		changed, err := enableHermesPlugin(path, "onecli-gateway")
		if err == nil {
			t.Error("expected an error for duplicate top-level plugins keys")
		}
		if changed {
			t.Error("must not report changed=true on a duplicate-key config")
		}
	})
}

func envValue(env []string, key string) (string, bool) {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return kv[len(key)+1:], true
		}
	}
	return "", false
}

func assertPluginEnabled(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Plugins struct {
			Enabled []string `yaml:"enabled"`
		} `yaml:"plugins"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("result not valid YAML: %v\n%s", err, data)
	}
	if slices.Contains(cfg.Plugins.Enabled, "onecli-gateway") {
		return
	}
	t.Errorf("onecli-gateway not in plugins.enabled:\n%s", data)
}

func TestVscodeSettingsPath(t *testing.T) {
	path := vscodeSettingsPath("TestApp")
	switch runtime.GOOS {
	case "darwin":
		if !strings.Contains(path, "Application Support/TestApp") {
			t.Errorf("darwin path %q missing Application Support/TestApp", path)
		}
	case "linux":
		if !strings.Contains(path, ".config/TestApp") {
			t.Errorf("linux path %q missing .config/TestApp", path)
		}
	default:
		if path != "" {
			t.Errorf("unsupported OS should return empty, got %q", path)
		}
		return
	}
	if !strings.HasSuffix(path, filepath.Join("User", "settings.json")) {
		t.Errorf("path %q should end with User/settings.json", path)
	}
}

func TestMergeVSCodeProxySettings_NewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "User", "settings.json")

	err := mergeVSCodeProxySettings(path, "https://proxy:8080", "Basic dTpw", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readSettingsMap(t, path)
	if got["http.proxy"] != "https://proxy:8080" {
		t.Errorf("http.proxy = %v", got["http.proxy"])
	}
	if got["http.proxyAuthorization"] != "Basic dTpw" {
		t.Errorf("http.proxyAuthorization = %v", got["http.proxyAuthorization"])
	}
}

func TestMergeVSCodeProxySettings_PreservesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, `{
    "editor.fontSize": 14,
    "workbench.colorTheme": "One Dark Pro"
}
`)

	err := mergeVSCodeProxySettings(path, "https://proxy:8080", "Basic dTpw", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readSettingsMap(t, path)
	if got["editor.fontSize"] != float64(14) {
		t.Errorf("editor.fontSize = %v, want 14", got["editor.fontSize"])
	}
	if got["workbench.colorTheme"] != "One Dark Pro" {
		t.Errorf("workbench.colorTheme = %v", got["workbench.colorTheme"])
	}
	if got["http.proxy"] != "https://proxy:8080" {
		t.Errorf("http.proxy = %v", got["http.proxy"])
	}
}

func TestMergeVSCodeProxySettings_UpdatesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, `{
    "http.proxy": "https://old:1111",
    "editor.fontSize": 14,
    "http.proxyAuthorization": "Basic b2xk"
}
`)

	err := mergeVSCodeProxySettings(path, "https://new:2222", "Basic bmV3", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readSettingsMap(t, path)
	if got["http.proxy"] != "https://new:2222" {
		t.Errorf("http.proxy = %v, want https://new:2222", got["http.proxy"])
	}
	if got["http.proxyAuthorization"] != "Basic bmV3" {
		t.Errorf("http.proxyAuthorization = %v, want Basic bmV3", got["http.proxyAuthorization"])
	}
	if got["editor.fontSize"] != float64(14) {
		t.Errorf("editor.fontSize lost, got %v", got["editor.fontSize"])
	}
}

func TestMergeVSCodeProxySettings_TerminalEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, `{}`)

	termEnv := map[string]string{
		"HTTPS_PROXY": "https://proxy:8080",
		"HTTP_PROXY":  "http://proxy:8080",
	}
	err := mergeVSCodeProxySettings(path, "https://proxy:8080", "Basic dTpw", termEnv)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readSettingsMap(t, path)
	termKey := "terminal.integrated.env.osx"
	if runtime.GOOS == "linux" {
		termKey = "terminal.integrated.env.linux"
	}
	termObj, ok := got[termKey].(map[string]any)
	if !ok {
		t.Fatalf("%s missing or not an object", termKey)
	}
	if termObj["HTTPS_PROXY"] != "https://proxy:8080" {
		t.Errorf("terminal HTTPS_PROXY = %v", termObj["HTTPS_PROXY"])
	}
}

func TestMergeVSCodeProxySettings_RejectsJSONC(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, `{
    // this is a comment
    "editor.fontSize": 14
}
`)

	err := mergeVSCodeProxySettings(path, "https://proxy:8080", "Basic dTpw", nil)
	if err == nil {
		t.Fatal("expected error for JSONC input")
	}
	if !strings.Contains(err.Error(), "comments or invalid JSON") {
		t.Errorf("error = %q, want mention of comments", err.Error())
	}
}

func TestRegisterUserPromptHook_NewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".codex", "hooks.json")

	changed, err := registerUserPromptHook(path, "bash /home/u/.agents/hooks/UserPromptSubmit/onecli_gateway_detect.sh", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("changed = false, want true")
	}

	entries := userPromptEntries(t, path)
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	entry := entries[0].(map[string]any)
	if _, hasMatcher := entry["matcher"]; hasMatcher {
		t.Error("dedicated hooks file entry should not include matcher")
	}
	inner := entry["hooks"].([]any)[0].(map[string]any)
	if inner["type"] != "command" {
		t.Errorf("type = %v, want command", inner["type"])
	}
}

func TestRegisterUserPromptHook_PreservesExistingHooks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	writeFile(t, path, `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "notify.sh session"}]}
    ],
    "UserPromptSubmit": [
      {"hooks": [{"type": "command", "command": "notify.sh prompt"}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "notify.sh stop"}]}
    ]
  }
}
`)

	changed, err := registerUserPromptHook(path, "bash detect.sh", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !changed {
		t.Fatal("changed = false, want true")
	}

	m := readSettingsMap(t, path)
	hooks := m["hooks"].(map[string]any)
	for _, event := range []string{"SessionStart", "Stop"} {
		if entries, ok := hooks[event].([]any); !ok || len(entries) != 1 {
			t.Errorf("existing %s hooks were dropped", event)
		}
	}
	entries := hooks["UserPromptSubmit"].([]any)
	if len(entries) != 2 {
		t.Fatalf("UserPromptSubmit entries = %d, want 2 (existing + ours)", len(entries))
	}
	first := entries[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if first["command"] != "notify.sh prompt" {
		t.Errorf("existing entry displaced: %v", first["command"])
	}
}

func TestRegisterUserPromptHook_Idempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")

	if changed, err := registerUserPromptHook(path, "bash detect.sh", false); err != nil || !changed {
		t.Fatalf("first call: changed=%v err=%v", changed, err)
	}
	if changed, err := registerUserPromptHook(path, "bash detect.sh", false); err != nil || changed {
		t.Fatalf("second call: changed=%v err=%v, want no-op", changed, err)
	}
	if entries := userPromptEntries(t, path); len(entries) != 1 {
		t.Errorf("entries = %d, want 1", len(entries))
	}
}

func TestRegisterUserPromptHook_SettingsMatcher(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")

	if _, err := registerUserPromptHook(path, "bash detect.sh", true); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	entry := userPromptEntries(t, path)[0].(map[string]any)
	if m, ok := entry["matcher"]; !ok || m != "" {
		t.Errorf("matcher = %v (present=%v), want empty string present", m, ok)
	}
}

func TestRegisterUserPromptHook_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	writeFile(t, path, `{not json`)

	if _, err := registerUserPromptHook(path, "bash detect.sh", false); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestGatewayDetectHook_EmitsJSONEnvelope(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook script requires bash")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(script, []byte(gatewayDetectHook), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("gateway active", func(t *testing.T) {
		cmd := exec.Command("bash", script)
		cmd.Env = []string{"ONECLI_GATEWAY=true", "HTTPS_PROXY=http://onecli:pw@127.0.0.1:41234"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("hook failed: %v", err)
		}
		var envelope struct {
			HookSpecificOutput struct {
				HookEventName     string `json:"hookEventName"`
				AdditionalContext string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(out, &envelope); err != nil {
			t.Fatalf("hook output is not valid JSON: %v\noutput: %s", err, out)
		}
		if envelope.HookSpecificOutput.HookEventName != "UserPromptSubmit" {
			t.Errorf("hookEventName = %q, want UserPromptSubmit", envelope.HookSpecificOutput.HookEventName)
		}
		if !strings.Contains(envelope.HookSpecificOutput.AdditionalContext, "OneCLI gateway active") {
			t.Errorf("additionalContext = %q, want gateway notice", envelope.HookSpecificOutput.AdditionalContext)
		}
	})

	t.Run("gateway inactive", func(t *testing.T) {
		cmd := exec.Command("bash", script)
		cmd.Env = []string{"HTTPS_PROXY=http://corp-proxy:8080"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("hook failed: %v", err)
		}
		if len(bytes.TrimSpace(out)) != 0 {
			t.Errorf("expected no output when gateway inactive, got: %s", out)
		}
	})
}

// TestMaybeInstallGatewayHook_DedicatedHooksFile covers the dedicated
// hooks-file registration path (a home-relative hooksFile, no matcher, plus
// the one-time trust notice), exercised via a Codex-style ~/.codex/hooks.json.
// `onecli run` registers no hook for Codex itself (Codex renders injected
// hook context visibly, see supportedAgents). This covers the helper for
// any agent that opts into a dedicated hooks file.
func TestMaybeInstallGatewayHook_DedicatedHooksFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test overrides HOME, which UserHomeDir ignores on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Pre-existing hooks.json with a third-party hook, as other Codex tools
	// write it (no matcher field).
	hooksPath := filepath.Join(home, ".codex", "hooks.json")
	writeFile(t, hooksPath, `{
  "hooks": {
    "SessionStart": [
      {"hooks": [{"type": "command", "command": "notify.sh session"}]}
    ]
  }
}
`)

	streams, _, stderr := bufferStreams("")
	out := output.NewPrinter(streams, output.ModeJSON, nil)
	maybeInstallGatewayHook(out, "Codex", ".agents", ".codex/hooks.json")

	// Hook script lands under the shared .agents dir.
	scriptPath := filepath.Join(home, ".agents", "hooks", "UserPromptSubmit", "onecli_gateway_detect.sh")
	script, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("hook script not written: %v", err)
	}
	if !bytes.Equal(script, []byte(gatewayDetectHook)) {
		t.Error("hook script content mismatch")
	}

	// Registration lands in ~/.codex/hooks.json, preserving the existing hook.
	m := readSettingsMap(t, hooksPath)
	hooks := m["hooks"].(map[string]any)
	if _, ok := hooks["SessionStart"].([]any); !ok {
		t.Error("existing SessionStart hook was dropped")
	}
	entries, _ := hooks["UserPromptSubmit"].([]any)
	if len(entries) != 1 {
		t.Fatalf("UserPromptSubmit entries = %d, want 1", len(entries))
	}
	cmd := entries[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)
	if cmd != "bash "+scriptPath {
		t.Errorf("command = %q, want %q", cmd, "bash "+scriptPath)
	}
	if !strings.Contains(stderr.String(), "installed gateway hook for Codex") {
		t.Errorf("stderr = %q, want install notice", stderr.String())
	}
	if !strings.Contains(stderr.String(), "run /hooks inside it to trust") {
		t.Errorf("stderr = %q, want one-time trust notice for dedicated hooks file", stderr.String())
	}

	// The Claude-style settings.json must not be created when hooksFile is set.
	if _, err := os.Stat(filepath.Join(home, ".agents", "settings.json")); !os.IsNotExist(err) {
		t.Error("settings.json should not be created when hooksFile is set")
	}
}

func TestUpsertGatewayProxyURL(t *testing.T) {
	gw := "http://oc_agent_new:x@127.0.0.1:10255"
	tests := []struct {
		name    string
		content string
		want    string
		status  proxyURLStatus
	}{
		{
			name:    "empty file gets network section",
			content: "",
			want:    "\n[network]\nproxy_url = \"" + gw + "\"\n",
			status:  proxyURLAdded,
		},
		{
			name:    "existing config gets section appended",
			content: "model = \"o4\"\n",
			want:    "model = \"o4\"\n\n[network]\nproxy_url = \"" + gw + "\"\n",
			status:  proxyURLAdded,
		},
		{
			name:    "stale gateway url refreshed in place",
			content: "# codex config\nmodel = \"o4\"\n\n[network]\nproxy_url = \"http://oc_agent_old:x@127.0.0.1:10255\"\nkeep = true\n",
			want:    "# codex config\nmodel = \"o4\"\n\n[network]\nproxy_url = \"" + gw + "\"\nkeep = true\n",
			status:  proxyURLRefreshed,
		},
		{
			name:    "current gateway url untouched",
			content: "[network]\nproxy_url = \"" + gw + "\"\n",
			want:    "[network]\nproxy_url = \"" + gw + "\"\n",
			status:  proxyURLCurrent,
		},
		{
			name:    "user-managed proxy untouched",
			content: "[network]\nproxy_url = \"http://corp-proxy:8080\"\n",
			want:    "[network]\nproxy_url = \"http://corp-proxy:8080\"\n",
			status:  proxyURLForeign,
		},
		{
			name:    "unparseable proxy_url line untouched",
			content: "[network]\nproxy_url = \"http://oc_agent_old:x@127.0.0.1:10255\" # pinned\n",
			want:    "[network]\nproxy_url = \"http://oc_agent_old:x@127.0.0.1:10255\" # pinned\n",
			status:  proxyURLForeign,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, status := upsertGatewayProxyURL(tt.content, gw)
			if got != tt.want {
				t.Errorf("content = %q, want %q", got, tt.want)
			}
			if status != tt.status {
				t.Errorf("status = %d, want %d", status, tt.status)
			}
		})
	}
}

func TestMaybeInjectNativeProxyConfig_RefreshesStaleToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test overrides HOME, which UserHomeDir ignores on windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	configPath := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o750); err != nil {
		t.Fatal(err)
	}
	stale := "model = \"o4\"\n\n[network]\nproxy_url = \"http://oc_agent_old:x@127.0.0.1:10255\"\n"
	if err := os.WriteFile(configPath, []byte(stale), 0o600); err != nil {
		t.Fatal(err)
	}

	streams, _, stderr := bufferStreams("")
	out := output.NewPrinter(streams, output.ModeJSON, nil)
	env := []string{"HTTPS_PROXY=http://oc_agent_new:x@127.0.0.1:10255"}
	maybeInjectNativeProxyConfig(out, "Codex", ".codex", env)

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, "oc_agent_new") {
		t.Errorf("stale token was not refreshed: %s", content)
	}
	if strings.Contains(content, "oc_agent_old") {
		t.Errorf("stale token still present: %s", content)
	}
	if !strings.Contains(content, "model = \"o4\"") {
		t.Errorf("unrelated config was dropped: %s", content)
	}
	if !strings.Contains(stderr.String(), "updated native proxy for Codex") {
		t.Errorf("stderr = %q, want update notice", stderr.String())
	}

	// A user-managed proxy_url must survive and produce a warning.
	custom := "[network]\nproxy_url = \"http://corp-proxy:8080\"\n"
	if err := os.WriteFile(configPath, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	maybeInjectNativeProxyConfig(out, "Codex", ".codex", env)
	data, err = os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != custom {
		t.Errorf("user-managed config was modified: %s", data)
	}
	if !strings.Contains(stderr.String(), "custom proxy_url") {
		t.Errorf("stderr = %q, want custom proxy warning", stderr.String())
	}
}

func userPromptEntries(t *testing.T, path string) []any {
	t.Helper()
	m := readSettingsMap(t, path)
	hooks, _ := m["hooks"].(map[string]any)
	entries, _ := hooks["UserPromptSubmit"].([]any)
	return entries
}

func readSettingsMap(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshaling %s: %v\ncontent: %s", path, err, data)
	}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The child's environment is the slice handed to exec, so Codex's CA
// variable must be in that slice: once, with the gateway's file.
func TestWithCodexCA(t *testing.T) {
	env := []string{"USER=u", "CODEX_CA_CERTIFICATE=/stale.pem"}
	got := withCodexCA(env, "/ca.pem")
	if v, ok := envValue(got, "CODEX_CA_CERTIFICATE"); !ok || v != "/ca.pem" {
		t.Fatalf("CODEX_CA_CERTIFICATE = %q, %v", v, ok)
	}
	if n := strings.Count(strings.Join(got, "\n"), "CODEX_CA_CERTIFICATE="); n != 1 {
		t.Fatalf("the variable is set %d times: %v", n, got)
	}
	if got := withCodexCA(env, ""); len(got) != 2 || got[1] != "CODEX_CA_CERTIFICATE=/stale.pem" {
		t.Fatalf("with no CA file the environment changed: %v", got)
	}
}

// An address in agent.env is used as written by every command, run
// included: the Docker-internal rule applies only where the CLI learns
// the address from the server. A file the served connect script wrote
// names the gateway as the server gave it, and a person may have named a
// Docker-internal host with --gateway: in the file the two look the
// same, so neither is rewritten. This fails if the old rewrite of run
// comes back.
func TestAGatewayInAgentEnvIsUsedAsWritten(t *testing.T) {
	const written = "host.docker.internal:10255"
	want := "http://x:" + testToken + "@" + written
	shown := func(s string) string { return strings.ReplaceAll(s, testToken, "<token>") }
	proxyOf := func(env []string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "HTTPS_PROXY="); ok {
				return v
			}
		}
		return ""
	}
	setups := map[string]func(t *testing.T, dir string){
		"a file as the served script writes it": func(t *testing.T, dir string) {
			if _, err := sessionenv.Write(dir, sessionenv.Settings{
				SessionID: "ses_1", VaultID: "vlt_1", Token: testToken,
				Scheme: "http", Address: written, CAFile: filepath.Join(dir, sessionenv.CAFileName),
				BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
			}); err != nil {
				t.Fatal(err)
			}
		},
		"connect --gateway with a Docker-internal name": func(t *testing.T, _ string) {
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			h.ok("connect", "--from-env", "--gateway", written, "--no-profile")
			if got := h.object()["gateway"]; got != "http://"+written {
				t.Fatalf("connect wrote %v", got)
			}
			t.Setenv(sessionenv.TokenVar, "")
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			_, dir := sessionHome(t)
			setup(t, dir)
			before := testnet.Lookups()

			h := newHarness(t)
			h.ok("run", "--", "sh")
			if len(h.execed) != 1 {
				t.Fatalf("run started %d commands", len(h.execed))
			}
			if got := proxyOf(h.execed[0].Env); got != want {
				t.Errorf("run: the agent's proxy is %q, want it as written", shown(got))
			}

			// exec and connect read the same settings.
			f := newHarness(t).factory()
			cfg, err := f.heldRunConfig(t.Context(), f.SessionAPI(), false, sessionenv.ProxyUser)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Env["HTTPS_PROXY"]; got != want {
				t.Errorf("exec and connect: the proxy is %q, want it as written", shown(got))
			}
			h = newHarness(t)
			h.ok("exec", "--", "sh", "-c", `printf %s "$HTTPS_PROXY"`)
			if got := h.stdout.String(); got != want {
				t.Errorf("exec: the command's proxy is %q, want it as written", shown(got))
			}

			// Only the person's --gateway on run replaces it.
			h = newHarness(t)
			h.ok("run", "--gateway", "10.0.0.7:20255", "--", "sh")
			if got := proxyOf(h.execed[0].Env); got != "http://x:"+testToken+"@10.0.0.7:20255" {
				t.Errorf("run --gateway: the agent's proxy is %q", shown(got))
			}
			if n := testnet.Lookups() - before; n != 0 {
				t.Fatalf("%d names were looked up", n)
			}
		})
	}
}

// With no agent.env the address comes from the server, and there the
// rule applies, with the API's own host whatever it is.
func TestAGatewayLearnedFromTheServerFollowsTheRule(t *testing.T) {
	for api, want := range map[string]string{
		"http://10.0.0.5:10254":   "10.0.0.5:10255",
		"https://app.example.com": "app.example.com:10255",
		"http://api:10254":        "api:10255",
		"http://127.0.0.1:10254":  "127.0.0.1:10255",
	} {
		if got := localGatewayAddress("host.docker.internal:10255", "", api); got != want {
			t.Errorf("API %s: %q, want %q", api, got, want)
		}
	}
	// A signed-in run's own session: its forwarder's upstream.
	h, _ := sessionHarness(t, sessionVaults[:1])
	c := &runOptions{f: h.factory(), Args: []string{"claude"}}
	src, err := c.runSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.cur.Gateway.Address = "host.docker.internal:10255"
	src.mu.Unlock()
	up, err := src.Upstream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if up.Address != "127.0.0.1:10255" {
		t.Fatalf("a signed-in run's gateway is %q, want the API's own host", up.Address)
	}
}

// CR-33: each caller hands the rule the API it called. The stand-in is
// reached as localhost here, so the host written must be localhost: a
// caller that passes no API falls back to 127.0.0.1 and fails this.
func TestEachCallerGivesTheRuleTheAPIItCalled(t *testing.T) {
	const served, want = "host.docker.internal:10255", "localhost:10255"
	me := func(h *harness) {
		h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"id": "ses_1", "name": "linux", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
				"expiresAt": nil, "gateway": map[string]any{"address": served, "scheme": "http"}})
		})
	}
	before := testnet.Lookups()
	t.Run("connect", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.apiAs = "localhost"
		me(h)
		h.ok("connect", "--from-env", "--no-profile")
		if got := h.object()["gateway"]; got != "http://"+want {
			t.Fatalf("connect wrote %v", got)
		}
	})
	t.Run("a token with no agent.env", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.apiAs = "localhost"
		me(h)
		h.ok("exec", "--", "sh", "-c", `printf %s "$HTTPS_PROXY"`)
		if got := h.stdout.String(); got != "http://x:"+testToken+"@"+want {
			t.Fatalf("exec: the proxy is %q", strings.ReplaceAll(got, testToken, "<token>"))
		}
	})
	t.Run("a run's own session", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		h.apiAs = "localhost"
		s.gateway = served
		c := &runOptions{f: h.factory(), Args: []string{"claude"}}
		src, err := c.runSource(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		up, err := src.Upstream(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if up.Address != want {
			t.Fatalf("a signed-in run's gateway is %q", up.Address)
		}
	})
	if n := testnet.Lookups() - before; n != 0 {
		t.Fatalf("%d names were asked of a name server", n)
	}
}

// --gateway is a host, or a host and a port in range. Anything else is
// refused before any call, with words about the flag.
func TestGatewayFlagIsAHostOrAHostAndPort(t *testing.T) {
	for _, good := range []string{"", "gateway", "gw.example.com", "10.0.0.7", "host.docker.internal:10255", "127.0.0.1:1", "gw:65535", "onecli_gateway", "onecli_gateway:10255"} {
		if err := checkGatewayFlag(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
	for _, bad := range []string{":10255", "gw:", "gw:0", "gw:99999", "gw:65536", "http://gw:1", "gw/x:1", "u@gw:1", "gw :1", "gw\n:1", "[::1]:1", "::1", "gw:1:2", "-gw", "gw-", "_gw", "gw_"} {
		if err := checkGatewayFlag(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	for _, cmd := range [][]string{{"connect", "--gateway", "gw:99999"}, {"run", "--gateway", ":1", "--", "sh"}} {
		h := newHarness(t)
		e := h.fails(exitcode.CodeValidation, exitcode.Error, cmd...)
		if !strings.Contains(e.Error, "--gateway") {
			t.Errorf("%v: the refusal does not name the flag: %+v", cmd, e)
		}
		if n := len(h.api.allCalls()); n != 0 {
			t.Errorf("%v: %d calls before the refusal", cmd, n)
		}
	}
}

// With no client, the placeholder file for codex is the built-in one, and
// no call is made: a run that holds no API key has nothing to read the
// newer one with.
func TestCodexStubWithNoClientIsTheBuiltInOne(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	maybeCreateCodexAuthStub(t.Context(), h.factory().Printer(), nil)
	data, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
	if err != nil || string(data) != codexAuthStub() {
		t.Fatalf("stub = %q, %v", data, err)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

func TestHermesManagedConfig(t *testing.T) {
	env := hermesSandboxEnv(hermesConfig{}, "/home/u/.onecli/ca-bundle.pem", "", "https://t@gw.example:443")
	var got struct {
		Terminal struct {
			DockerEnv     map[string]string `json:"docker_env"`
			DockerVolumes []string          `json:"docker_volumes"`
			Persist       *bool             `json:"docker_persist_across_processes"`
		} `json:"terminal"`
	}
	if err := json.Unmarshal([]byte(hermesManagedConfig(env)), &got); err != nil {
		t.Fatalf("managed config is not JSON: %v", err)
	}
	if got.Terminal.DockerEnv["HTTPS_PROXY"] != "https://t@gw.example:443" {
		t.Errorf("HTTPS_PROXY = %q", got.Terminal.DockerEnv["HTTPS_PROXY"])
	}
	if got.Terminal.DockerEnv["SSL_CERT_FILE"] != "/etc/ssl/onecli-ca.pem" {
		t.Errorf("SSL_CERT_FILE = %q", got.Terminal.DockerEnv["SSL_CERT_FILE"])
	}
	if len(got.Terminal.DockerVolumes) != 1 || got.Terminal.DockerVolumes[0] != "/home/u/.onecli/ca-bundle.pem:/etc/ssl/onecli-ca.pem:ro" {
		t.Errorf("volumes = %v", got.Terminal.DockerVolumes)
	}
	if got.Terminal.Persist == nil || *got.Terminal.Persist {
		t.Errorf("docker_persist_across_processes should be false")
	}
	if hermesManagedConfig(nil) != "" {
		t.Errorf("no sandbox env should render no config")
	}
}

func TestApplyHermesManagedDir(t *testing.T) {
	if _, err := os.Stat(hermesSystemManagedDir); err == nil {
		t.Skip("machine has a system Hermes managed dir")
	}
	home := t.TempDir()
	sandbox := hermesSandboxEnv(hermesConfig{}, "/ca.pem", "", "https://t@gw.example:443")
	streams, _, _ := bufferStreams("")
	out := output.NewPrinter(streams, output.ModeJSON, nil)

	env := applyHermesManagedDir(out, []string{"A=b"}, home, sandbox)
	dir := filepath.Join(home, ".onecli", "hermes-managed")
	if v, _ := lookupEnv(env, "HERMES_MANAGED_DIR"); v != dir {
		t.Fatalf("HERMES_MANAGED_DIR = %q, want %q", v, dir)
	}
	st, err := os.Stat(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("config.yaml mode = %v, want 0600", st.Mode().Perm())
	}

	// An existing managed dir is the administrator's: never replace it.
	env = applyHermesManagedDir(out, []string{"HERMES_MANAGED_DIR=/opt/corp"}, t.TempDir(), sandbox)
	if v, _ := lookupEnv(env, "HERMES_MANAGED_DIR"); v != "/opt/corp" {
		t.Errorf("existing HERMES_MANAGED_DIR was replaced: %q", v)
	}
}
