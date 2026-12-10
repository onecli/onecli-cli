package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestWhoami(t *testing.T) {
	h := ownerHarness(t)
	h.ok("whoami")
	got := h.object()
	if got["email"] != "ada@example.com" || got["organization"].(map[string]any)["role"] != "owner" || got["api"] != h.api.srv.URL ||
		got["identity"] != nil {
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

// A browser sign-in holds one device key: whoami shows the person
// (GET /v2/me) and the device (GET /v2/identity), both asked with it.
func TestWhoamiWithADeviceKey(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.deviceKey = "", testDeviceKey
	h.ok("whoami")
	got := h.object()
	device, _ := got["identity"].(map[string]any)
	if got["id"] != "usr_1" || got["name"] != "Ada" || got["email"] != "ada@example.com" || device["id"] != "dev_1" || device["kind"] != "device" ||
		device["name"] != "ada-mbp" || device["expires_at"] != "2027-03-01T08:00:00Z" || device["vault_id"] != nil || got["vaults"] != nil {
		t.Fatalf("whoami = %v", got)
	}
	for _, route := range []string{"GET /v2/me", "GET /v2/identity"} {
		if c := h.api.callsTo(route); len(c) != 1 || c[0].Auth != "Bearer "+testDeviceKey {
			t.Fatalf("%s was asked with %+v", route, c)
		}
	}
	h.mustNotContain(testDeviceKey)
	h.terminal().ok("whoami")
	if out := h.stdout.String(); !strings.Contains(out, "ada@example.com") || !strings.Contains(out, "ada-mbp") || !strings.Contains(out, "Key ends") {
		t.Fatalf("detail = %s", out)
	}
}

// With an auth key alone there is no person: the machine, its
// organization, and the vaults it starts agent sessions on.
func TestWhoamiWithAnAuthKeyAlone(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testVaultAuthKey
	h.ok("whoami")
	got := h.object()
	machine, _ := got["identity"].(map[string]any)
	vaults, _ := got["vaults"].([]any)
	for _, field := range []string{"id", "email", "name"} {
		if _, there := got[field]; there {
			t.Fatalf("half a person: %q is in %v", field, got)
		}
	}
	if machine["id"] != "mch_1" || machine["vault_id"] != "vlt_1" || machine["kind"] != "machine" ||
		got["organization"].(map[string]any)["name"] != "Acme" || len(vaults) == 0 || vaults[0].(map[string]any)["name"] != "Team" {
		t.Fatalf("whoami = %v", got)
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 0 {
		t.Fatalf("a person was asked for: %+v", c)
	}
	h.mustNotContain(testVaultAuthKey)
	h.terminal().ok("whoami")
	out := h.stdout.String()
	for _, want := range []string{"ci-runner", "Machine", "Acme", "Auth key ends", "It starts agent sessions on: Team"} {
		if !strings.Contains(out, want) {
			t.Fatalf("detail lacks %q:\n%s", want, out)
		}
	}
}

// Both keys in the environment: the person, and the machine.
func TestWhoamiWithBothKeysOfTheEnvironment(t *testing.T) {
	h := ownerHarness(t)
	h.authKey = testAuthKey
	h.ok("whoami")
	got := h.object()
	machine, _ := got["identity"].(map[string]any)
	if got["email"] != "ada@example.com" || machine["id"] != "mch_2" || got["vaults"] != nil {
		t.Fatalf("whoami = %v", got)
	}
}

// A device key that no longer works says to sign in again.
func TestWhoamiWithADeadDeviceKey(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.deviceKey = "", "oc_device_gone_KEY000"
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "whoami")
	if !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("error = %+v", e)
	}
}

// What the API says to a machine has a next step a machine can take.
func TestAMachinesRefusalsSayWhatToDo(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testAuthKey
	// Paused: nothing to replace, it works again when turned on.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	})
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list")
	if e.Error != "This identity is paused." || !strings.Contains(e.Action, "onecli machines resume <machine>") ||
		strings.Contains(e.Action, "onecli login") {
		t.Fatalf("paused = %+v", e)
	}
	// A call only a person may make, which the server refused: the same
	// next step as when onecli refuses it first.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "An identity cannot do this.", map[string]string{"issue": wireIdentityNotAllowed})
	})
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list"); e.Action != actionManageAsPerson {
		t.Fatalf("not allowed = %+v", e)
	}
	// Any other 403 keeps the server's words and gets no guess.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "No.")
	})
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list"); e.Action != "" {
		t.Fatalf("plain 403 = %+v", e)
	}
}
