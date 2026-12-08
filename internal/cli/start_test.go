package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// startHarness is an owner harness in an empty folder, so no .onecli.json
// above the test's own folder names a vault.
func startHarness(t *testing.T) *harness {
	t.Helper()
	h := ownerHarness(t)
	t.Chdir(t.TempDir())
	return h
}

// startedOn is the vault the one session the run started is on.
func startedOn(t *testing.T, h *harness) string {
	t.Helper()
	calls := h.api.callsTo("POST /v2/agent-sessions")
	if len(calls) != 1 {
		t.Fatalf("%d sessions started, want 1", len(calls))
	}
	id, _ := calls[0].Body["vaultId"].(string)
	return id
}

// start is sessions create on the vault the person uses: the same choice,
// nearest first, as run and exec, said on stderr.
func TestStartUsesTheVaultYouUse(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) []string // returns extra args
		want  string
		says  string
	}{
		{"config default", func(t *testing.T) []string {
			if err := config.SetConfigValue("vault", "production"); err != nil {
				t.Fatal(err)
			}
			return nil
		}, "vlt_2", "Using vault Production"},
		{"project file beats config", func(t *testing.T) []string {
			_ = config.SetConfigValue("vault", "team")
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"Production"}`)
			return nil
		}, "vlt_2", "Using vault Production, named by .onecli.json in "},
		{"env beats project file", func(t *testing.T) []string {
			wd, _ := os.Getwd()
			writeFile(t, filepath.Join(wd, projectFileName), `{"vault":"Production"}`)
			t.Setenv(vaultEnvVar, "team")
			return nil
		}, "vlt_1", "Using vault Team"},
		{"flag beats env", func(t *testing.T) []string {
			t.Setenv(vaultEnvVar, "team")
			return []string{"--vault", "Production"}
		}, "vlt_2", "Using vault Production"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := startHarness(t)
			h.ok(append([]string{"start", "--services", "all"}, tc.setup(t)...)...)
			if got := startedOn(t, h); got != tc.want {
				t.Fatalf("started on %s, want %s", got, tc.want)
			}
			if !strings.Contains(h.stderr.String(), tc.says) {
				t.Fatalf("stderr %q does not say %q", h.stderr, tc.says)
			}
			got := h.object()
			if got["token"] != sessionCanary || got["id"] != "ses_new" || got["api"] != h.api.srv.URL {
				t.Fatalf("started = %v", got)
			}
			if strings.Count(h.stdout.String(), sessionCanary) != 1 || strings.Contains(h.stderr.String(), sessionCanary) {
				t.Fatal("the token is not printed exactly once, on stdout")
			}
		})
	}
}

func TestStartOnTheOnlyVault(t *testing.T) {
	h := startHarness(t)
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) { page(w, fixVaults[1:2]) })
	h.ok("start", "--services", "all")
	if got := startedOn(t, h); got != "vlt_2" {
		t.Fatalf("started on %s", got)
	}
	if !strings.Contains(h.stderr.String(), "Using vault Production") {
		t.Fatalf("stderr %q", h.stderr)
	}
}

// With several vaults and nobody named one, a person at a terminal picks;
// anyone else gets a CONFLICT that lists them, and nothing starts.
func TestStartWithSeveralVaults(t *testing.T) {
	t.Run("nobody to ask", func(t *testing.T) {
		h := startHarness(t)
		e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "start", "--services", "all")
		if !strings.Contains(e.Error, "Team (vlt_1)") || !strings.Contains(e.Action, "onecli vaults use") {
			t.Fatalf("error %+v", e)
		}
		if n := len(h.api.writes()); n != 0 {
			t.Fatalf("%d writes with no vault chosen", n)
		}
	})
	t.Run("a person picks", func(t *testing.T) {
		h := startHarness(t)
		h.terminal().in = "2\n"
		h.ok("start", "--services", "all")
		if got := startedOn(t, h); got != "vlt_2" {
			t.Fatalf("started on %s", got)
		}
	})
}

// A person reads the token once with the next steps: the CLI's connect,
// the variables, and the setup command for a place with no onecli. The
// same words follow sessions create.
func TestStartedSessionSaysWhatToRunThere(t *testing.T) {
	for _, args := range [][]string{
		{"start", "--services", "all"},
		{"sessions", "create", "--vault", "Team", "--services", "all"},
	} {
		t.Run(args[0], func(t *testing.T) {
			h := startHarness(t).terminal()
			t.Setenv(vaultEnvVar, "team")
			h.ok(args...)
			out := h.stdout.String()
			for _, want := range []string{
				"onecli connect --token -",
				sessionenv.TokenVar + "=<token>",
				"With no onecli there, set both in its environment, then run this there once:",
				sessionenv.SetupCommand,
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("stdout lacks %q:\n%s", want, out)
				}
			}
			if strings.Count(out, sessionCanary) != 1 {
				t.Fatalf("the token is not printed exactly once:\n%s", out)
			}
		})
	}
}

func TestStartRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
		exit int
	}{
		{"no services", nil, exitcode.CodeUsage, exitcode.Error},
		{"an empty vault", []string{"--vault", "", "--services", "all"}, exitcode.CodeValidation, exitcode.Error},
		{"a vault that is not there", []string{"--vault", "Nope", "--services", "all"}, exitcode.CodeNotFound, exitcode.NotFound},
		{"a service the vault lacks", []string{"--vault", "Team", "--services", "gmail"}, exitcode.CodeNotFound, exitcode.NotFound},
		{"too long", []string{"--vault", "Team", "--services", "all", "--for", "91d"}, exitcode.CodeValidation, exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := startHarness(t)
			h.fails(tc.code, tc.exit, append([]string{"start"}, tc.args...)...)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes before the refusal", n)
			}
		})
	}
	t.Run("a dry run starts nothing and shows the body", func(t *testing.T) {
		h := startHarness(t)
		t.Setenv(vaultEnvVar, "production")
		h.ok("start", "--services", "all", "--for", "2h", "--dry-run")
		body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
		if body["vaultId"] != "vlt_2" || body["services"] != api.AllServices || body["expiresIn"] != 7200.0 {
			t.Fatalf("dry run = %s", h.stdout)
		}
		if n := len(h.api.writes()); n != 0 {
			t.Fatalf("a dry run made %d writes", n)
		}
	})
}
