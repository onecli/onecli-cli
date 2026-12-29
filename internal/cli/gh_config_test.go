package cli

import (
	"os"
	"path/filepath"
	"slices"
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

// connect gives gh a login folder of its own. disconnect leaves it, as it
// leaves the certificates: a shell still open names it, and without it gh
// would go on to the person's own login in the system's keyring. The person's
// own folder is never touched, also with agent.env in ~/.config, where a
// folder named gh would be theirs.
func TestConnectGivesGHAFolderOfItsOwnAndDisconnectLeavesIt(t *testing.T) {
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
		holdsPlaceholder := func(after string) {
			t.Helper()
			hosts, err := os.ReadFile(filepath.Join(folder, "hosts.yml"))
			if err != nil || !strings.Contains(string(hosts), sessionenv.GHTokenPlaceholder) {
				t.Fatalf("gh's login after %s = %q, %v", after, hosts, err)
			}
			unchanged()
		}

		h.ok("connect", "--from-env", "--dry-run")
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("a dry run made the folder: %v", err)
		}
		h.ok("connect", "--from-env")
		holdsPlaceholder("connect")
		envPath := filepath.Join(dir, sessionenv.FileName)
		if env, err := os.ReadFile(envPath); err != nil || !strings.Contains(string(env), folder) {
			t.Errorf("agent.env does not name %s: %v", folder, err)
		}

		h.ok("disconnect", "--local-only")
		if _, err := os.Stat(envPath); !os.IsNotExist(err) {
			t.Errorf("disconnect left agent.env: %v", err)
		}
		holdsPlaceholder("disconnect")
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
	if warning, _ := got["gh_warning"].(string); got["connected"] != true || !strings.HasSuffix(warning, ghConfigFallback) {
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

// jcode, started by run, finds no value in GH_TOKEN to take for a GitHub
// Copilot login, and gh its placeholder in a folder of its own. With a
// GITHUB_TOKEN of the shell, or no folder, gh keeps it in GH_TOKEN. So it does
// for every other agent. A dry run names what the run would set.
func TestRunMovesGHsPlaceholderOutOfGHTokenForJcodeAlone(t *testing.T) {
	for _, tc := range []struct {
		name        string
		agent       string
		githubToken string
		blocked     bool
		inFolder    bool
	}{
		{name: "jcode", agent: "jcode", inFolder: true},
		{name: "jcode and a GITHUB_TOKEN of the shell", agent: "jcode", githubToken: "ghp_shell"},
		{name: "jcode and a folder that cannot be made", agent: "jcode", blocked: true},
		{name: "another agent", agent: "claude"},
		{name: "a command run does not know", agent: "some-agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := jcodeSession(t)
			t.Setenv(sessionenv.GHTokenVar, "ghp_shell")
			t.Setenv(sessionenv.GHConfigDirVar, "")
			t.Setenv(sessionenv.GitHubTokenVar, tc.githubToken)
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
			env := runAs(t, h, tc.agent)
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
			if warned := strings.Contains(h.stderr.String(), ghConfigFallback); warned != tc.blocked {
				t.Errorf("warned = %v, want %v: %s", warned, tc.blocked, h.stderr.String())
			}
			unchanged()

			if tc.blocked {
				return // a dry run writes nothing, so it cannot know
			}
			names, _ := runDryRun(t, h, "--", tc.agent)["env_injected"].([]any)
			if named := slices.Contains(names, any(sessionenv.GHConfigDirVar)); named != tc.inFolder {
				t.Errorf("a dry run names GH_CONFIG_DIR = %v, want %v", named, tc.inFolder)
			}
		})
	}
}
