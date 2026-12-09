package cli

import (
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestKeysShowNoKey(t *testing.T) {
	h := ownerHarness(t)
	h.ok("keys", "list")
	if l := h.list(); len(l) != 1 || l[0]["name"] != "CLI" || l[0]["created_via"] != "cli_login" {
		t.Fatalf("keys = %v", l)
	}
	h.ok("keys", "get", "key_1")
	h.mustNotContain("oc_key_")
	// No command makes a key: the dashboard does.
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "keys", "create")
	if !strings.Contains(e.Action, "dashboard") && !strings.Contains(e.Action, "keys --help") {
		t.Fatalf("action = %q", e.Action)
	}
}

// Revoking an API key leaves the auth keys it made on, unless told. The
// answer counts them either way, and a person is told how to revoke the
// ones left.
func TestKeysRevokeCountsTheAuthKeysTheKeyMade(t *testing.T) {
	h := ownerHarness(t)
	h.ok("keys", "list")
	if l := h.list(); l[0]["auth_key_count"] != 2.0 {
		t.Fatalf("keys = %v", l)
	}
	h.ok("keys", "revoke", "key_1", "--yes")
	if c := h.api.callsTo("DELETE /v2/keys/key_1"); len(c) != 1 || c[0].Query != "" {
		t.Fatalf("calls = %+v", c)
	}
	if got := h.object(); got["deleted"] != true || got["auth_keys_left_on"] != 2.0 || got["auth_keys_revoked"] != 0.0 {
		t.Fatalf("revoke = %s", h.stdout)
	}
	h.ok("keys", "revoke", "key_1", "--revoke-auth-keys", "--yes")
	if c := h.api.callsTo("DELETE /v2/keys/key_1"); len(c) != 2 || c[1].Query != "revokeAuthKeys=true" {
		t.Fatalf("calls = %+v", c)
	}
	if got := h.object(); got["auth_keys_left_on"] != 0.0 || got["auth_keys_revoked"] != 2.0 {
		t.Fatalf("revoke = %s", h.stdout)
	}
	h.ok("keys", "revoke", "key_1", "--revoke-auth-keys", "--dry-run")
	if payload, _ := h.object()["payload"].(map[string]any); payload["path"] != "/v2/keys/key_1?revokeAuthKeys=true" {
		t.Fatalf("dry run = %s", h.stdout)
	}
	if len(h.api.callsTo("DELETE /v2/keys/key_1")) != 2 {
		t.Fatal("a dry run revoked")
	}
	h.terminal().ok("keys", "revoke", "key_1", "--yes")
	if out := h.stdout.String(); !strings.Contains(out, "The 2 auth keys it made are left on") || !strings.Contains(out, "onecli identities keys revoke <identity> <key>") {
		t.Fatalf("text = %s", out)
	}
	h.ok("keys", "revoke", "key_1", "--revoke-auth-keys", "--yes")
	if out := h.stdout.String(); !strings.Contains(out, "The 2 auth keys it made are revoked too") {
		t.Fatalf("text = %s", out)
	}
}

// --identity keeps the sessions one identity started.
func TestSessionsListByIdentity(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "list", "--identity", "idn_1")
	if c := h.api.callsTo("GET /v2/agent-sessions"); len(c) != 1 || !strings.Contains(c[0].Query, "identity=idn_1") {
		t.Fatalf("calls = %+v", c)
	}
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "list", "--identity", "not an id")
	if !strings.Contains(e.Error, "--identity") {
		t.Fatalf("error = %q", e.Error)
	}
}
