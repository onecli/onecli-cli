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

// Only a command on Windows that trusts the bundle gets the setting for
// Windows' own TLS, after the rewrites.
func TestGitSettings(t *testing.T) {
	want := slices.Concat(GitRewrites, [][2]string{{"http.schannelUseSSLCAInfo", "true"}})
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
		want = "6"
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

// A command started inside another gets the settings it needs itself, in the
// place of the ones the outer command got.
func TestGitConfigPairsInsideAnother(t *testing.T) {
	env := map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "/work"}
	add := func(settings [][2]string) {
		for _, kv := range gitConfigPairs(getenvOf(env), settings) {
			env[kv[0]] = kv[1]
		}
	}
	add(gitSettings("windows", false)) // --no-ca
	outer := maps.Clone(env)
	add(gitSettings("windows", false))
	if !maps.Equal(env, outer) {
		t.Errorf("added again = %v, want %v", env, outer)
	}
	add(gitSettings("windows", true))
	want := maps.Clone(outer)
	want["GIT_CONFIG_KEY_5"], want["GIT_CONFIG_VALUE_5"], want["GIT_CONFIG_COUNT"] = "http.schannelUseSSLCAInfo", "true", "6"
	if !maps.Equal(env, want) {
		t.Errorf("inside = %v, want %v", env, want)
	}
}

// git itself reads the Windows setting, over the user's own.
func TestGitReadsTheSchannelSetting(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	home := t.TempDir()
	global := writeTestFile(t, filepath.Join(home, "gitconfig"),
		"[http]\n\tschannelUseSSLCAInfo = false\n")
	env := []string{"PATH=" + os.Getenv("PATH"), "SystemRoot=" + os.Getenv("SystemRoot"),
		"HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + global}
	for _, kv := range gitConfigPairs(getenvOf(nil), gitSettings("windows", true)) {
		env = append(env, kv[0]+"="+kv[1])
	}
	cmd := exec.Command(git, "config", "--type=bool", "--get", "http.schannelUseSSLCAInfo")
	cmd.Env, cmd.Dir = env, home
	if out, err := cmd.Output(); err != nil || string(out) != "true\n" {
		t.Errorf("git reads %q (%v), want true", out, err)
	}
}
