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
