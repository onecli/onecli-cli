package sessionenv

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Only a command on Windows that trusts the bundle gets the settings for
// Windows' own TLS, after the rewrites.
func TestGitSettings(t *testing.T) {
	want := slices.Concat(GitRewrites, [][2]string{
		{"http.schannelUseSSLCAInfo", "true"}, {"http.schannelCheckRevoke", "false"}})
	if got := gitSettings("windows", true); !slices.Equal(got, want) {
		t.Errorf("windows: %v, want %v", got, want)
	}
	for _, tc := range []struct {
		goos   string
		trusts bool
	}{{"windows", false}, {"darwin", true}, {"linux", true}} {
		if got := gitSettings(tc.goos, tc.trusts); !slices.Equal(got, GitRewrites) {
			t.Errorf("%s, trusts %v: %v, want the rewrites alone", tc.goos, tc.trusts, got)
		}
	}
}

// GitConfigPairs goes by GIT_SSL_CAINFO, and GitConfigUndo takes back what
// it added when that variable is already gone.
func TestGitConfigPairsWithABundle(t *testing.T) {
	before := map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "/work"}
	env := maps.Clone(before)
	env["GIT_SSL_CAINFO"] = "/b.pem"
	for _, kv := range GitConfigPairs(getenvOf(env)) {
		env[kv[0]] = kv[1]
	}
	want := "5"
	if runtime.GOOS == "windows" {
		want = "7"
	}
	if env["GIT_CONFIG_COUNT"] != want {
		t.Errorf("GIT_CONFIG_COUNT = %q, want %s", env["GIT_CONFIG_COUNT"], want)
	}
	delete(env, "GIT_SSL_CAINFO")
	remove, count, ok := GitConfigUndo(getenvOf(env))
	if !ok || count != "1" {
		t.Fatalf("GitConfigUndo = %v %q %v", remove, count, ok)
	}
	for _, key := range remove {
		delete(env, key)
	}
	env["GIT_CONFIG_COUNT"] = count
	if !maps.Equal(env, before) {
		t.Errorf("undone = %v, want %v", env, before)
	}
}

// git itself reads the Windows settings, over the user's own.
func TestGitReadsTheSchannelSettings(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	home := t.TempDir()
	global := writeTestFile(t, filepath.Join(home, "gitconfig"),
		"[http]\n\tschannelUseSSLCAInfo = false\n\tschannelCheckRevoke = true\n")
	env := []string{"PATH=" + os.Getenv("PATH"), "SystemRoot=" + os.Getenv("SystemRoot"),
		"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + global}
	for _, kv := range gitConfigPairs(getenvOf(nil), gitSettings("windows", true)) {
		env = append(env, kv[0]+"="+kv[1])
	}
	for key, want := range map[string]string{"http.schannelUseSSLCAInfo": "true\n", "http.schannelCheckRevoke": "false\n"} {
		cmd := exec.Command(git, "config", "--type=bool", "--get", key)
		cmd.Env, cmd.Dir = env, home
		if out, err := cmd.Output(); err != nil || string(out) != want {
			t.Errorf("%s = %q (%v), want %q", key, out, err, want)
		}
	}
}
