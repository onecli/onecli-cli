package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestSessionVaultResolutionOrder(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) []string // returns extra args
		want  string
	}{
		{"only vault", func(*testing.T) []string { return nil }, "vlt_1"},
		{"config default", func(t *testing.T) []string {
			if err := config.SetConfigValue("vault", "production"); err != nil {
				t.Fatal(err)
			}
			return nil
		}, "vlt_2"},
		{"project file beats config", func(t *testing.T) []string {
			_ = config.SetConfigValue("vault", "team")
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"Production"}`)
			sub := filepath.Join(wd, "a", "b")
			_ = os.MkdirAll(sub, 0o755)
			t.Chdir(sub)
			return nil
		}, "vlt_2"},
		{"env beats project file", func(t *testing.T) []string {
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"team"}`)
			t.Setenv(vaultEnvVar, "vlt_2")
			return nil
		}, "vlt_2"},
		{"flag beats env", func(t *testing.T) []string {
			t.Setenv(vaultEnvVar, "vlt_2")
			return []string{"--vault", "Team"}
		}, "vlt_1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vaults := sessionVaults
			if tc.name == "only vault" {
				vaults = sessionVaults[:1]
			}
			h, s := sessionHarness(t, vaults)
			args := append([]string{"services"}, tc.setup(t)...)
			h.ok(args...)
			if got := s.vaults(); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("started on %v, want [%s]", got, tc.want)
			}
			if !strings.Contains(h.stderr.String(), "Using vault ") {
				t.Fatalf("stderr %q does not say the vault", h.stderr)
			}
			if strings.Contains(h.stdout.String(), "Using vault") {
				t.Fatal("the vault note went to stdout")
			}
			// A choice the person did not type, made by a file in a folder
			// they stand in, is said with the file and its folder. Any
			// other choice is not.
			fromFile := tc.name == "project file beats config"
			if strings.Contains(h.stderr.String(), ", named by .onecli.json in ") != fromFile {
				t.Fatalf("stderr %q, named by a folder's file: %v", h.stderr, fromFile)
			}
			if fromFile && (strings.Contains(h.stderr.String(), filepath.Join("a", "b")) || !strings.Contains(h.stderr.String(), "Using vault Production, named by .onecli.json in "+filepath.VolumeName(os.TempDir())+string(filepath.Separator))) {
				t.Fatalf("stderr %q does not name the folder the file is in", h.stderr)
			}
		})
	}
}

func TestSessionSeveralVaultsWithNoOneToAskIsAConflict(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "services")
	if !strings.Contains(e.Error, "Team (vlt_1)") || !strings.Contains(e.Action, "onecli vaults use") {
		t.Fatalf("error %+v", e)
	}
	if s.count() != 0 {
		t.Fatal("a session started with no vault chosen")
	}
}

func TestSessionPickerAtATerminal(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.terminal().in = "2\n"
	h.ok("services")
	if got := s.vaults(); len(got) != 1 || got[0] != "vlt_2" {
		t.Fatalf("started on %v", got)
	}
	if !strings.Contains(h.stderr.String(), "onecli vaults use production --here") {
		t.Fatalf("no tip: %q", h.stderr)
	}
}

// A vault named by its name or slug is found in the list, with no request
// for it by id that would fail (and be audited) first. A slug wins over a
// name another vault has.
func TestVaultResolutionMakesNoFailingRequest(t *testing.T) {
	vaults := []api.Vault{
		{ID: "vlt_1", Name: "team", Slug: new("mine")},
		{ID: "vlt_2", Name: "Team", Slug: new("team")},
	}
	for ref, want := range map[string]string{"Team": "vlt_2", "team": "vlt_2", "vlt_1": "vlt_1"} {
		t.Run(ref, func(t *testing.T) {
			h, s := sessionHarness(t, vaults)
			h.ok("services", "--vault", ref)
			if got := s.vaults(); len(got) != 1 || got[0] != want {
				t.Fatalf("started on %v, want [%s]", got, want)
			}
			for _, c := range h.api.allCalls() {
				// The read of the vault's services is not one for the vault.
				if c.Method == "GET" && strings.HasPrefix(c.Path, "/v2/vaults/") && !strings.HasSuffix(c.Path, "/services") {
					t.Fatalf("asked for a vault by id: %s", c.Path)
				}
			}
		})
	}
}
