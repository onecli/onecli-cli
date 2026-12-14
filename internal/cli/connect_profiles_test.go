//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// zsh does not read ~/.profile, and bash skips it when it has a profile of
// its own. connect adds the line to each file a login shell reads here,
// names them all, and disconnect takes the line out of every one.
func TestConnectReachesZshAndBashAndDisconnectClearsThem(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root gets /etc/profile.d/onecli.sh, not a home's files")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	t.Setenv(sessionenv.ProfileVar, "")
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	bashProfile := filepath.Join(home, ".bash_profile")
	if err := os.WriteFile(bashProfile, []byte("export MINE=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("connect", "--from-env")

	want := []string{filepath.Join(home, ".profile"), bashProfile, filepath.Join(home, ".zprofile")}
	res := h.object()
	var got []string
	for _, p := range res["profiles"].([]any) {
		got = append(got, p.(string))
	}
	if !slices.Equal(got, want) || res["profile"] != want[0] {
		t.Fatalf("profile = %v, profiles = %v, want %v", res["profile"], got, want)
	}
	line := sessionenv.ProfileLine(filepath.Join(dir, sessionenv.FileName))
	for _, p := range want {
		if data, _ := os.ReadFile(p); !strings.Contains(string(data), line) {
			t.Fatalf("%s does not read agent.env: %q", p, data)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".bash_login")); err == nil {
		t.Fatal("made a bash file that was not here")
	}

	h.ok("disconnect", "--local-only")
	if h.object()["profile_updated"] != true {
		t.Fatalf("disconnect = %s", h.stdout)
	}
	for _, p := range want {
		if data, _ := os.ReadFile(p); strings.Contains(string(data), line) {
			t.Fatalf("%s still reads agent.env: %q", p, data)
		}
	}
	if data, _ := os.ReadFile(bashProfile); string(data) != "export MINE=1\n" {
		t.Fatalf("the person's own bash profile changed: %q", data)
	}
}

// --no-profile writes the line nowhere, whatever shells are here.
func TestConnectNoProfileWritesNoLoginFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root gets /etc/profile.d/onecli.sh, not a home's files")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	t.Setenv(sessionenv.ProfileVar, "")
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	h := newHarness(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("connect", "--from-env", "--no-profile")
	if res := h.object(); res["profile"] != nil || res["profiles"] != nil {
		t.Fatalf("result = %v", res)
	}
	for _, name := range []string{".profile", ".zprofile", ".bash_profile"} {
		if _, err := os.Stat(filepath.Join(home, name)); err == nil {
			t.Fatalf("%s was made with --no-profile", name)
		}
	}
}
