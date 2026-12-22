package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/localproxy"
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
	t.Setenv("HOME", t.TempDir())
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

	// Each hidden folder is denied twice: to Bash by the sandbox, and to
	// Claude Code's own tools by a permission rule.
	for _, folder := range []string{"~/.ssh", "~/.aws", "~/.onecli/credentials", "~/.onecli/credentials-dev"} {
		if !slices.Contains(got.Sandbox.Filesystem.DenyRead, folder) {
			t.Errorf("Bash may read %s: denyRead = %v", folder, got.Sandbox.Filesystem.DenyRead)
		}
		if rule := "Read(" + folder + "/**)"; !slices.Contains(got.Permissions.Deny, rule) {
			t.Errorf("the Read tool may read %s: deny = %v", folder, got.Permissions.Deny)
		}
	}

	// Serialized keys must match Claude Code's schema exactly.
	for _, key := range []string{`"sandbox"`, `"enabled"`, `"failIfUnavailable"`,
		`"allowUnsandboxedCommands"`, `"httpProxyPort"`, `"allowedDomains"`,
		`"filesystem"`, `"denyRead"`, `"permissions"`, `"deny"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("settings JSON missing key %s", key)
		}
	}

	if filepath.Dir(path) != filepath.Join(os.Getenv("HOME"), ".onecli") {
		t.Errorf("settings written outside ~/.onecli: %s", path)
	}
}

func TestEnforceAgentArgs(t *testing.T) {
	args := enforceAgentArgs("/home/u/.onecli/enforce-sandbox-settings.json")
	if len(args) != 2 || args[0] != "--settings" {
		t.Errorf("args = %v", args)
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
