package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// personsGH puts a gh login of the person's own in folder and returns a
// check that it is still as it was.
func personsGH(t *testing.T, folder string) (unchanged func()) {
	t.Helper()
	const login = "github.com:\n    oauth_token: gho_personal\n"
	path := filepath.Join(folder, "hosts.yml")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(login), 0o600); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != login {
			t.Errorf("the person's own gh login = %q, %v", got, err)
		}
	}
}

// connect gives gh a login folder of its own and disconnect takes it out.
// The person's own is never touched, also with agent.env in ~/.config,
// where a folder named gh would be theirs.
func TestConnectGivesGHAFolderOfItsOwnAndDisconnectRemovesIt(t *testing.T) {
	for _, inConfig := range []bool{false, true} {
		home, dir := sessionHome(t)
		if inConfig {
			dir = filepath.Join(home, ".config")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(sessionenv.HomeVar, dir)
		}
		unchanged := personsGH(t, filepath.Join(home, ".config", "gh"))
		h := newHarness(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		folder := filepath.Join(dir, sessionenv.GHConfigDirName)

		h.ok("connect", "--from-env", "--dry-run")
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("a dry run made the folder: %v", err)
		}
		h.ok("connect", "--from-env")
		hosts, err := os.ReadFile(filepath.Join(folder, "hosts.yml"))
		if err != nil || !strings.Contains(string(hosts), sessionenv.GHTokenPlaceholder) {
			t.Fatalf("gh's login = %q, %v", hosts, err)
		}
		if env, err := os.ReadFile(filepath.Join(dir, sessionenv.FileName)); err != nil || !strings.Contains(string(env), folder) {
			t.Errorf("agent.env does not name %s: %v", folder, err)
		}
		unchanged()

		h.ok("disconnect", "--local-only", "--dry-run")
		if _, err := os.Stat(folder); err != nil {
			t.Fatalf("a dry run removed the folder: %v", err)
		}
		h.ok("disconnect", "--local-only")
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Errorf("disconnect left the folder: %v", err)
		}
		unchanged()
	}
}

// A folder that cannot be written does not lose the session connect already
// started: agent.env holds it, gh's placeholder stays in GH_TOKEN, and
// connect says so.
func TestConnectKeepsTheSessionWhenGHsFolderCannotBeWritten(t *testing.T) {
	_, dir := sessionHome(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, sessionenv.GHConfigDirName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("connect", "--from-env")
	got := h.object()
	if warning, _ := got["gh_warning"].(string); got["connected"] != true || !strings.Contains(warning, "GH_TOKEN") {
		t.Errorf("connect = %v", got)
	}
	path := filepath.Join(dir, sessionenv.FileName)
	vals, err := sessionenv.Read(path)
	if err != nil || vals[sessionenv.TokenVar] != testToken || vals[sessionenv.GHTokenVar] != sessionenv.GHTokenPlaceholder {
		t.Errorf("agent.env does not hold the session and the placeholder: %v", err)
	}
	if env, err := os.ReadFile(path); err != nil || strings.Contains(string(env), sessionenv.GHConfigDirVar) {
		t.Errorf("agent.env names a folder that is not there: %v", err)
	}
}

// An agent run starts finds no value in GH_TOKEN to take for a GitHub
// Copilot login, and gh its placeholder in a folder of its own. With a
// GITHUB_TOKEN of the shell, or no folder, gh keeps it in GH_TOKEN.
func TestRunMovesGHsPlaceholderOutOfGHToken(t *testing.T) {
	for _, tc := range []struct {
		name     string
		env      []string
		blocked  bool
		inFolder bool
	}{
		{name: "as a run builds it", inFolder: true},
		{name: "an empty GITHUB_TOKEN", env: []string{"GITHUB_TOKEN="}, inFolder: true},
		{name: "a GITHUB_TOKEN of the shell", env: []string{"GITHUB_TOKEN=ghp_shell"}},
		{name: "a folder that cannot be made", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := sessionHome(t)
			unchanged := personsGH(t, filepath.Join(home, ".config", "gh"))
			folder := filepath.Join(home, ".onecli", sessionenv.GHConfigDirName)
			if tc.blocked {
				if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(folder, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			h := newHarness(t)
			env := withGHConfig(h.factory().Printer(), append(tc.env, "GH_TOKEN="+sessionenv.GHTokenPlaceholder))
			wantToken, wantDir := sessionenv.GHTokenPlaceholder, ""
			if tc.inFolder {
				wantToken, wantDir = "", folder
			}
			if got := envLookup(env, sessionenv.GHTokenVar); got != wantToken {
				t.Errorf("GH_TOKEN = %q, want %q", got, wantToken)
			}
			if got := envLookup(env, sessionenv.GHConfigDirVar); got != wantDir {
				t.Errorf("GH_CONFIG_DIR = %q, want %q", got, wantDir)
			}
			unchanged()
		})
	}
}
