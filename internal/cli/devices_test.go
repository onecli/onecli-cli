package cli

import (
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// devices list shows the person's devices, and marks the one the command
// runs on.
func TestDevicesList(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.deviceKey = "", testDeviceKey
	h.ok("devices", "list")
	l := h.list()
	if len(l) != len(fixDevices) || l[0]["id"] != "dev_1" || l[0]["current"] != true || l[0]["manages"] != true ||
		l[1]["current"] != false || l[1]["manages"] != false || l[2]["status"] != "signed_out" || l[2]["manages"] != nil {
		t.Fatalf("devices = %v", l)
	}
	if c := h.api.callsTo("GET /v2/me/devices"); len(c) != 1 || c[0].Auth != "Bearer "+testDeviceKey {
		t.Fatalf("calls = %+v", c)
	}
	h.terminal().ok("devices", "list")
	for _, want := range []string{"ada-mbp", "THIS DEVICE", "signed_out"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Fatalf("table lacks %q:\n%s", want, h.stdout)
		}
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	h.mustNotContain(testDeviceKey)
}

// A <device> is its id or its exact name, never a guess: a name two
// devices share is a CONFLICT, and a name that differs in case is offered.
func TestDevicesNamesADeviceExactly(t *testing.T) {
	h := ownerHarness(t)
	h.ok("devices", "rename", "dev_2", "phone")
	h.ok("devices", "rename", "ada-phone", "phone")
	c := h.api.callsTo("PATCH /v2/me/devices/dev_2")
	if len(c) != 2 || c[1].Body["name"] != "phone" || len(c[1].Body) != 1 {
		t.Fatalf("renames = %+v", c)
	}
	if got := h.object(); got["name"] != "phone" || got["id"] != "dev_2" {
		t.Fatalf("renamed = %v", got)
	}
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "devices", "rename", "twin", "x")
	if !strings.Contains(e.Error, "dev_4") || !strings.Contains(e.Error, "dev_5") || !strings.Contains(e.Action, "by its id") {
		t.Fatalf("shared name = %+v", e)
	}
	e = h.fails(exitcode.CodeNotFound, exitcode.NotFound, "devices", "rename", "ADA-PHONE", "x")
	if !strings.Contains(e.Action, `did you mean "ada-phone"`) {
		t.Fatalf("case = %+v", e)
	}
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "devices", "sign-out", "nope", "--yes")
	h.fails(exitcode.CodeValidation, exitcode.Error, "devices", "rename", "dev_2", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "devices", "rename", "dev_2", strings.Repeat("n", 65))
	h.fails(exitcode.CodeUsage, exitcode.Error, "devices", "rename", "dev_2")
	if w := h.api.callsTo("PATCH /v2/me/devices/dev_4"); len(w) != 0 {
		t.Fatalf("a guess was renamed: %+v", w)
	}
}

// sign-out asks first, takes --yes and --dry-run, and signs the device
// out by its id.
func TestDevicesSignOut(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "devices", "sign-out", "old-laptop")
	if !strings.Contains(e.Action, "--yes") {
		t.Fatalf("error = %+v", e)
	}
	h.ok("devices", "sign-out", "old-laptop", "--dry-run")
	if got := h.object(); got["dry_run"] != true {
		t.Fatalf("dry run = %v", got)
	}
	if c := h.api.callsTo("DELETE /v2/me/devices/dev_3"); len(c) != 0 {
		t.Fatalf("signed out without a yes: %+v", c)
	}
	h.ok("devices", "sign-out", "old-laptop", "--yes")
	if got := h.object(); got["id"] != "dev_3" || got["signed_out"] != true || len(h.api.callsTo("DELETE /v2/me/devices/dev_3")) != 1 {
		t.Fatalf("signed out = %v", got)
	}
	// A person is asked by name, and told what goes with it.
	h.terminal().in = "n\n"
	h.run("devices", "sign-out", "dev_3")
	if q := h.stderr.String(); !strings.Contains(q, `"old-laptop" (dev_3)`) || !strings.Contains(q, "agent sessions end") {
		t.Fatalf("question = %q", q)
	}
}

// A use-only device key starts agent sessions only: a call that manages
// gets the server's 403 key_permission, said in plain words.
func TestAUseOnlyDeviceManagesNothing(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.deviceKey = "", testUseOnlyDeviceKey
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "devices", "rename", "dev_2", "x")
	if e.Error != "this device only starts agent sessions: it signed in with --use-only" ||
		e.Action != "run 'onecli login' without --use-only" {
		t.Fatalf("error = %+v", e)
	}
	// It still reads.
	h.ok("devices", "list")
	h.mustNotContain(testUseOnlyDeviceKey)
}

// Which key a command uses: managing takes the API key, else the device
// key; starting a session the auth key, else the device key, else the API
// key; reading as managing, then the auth key.
func TestWhichKeyACommandUses(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		apiKey, authKey, devKey string
		owner, starter, reader  string
	}{
		{name: "a device key alone", devKey: testDeviceKey, owner: testDeviceKey, starter: testDeviceKey, reader: testDeviceKey},
		{name: "an API key and an auth key", apiKey: testKey, authKey: testAuthKey, owner: testKey, starter: testAuthKey, reader: testKey},
		{name: "an auth key alone", authKey: testAuthKey, starter: testAuthKey, reader: testAuthKey},
		{name: "an API key alone", apiKey: testKey, owner: testKey, starter: testKey, reader: testKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey, h.deviceKey = tc.apiKey, tc.authKey, tc.devKey
			f := h.factory()
			if key, err := f.ownerKey(); key != tc.owner || (tc.owner == "") != (err != nil) {
				t.Errorf("owner = %q, %v", key, err)
			}
			if key, _ := f.starterKey(); key != tc.starter {
				t.Errorf("starter = %q", key)
			}
			client, err := f.readerClient()
			if err != nil || client == nil {
				t.Fatalf("reader: %v", err)
			}
			h.ok("vaults", "list")
			if c := h.api.callsTo("GET /v2/vaults"); len(c) == 0 || c[len(c)-1].Auth != "Bearer "+tc.reader {
				t.Errorf("read with %+v", c)
			}
		})
	}
}

// Removed commands are unknown, never aliased: an old script fails loudly.
func TestRemovedCommandsAreUnknown(t *testing.T) {
	for _, args := range [][]string{{"identities", "list", "--vault", "Team"}, {"identities"}, {"identities", "--help"}, {"identities", "list", "--help"},
		{"request", "github"}, {"request", "--help"}, {"requests", "list"}, {"requests", "--help"},
		{"completion", "bash"}, {"completion"}, {"completion", "--help"},
		{"attach"}, {"attach", "claude"}, {"attach", "--help"},
		{"demo"}, {"demo", "start"}, {"demo", "--help"}} {
		h := ownerHarness(t)
		e := h.fails(exitcode.CodeUsage, exitcode.Error, args...)
		if !strings.Contains(e.Error, "unknown") {
			t.Fatalf("%v: %+v", args, e)
		}
		if len(h.api.allCalls()) != 0 {
			t.Fatalf("%v called the API", args)
		}
	}
}
