package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// ── enforceUpstream ─────────────────────────────────────────────────────

func TestEnforceUpstream(t *testing.T) {
	up, err := enforceUpstream("http://x:oc_agent_secret@gw.example.com:10255")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if up.Address != "gw.example.com:10255" || up.TLS != nil {
		t.Errorf("upstream = %+v", up)
	}
	if up.Auth != localproxy.BasicAuth("x", "oc_agent_secret") {
		t.Errorf("auth = %q", up.Auth)
	}
	up, err = enforceUpstream("https://x:oc_agent_secret@gw.example.com")
	if err != nil || up.Address != "gw.example.com:443" || up.TLS == nil {
		t.Errorf("https upstream = %+v (%v)", up, err)
	}
}

func TestEnforceUpstreamRejectsCredentialless(t *testing.T) {
	if _, err := enforceUpstream("http://gw.example.com:10255"); err == nil {
		t.Fatal("expected error for URL without credentials")
	}
	if _, err := enforceUpstream(""); err == nil {
		t.Fatal("expected error for empty URL")
	}
}

// ── parseForwarderArgs ──────────────────────────────────────────────────

func TestParseForwarderArgs(t *testing.T) {
	for _, flag := range []string{enforceForwarderFlag, sessionForwarderFlag} {
		got, pid, ok := parseForwarderArgs([]string{flag, "--parent-pid", "1234"})
		if !ok || pid != 1234 || got != flag {
			t.Errorf("%s: got flag=%q pid=%d ok=%v", flag, got, pid, ok)
		}
	}
	for _, argv := range [][]string{
		{"run", "--", "claude"},
		{enforceForwarderFlag},
		{enforceForwarderFlag, "--parent-pid", "x"},
		{"__other", "--parent-pid", "1"},
		nil,
	} {
		if _, _, ok := parseForwarderArgs(argv); ok {
			t.Errorf("%q must not parse as a forwarder", argv)
		}
	}
}

// The forwarding itself is tested in internal/localproxy.

// ── writeEnforceSettings ────────────────────────────────────────────────

func TestWriteEnforceSettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("'onecli run' does not work on Windows yet, and the rules name Unix paths")
	}
	testhome.Set(t, t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "/elsewhere/claude")
	path, err := writeEnforceSettings(61234)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}

	var got claudeSandboxSettings
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("settings not valid JSON: %v", err)
	}
	if !got.Sandbox.Enabled || !got.Sandbox.FailIfUnavailable {
		t.Errorf("sandbox must be enabled + fail-closed: %+v", got.Sandbox)
	}
	if got.Sandbox.AllowUnsandboxedCommands {
		t.Error("the dangerouslyDisableSandbox escape hatch must be off")
	}
	if got.Sandbox.Network.HTTPProxyPort != 61234 {
		t.Errorf("proxy port = %d", got.Sandbox.Network.HTTPProxyPort)
	}
	if len(got.Sandbox.Network.AllowedDomains) != 1 || got.Sandbox.Network.AllowedDomains[0] != "*" {
		t.Errorf("allowedDomains = %v (host policy belongs to the gateway)", got.Sandbox.Network.AllowedDomains)
	}

	if got.Sandbox.Network.SOCKSProxyPort != 61234 {
		t.Errorf("socks port = %d: Claude Code opens a way out of its own", got.Sandbox.Network.SOCKSProxyPort)
	}
	want := []string{
		"Read(~/.ssh/**)", "Read(~/.aws/**)", "Read(~/.onecli/credentials/**)", "Read(~/.onecli/credentials-dev/**)",
		"Edit(//**/.claude/settings*.json)", "Edit(//**/.claude/hooks/**)", "Edit(//**/.claude/skills/**)",
		"Edit(//**/.claude/commands/**)", "Edit(//**/.claude/agents/**)", "Edit(//**/.claude/dev-mods/**)",
		"Edit(//elsewhere/claude/settings*.json)", "Edit(//elsewhere/claude/hooks/**)", "Edit(//elsewhere/claude/skills/**)",
		"Edit(//elsewhere/claude/commands/**)", "Edit(//elsewhere/claude/agents/**)", "Edit(//elsewhere/claude/dev-mods/**)",
	}
	if !slices.Equal(got.Permissions.Deny, want) {
		t.Errorf("deny = %q, want %q", got.Permissions.Deny, want)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if deny, err := claudeDenyRules(); err != nil || !slices.Equal(deny, want[:10]) {
		t.Errorf("without CLAUDE_CONFIG_DIR, deny = %q, %v, want %q", deny, err, want[:10])
	}

	// Serialized keys must match Claude Code's schema exactly.
	for _, key := range []string{`"sandbox"`, `"enabled"`, `"failIfUnavailable"`,
		`"allowUnsandboxedCommands"`, `"httpProxyPort"`, `"socksProxyPort"`, `"allowedDomains"`,
		`"permissions"`, `"deny"`,
		// Written even though false: it overrides a person's own true.
		`"disabled": false`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("settings JSON missing key %s", key)
		}
	}

	if filepath.Dir(path) != filepath.Join(os.Getenv("HOME"), ".onecli") {
		t.Errorf("settings written outside ~/.onecli: %s", path)
	}
}

func TestEnforceAgentArgs(t *testing.T) {
	for _, tc := range []struct{ args, want []string }{
		{[]string{"claude"}, []string{"claude", "--settings", "S"}},
		{[]string{"claude", "-p", "hi"}, []string{"claude", "-p", "hi", "--settings", "S"}},
		// The last --settings is the one Claude Code reads.
		{[]string{"claude", "--settings", "mine"}, []string{"claude", "--settings", "mine", "--settings", "S"}},
		// After a "--" it would be part of the prompt.
		{[]string{"claude", "-p", "--", "hi", "--"}, []string{"claude", "-p", "--settings", "S", "--", "hi", "--"}},
	} {
		given := slices.Clone(tc.args)
		if got := enforceAgentArgs(tc.args, "S"); !slices.Equal(got, tc.want) {
			t.Errorf("enforceAgentArgs(%q) = %q, want %q", given, got, tc.want)
		}
		if !slices.Equal(tc.args, given) {
			t.Errorf("the person's argv changed: %q, was %q", tc.args, given)
		}
	}
}

// ── spawnEnforceForwarder validation ────────────────────────────────────

func TestSpawnEnforceForwarderRejectsBadProxyURL(t *testing.T) {
	if _, err := spawnEnforceForwarder("", ""); err == nil {
		t.Error("empty proxy URL must fail")
	}
	if _, err := spawnEnforceForwarder("http://no-creds.example.com:1", ""); err == nil {
		t.Error("credentialless proxy URL must fail")
	}
}
