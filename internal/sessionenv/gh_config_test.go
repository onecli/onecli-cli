package sessionenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWriteGHConfigReplacesWhatIsThereAndIsForItsOwnerAlone(t *testing.T) {
	dir := t.TempDir()
	folder, err := WriteGHConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, GHConfigDirName); folder != want {
		t.Fatalf("folder = %s, want %s", folder, want)
	}
	hosts := filepath.Join(folder, ghHostsFile)
	if err := os.WriteFile(hosts, []byte("github.com:\n    oauth_token: another\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteGHConfig(dir); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{hosts: ghHosts, filepath.Join(folder, ghConfigFile): ghConfig} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
		if runtime.GOOS == "windows" {
			continue
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v; want 0600", path, fi.Mode().Perm(), err)
		}
	}
}

// A shell that reads agent.env never keeps a GH_TOKEN of its own: it is the
// placeholder. Only where jcode is set up is it empty, with the placeholder
// in gh's folder, unless gh would then use a GITHUB_TOKEN of the shell or has
// no folder.
func TestAgentEnvMovesGHsPlaceholderOutOfGHTokenForJcodeAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("agent.env is read by a POSIX shell")
	}
	withJcode, without, jcodeHome := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(withJcode, ".jcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		env      []string
		noFolder bool
		inFolder bool
	}{
		{name: "jcode", env: []string{"HOME=" + withJcode}, inFolder: true},
		{name: "jcode in JCODE_HOME", env: []string{"HOME=" + without, "JCODE_HOME=" + jcodeHome}, inFolder: true},
		{name: "jcode and a GH_TOKEN of the shell", env: []string{"HOME=" + withJcode, "GH_TOKEN=ghp_shell"}, inFolder: true},
		{name: "jcode and an empty GITHUB_TOKEN", env: []string{"HOME=" + withJcode, "GITHUB_TOKEN="}, inFolder: true},
		{name: "jcode and a GITHUB_TOKEN of the shell", env: []string{"HOME=" + withJcode, "GITHUB_TOKEN=ghp_shell"}},
		{name: "jcode and no folder", env: []string{"HOME=" + withJcode}, noFolder: true},
		{name: "no jcode", env: []string{"HOME=" + without, "GH_TOKEN=ghp_shell"}},
		{name: "JCODE_HOME names no folder", env: []string{"HOME=" + withJcode, "JCODE_HOME=" + filepath.Join(without, "none")}},
		{name: "no HOME"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			folder, err := WriteGHConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.noFolder {
				if err := os.RemoveAll(folder); err != nil {
					t.Fatal(err)
				}
			}
			s := good()
			s.GHConfigDir = folder
			path, err := Write(dir, s)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "-euc", `. "$1"; printf '%s|%s' "${GH_TOKEN-unset}" "${GH_CONFIG_DIR-unset}"`, "sh", path)
			cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, tc.env...)
			got, err := cmd.CombinedOutput()
			want := GHTokenPlaceholder + "|unset"
			if tc.inFolder {
				want = "|" + folder
			}
			if err != nil || string(got) != want {
				t.Errorf("GH_TOKEN|GH_CONFIG_DIR = %q, %v; want %q", got, err, want)
			}

			// What disconnect reads back is the plain lines alone.
			vals, err := Read(path)
			if err != nil || len(vals) != len(s.Pairs()) || vals[GHTokenVar] != GHTokenPlaceholder {
				t.Errorf("Read = %d values, GH_TOKEN %q, %v", len(vals), vals[GHTokenVar], err)
			}
		})
	}
}

func TestCheckRefusesAnUnsafeGHFolder(t *testing.T) {
	s := good()
	s.GHConfigDir = "/tmp/it's"
	if err := s.Check(); err == nil || !strings.Contains(err.Error(), "gh's login folder") {
		t.Errorf("Check = %v", err)
	}
}
