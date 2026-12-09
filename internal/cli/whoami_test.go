package cli

import (
	"strings"
	"testing"
)

func TestWhoami(t *testing.T) {
	h := ownerHarness(t)
	h.ok("whoami")
	got := h.object()
	if got["email"] != "ada@example.com" || got["organization"].(map[string]any)["role"] != "owner" || got["api"] != h.api.srv.URL {
		t.Fatalf("whoami = %v", got)
	}
	h.terminal().ok("whoami")
	if !strings.Contains(h.stdout.String(), "ada@example.com") || !strings.Contains(h.stdout.String(), "Acme") {
		t.Fatalf("detail = %s", h.stdout)
	}
	h.outTTY = false
	h.ok("whoami", "--fields", "email")
	if h.stdout.String() != `{"email":"ada@example.com"}`+"\n" {
		t.Fatalf("fields = %s", h.stdout)
	}
}
