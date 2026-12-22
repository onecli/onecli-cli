package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestVaultsUse(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults)
	h.ok("vaults", "use", "Production")
	if got := config.DefaultVault(); got != "production" {
		t.Fatalf("config vault %q", got)
	}
	h.ok("vaults", "use", "vlt_1", "--here")
	wd, _ := os.Getwd()
	var p map[string]string
	data, _ := os.ReadFile(filepath.Join(wd, projectFileName))
	if json.Unmarshal(data, &p) != nil || p["vault"] != "team" {
		t.Fatalf(".onecli.json = %s", data)
	}
	h.ok("vaults", "use", "--unset", "--here")
	if _, err := os.Stat(filepath.Join(wd, projectFileName)); !os.IsNotExist(err) {
		t.Fatal(".onecli.json was left")
	}
	h.ok("vaults", "use", "--unset")
	if config.DefaultVault() != "" {
		t.Fatal("config vault was left")
	}
	h.ok("vaults", "use", "Production", "--dry-run")
	if config.DefaultVault() != "" {
		t.Fatal("a dry run saved")
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "use")
}

// The default vault is the person's. A sign-in kept in a folder of its own
// does not change it, whichever command is asked to, and is told how to
// name its vault. A project's file is still its to write.
func TestAnAppsSignInLeavesTheDefaultVaultAlone(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults)
	h.ok("vaults", "use", "Production")
	t.Setenv(config.CredentialsDirVar, filepath.Join(t.TempDir(), "my-app", "onecli"))
	calls := len(h.api.allCalls())
	for _, args := range [][]string{
		{"vaults", "use", "Team"}, {"vaults", "use", "Team", "--dry-run"}, {"vaults", "use", "--unset"}, {"config", "set", "vault", "team"},
	} {
		e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		if !strings.Contains(e.Error, config.CredentialsDirVar) || !strings.Contains(e.Action, vaultEnvVar) || !strings.Contains(e.Action, "--here") {
			t.Errorf("%v: error = %+v", args, e)
		}
	}
	if n := len(h.api.allCalls()); n != calls {
		t.Errorf("a refused command made %d calls", n-calls)
	}

	// With none named and several to pick from, the next step is one that
	// works here.
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "create", "--services", "all")
	if !strings.Contains(e.Action, "ONECLI_VAULT=<vault>") || !strings.Contains(e.Action, "'onecli vaults use <vault> --here'") {
		t.Errorf("action = %q", e.Action)
	}
	h.ok("vaults", "use", "Team", "--here")
	h.ok("config", "set", "browser", "off")

	t.Setenv(config.CredentialsDirVar, "")
	if got := config.DefaultVault(); got != "production" {
		t.Fatalf("the person's default vault is now %q", got)
	}
}
