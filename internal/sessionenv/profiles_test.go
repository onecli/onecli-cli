//go:build unix

package sessionenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// profileHome is a home folder with these files, a login shell and no
// ONECLI_PROFILE: where ProfilePaths chooses by the shells that are here.
func profileHome(t *testing.T, shell string, files ...string) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root gets /etc/profile.d/onecli.sh, not a home's files")
	}
	home := t.TempDir()
	testhome.Set(t, home)
	t.Setenv("SHELL", shell)
	t.Setenv("ZDOTDIR", "")
	t.Setenv(ProfileVar, "")
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte("# mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestProfilePathsAreTheFilesLoginShellsReadHere(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shell string
		files []string
		want  []string
	}{
		{"sh, or bash with no file of its own", "/bin/bash", nil, []string{".profile"}},
		{"zsh is the login shell", "/bin/zsh", nil, []string{".profile", ".zprofile"}},
		{"zsh is used here, another shell logs in", "/bin/bash", []string{".zprofile"}, []string{".profile", ".zprofile"}},
		{"bash has its own profile", "/bin/bash", []string{".bash_profile"}, []string{".profile", ".bash_profile"}},
		{"bash reads only the first of its two", "/bin/bash", []string{".bash_profile", ".bash_login"}, []string{".profile", ".bash_profile"}},
		{"bash has only .bash_login", "/bin/sh", []string{".bash_login"}, []string{".profile", ".bash_login"}},
		{"zsh logs in and bash has its own", "/opt/homebrew/bin/zsh", []string{".bash_profile"}, []string{".profile", ".bash_profile", ".zprofile"}},
		{"a shell that cannot read agent.env", "/usr/bin/fish", nil, []string{".profile"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := profileHome(t, tc.shell, tc.files...)
			got, err := ProfilePaths()
			if err != nil {
				t.Fatal(err)
			}
			want := make([]string, len(tc.want))
			for i, name := range tc.want {
				want[i] = filepath.Join(home, name)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("paths = %v, want %v", got, want)
			}
			// Every file it names is one of those a disconnect clears.
			every, err := EveryProfilePath()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range got {
				if !slices.Contains(every, p) {
					t.Fatalf("%s gets the line and is not cleared: %v", p, every)
				}
			}
		})
	}
}

func TestProfilePathsFollowZDOTDIR(t *testing.T) {
	home := profileHome(t, "/bin/zsh")
	zdot := filepath.Join(home, "zsh")
	t.Setenv("ZDOTDIR", zdot)
	got, err := ProfilePaths()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{filepath.Join(home, ".profile"), filepath.Join(zdot, ".zprofile")}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	// A line added before ZDOTDIR was set may be in the home's own file.
	every, err := EveryProfilePath()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(zdot, ".zprofile"), filepath.Join(home, ".zprofile")} {
		if !slices.Contains(every, p) {
			t.Fatalf("%s is not cleared: %v", p, every)
		}
	}
}

func TestONECLIPROFILEIsTheOnlyFile(t *testing.T) {
	home := profileHome(t, "/bin/zsh", ".bash_profile", ".zprofile")
	mine := filepath.Join(home, "my-profile")
	t.Setenv(ProfileVar, mine)
	for name, paths := range map[string]func() ([]string, error){"ProfilePaths": ProfilePaths, "EveryProfilePath": EveryProfilePath} {
		got, err := paths()
		if err != nil || !reflect.DeepEqual(got, []string{mine}) {
			t.Fatalf("%s = %v, %v", name, got, err)
		}
	}
}

// The point of it all: after the line is added, a new login shell of each
// shell installed here has what agent.env sets, and bash's own files are
// never made.
func TestANewLoginShellReadsAgentEnv(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shell string // the shell started
		files []string
	}{
		{"bash", "bash", nil},
		{"bash with its own profile", "bash", []string{".bash_profile"}},
		{"bash with .bash_login", "bash", []string{".bash_login"}},
		{"zsh", "zsh", nil},
		{"zsh with its own profile", "zsh", []string{".zprofile"}},
		{"sh", "sh", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skip(tc.shell + " is not installed")
			}
			home := profileHome(t, bin, tc.files...)
			env := filepath.Join(home, "agent.env")
			if err := os.WriteFile(env, []byte("export ONECLI_TEST_MARK='read'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			paths, err := ProfilePaths()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range paths {
				if _, err := EnsureProfileLine(p, env); err != nil {
					t.Fatal(err)
				}
			}
			out, err := loginShell(bin, home).Output()
			if err != nil || string(out) != "read" {
				t.Fatalf("a new %s login shell: %q, %v; the line went to %v", tc.shell, out, err, paths)
			}
			for _, name := range bashLoginFiles {
				if _, err := os.Stat(filepath.Join(home, name)); err == nil && !slices.Contains(tc.files, name) {
					t.Fatalf("%s was made: bash would stop reading ~/.profile", name)
				}
			}
			// Taking the line out leaves every file as it was, or empty.
			every, err := EveryProfilePath()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range every {
				if _, err := RemoveProfileLine(p, env); err != nil {
					t.Fatal(err)
				}
				if data, _ := os.ReadFile(p); strings.Contains(string(data), env) {
					t.Fatalf("%s still reads agent.env: %q", p, data)
				}
			}
			out, err = loginShell(bin, home).Output()
			if err != nil || string(out) != "" {
				t.Fatalf("a new %s login shell after the line is gone: %q, %v", tc.shell, out, err)
			}
		})
	}
}

// loginShell is a new login shell of bin in home that prints what
// agent.env set, with nothing of this test's own environment but PATH.
func loginShell(bin, home string) *exec.Cmd {
	cmd := exec.Command(bin, "-l", "-c", `printf %s "$ONECLI_TEST_MARK"`)
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	return cmd
}
