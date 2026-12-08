package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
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
