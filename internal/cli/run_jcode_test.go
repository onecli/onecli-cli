package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// jcodeSession is a session home with an agent.env, and none of the
// developer's own jcode settings: a test sets the ones it needs.
func jcodeSession(t *testing.T) (home string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	for _, k := range []string{"JCODE_HOME", "JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER"} {
		t.Setenv(k, "") // restored after the test
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// standIn puts a stand-in binary named agent first on PATH, so a test
// never depends on the real agent being installed.
func standIn(t *testing.T, agent string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, agent), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// runAs runs `onecli run -- <agent>` over a held session, with a stand-in
// binary of that name on PATH, and returns the agent's environment.
func runAs(t *testing.T, h *harness, agent string) []string {
	t.Helper()
	standIn(t, agent)
	h.ok("run", "--", agent)
	if len(h.execed) != 1 {
		t.Fatalf("run started %d commands", len(h.execed))
	}
	return h.execed[0].Env
}

// jcode under run gets one placeholder login, and does not switch to
// another account of the same provider: behind the gateway every account
// is the same credential, so a switch only resends the prompt.
func TestRunJcodeGetsPlaceholderLoginAndNoAccountFailover(t *testing.T) {
	home := jcodeSession(t)
	h := newHarness(t)
	env := runAs(t, h, "jcode")

	if v, ok := envValue(env, "JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER"); !ok || v != "false" {
		t.Errorf("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER = %q, %v; want false", v, ok)
	}
	path := filepath.Join(home, ".jcode", "auth.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"anthropic_accounts":[{"label":"onecli","access":"sk-ant-oat01-onecli-managed","refresh":"","expires":4102444800000,"subscription_type":"max"}],"active_anthropic_account":"onecli"}`
	if string(data) != want {
		t.Errorf("auth.json = %s\nwant       %s", data, want)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != mode {
			t.Errorf("%s mode = %v, want %v", p, got, mode)
		}
	}
}

// A person's own setting and logins win: the variable as they set it, and
// an auth.json that is there byte for byte.
func TestRunJcodeKeepsWhatIsThere(t *testing.T) {
	home := jcodeSession(t)
	t.Setenv("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER", "true")
	path := filepath.Join(home, ".jcode", "auth.json")
	mine := []byte(`{"anthropic_accounts":[{"label":"me","access":"a","refresh":"r","expires":1}]}`)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, mine, 0o600); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	env := runAs(t, h, "jcode")

	if v, _ := envValue(env, "JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER"); v != "true" {
		t.Errorf("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER = %q, want the person's true", v)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != string(mine) {
		t.Errorf("auth.json = %s, %v; want it untouched", data, err)
	}
}

// jcode takes a Claude login before one of another provider: with a login
// of the person's own of any kind it gets no placeholder.
func TestJcodeWithAnotherProvidersLoginGetsNoPlaceholder(t *testing.T) {
	for name, own := range map[string]func(t *testing.T, home string){
		"an OpenAI login": func(t *testing.T, home string) { put(t, filepath.Join(home, ".jcode", "openai-auth.json"), `{}`) },
		"a Gemini login":  func(t *testing.T, home string) { put(t, filepath.Join(home, ".jcode", "gemini_oauth.json"), `{}`) },
		"a stored key": func(t *testing.T, _ string) {
			dir, err := os.UserConfigDir()
			if err != nil {
				t.Fatal(err)
			}
			put(t, filepath.Join(dir, "jcode", "openrouter.env"), "OPENROUTER_API_KEY=mine\n")
		},
		"a key in the environment":           func(t *testing.T, _ string) { t.Setenv("OPENAI_API_KEY", "mine") },
		"a Copilot token in the environment": func(t *testing.T, _ string) { t.Setenv("COPILOT_GITHUB_TOKEN", "mine") },
		"a Copilot login it made": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".jcode", "config.toml"),
				"[auth]\ntrusted_external_source_paths = [\n    \"copilot_hosts_json|/home/ada/.config/github-copilot/hosts.json\",\n]\n")
		},
		"another app's login it was let to use": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".jcode", "config.toml"), "[auth]\ntrusted_external_sources = [\"opencode_auth_json\"]\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := agentHome(t, ".jcode")
			own(t, home)
			h := newHarness(t)
			modelServices(h, "anthropic")
			h.ok("connect", "--from-env")
			if _, given := h.object()["agent_logins"]; given {
				t.Errorf("agent_logins = %v", h.object()["agent_logins"])
			}
			if runtime.GOOS != "windows" {
				runAs(t, newHarness(t), "jcode")
			}
			if _, err := os.Stat(filepath.Join(home, ".jcode", "auth.json")); !os.IsNotExist(err) {
				t.Errorf("jcode got a placeholder Claude login (%v)", err)
			}
		})
	}
}

// jcode writes the lists of the logins it was let to use also when they are
// empty: that is no login. A config that cannot be read may name one.
func TestJcodeSettingsThatNameALogin(t *testing.T) {
	dir := t.TempDir()
	for text, want := range map[string]bool{
		"[auth]\ntrusted_external_sources = []\ntrusted_external_source_paths = [\n]\n": false,
		"# trusted_external_sources = [\"pi_auth_json\"]\n":                             false,
		"[auth]\ntrusted_external_sources = [\"pi_auth_json\"]\n":                       true,
		"[auth]\ntrusted_external_source_paths = [\n  \"a|/b\",\n]\n":                   true,
	} {
		path := filepath.Join(dir, "config.toml")
		put(t, path, text)
		if got := matchesIn(path, jcodeTrustedLoginRE); got != want {
			t.Errorf("%q names a login: %v, want %v", text, got, want)
		}
	}
	if !matchesIn(dir, jcodeTrustedLoginRE) {
		t.Error("a config that cannot be read does not count")
	}
	if matchesIn(filepath.Join(dir, "none"), jcodeTrustedLoginRE) {
		t.Error("a config that is not there counts")
	}
}

// With JCODE_HOME set, jcode keeps everything there, so the login goes
// there and not under ~/.jcode.
func TestRunJcodeStubGoesToJcodeHome(t *testing.T) {
	home := jcodeSession(t)
	jcodeHome := filepath.Join(t.TempDir(), "jc")
	t.Setenv("JCODE_HOME", jcodeHome)
	runAs(t, newHarness(t), "jcode")

	if _, err := os.Stat(filepath.Join(jcodeHome, "auth.json")); err != nil {
		t.Errorf("no auth.json in JCODE_HOME: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".jcode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("~/.jcode/auth.json written too: %v", err)
	}
}

// Another agent gets neither.
func TestRunOtherAgentGetsNoJcodeSetup(t *testing.T) {
	home := jcodeSession(t)
	env := runAs(t, newHarness(t), "opencode")

	if v, ok := envValue(env, "JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER"); ok {
		t.Errorf("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER = %q for opencode", v)
	}
	if _, err := os.Stat(filepath.Join(home, ".jcode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("~/.jcode/auth.json written for opencode: %v", err)
	}
}

// A dry run names the variable jcode would get, and writes no login.
func TestRunJcodeDryRunNamesTheSettingAndWritesNoLogin(t *testing.T) {
	home := jcodeSession(t)
	standIn(t, "jcode")
	h := newHarness(t)
	h.ok("run", "--dry-run", "--", "jcode")

	payload, _ := h.object()["payload"].(map[string]any)
	names, _ := payload["env_injected"].([]any)
	if !slices.Contains(names, any("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER")) {
		t.Errorf("env_injected = %v, want JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER", names)
	}
	if len(h.execed) != 0 {
		t.Errorf("a dry run started %d commands", len(h.execed))
	}
	if _, err := os.Stat(filepath.Join(home, ".jcode")); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote ~/.jcode: %v", err)
	}
}

// writeNewFile never leaves a partial file at its path: many writers at
// once leave one whole file, written by exactly one of them, and nothing
// else in the folder.
func TestWriteNewFileOneWholeFileForManyWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	const writers = 16
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = writeNewFile(path, []byte("whole"))
		}()
	}
	wg.Wait()

	wrote := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wrote++
		case !errors.Is(err, fs.ErrExist):
			t.Errorf("writeNewFile = %v, want nil or fs.ErrExist", err)
		}
	}
	if wrote != 1 {
		t.Errorf("%d writers wrote the file, want 1", wrote)
	}
	assertOnlyFile(t, dir, "auth.json", "whole")
}

// A write that fails once its temporary file exists (here, the path is
// taken) leaves only what was there: the temporary file is removed. Once the
// path is free, a later write puts the file in place whole.
func TestWriteNewFileLeavesNothingWhenItFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	if err := os.WriteFile(path, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeNewFile(path, []byte("whole")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("writeNewFile over a file = %v, want fs.ErrExist", err)
	}
	assertOnlyFile(t, dir, "auth.json", "mine")

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := writeNewFile(path, []byte("whole")); err != nil {
		t.Fatal(err)
	}
	assertOnlyFile(t, dir, "auth.json", "whole")
}

// assertOnlyFile checks that dir holds just name, with want in it.
func assertOnlyFile(t *testing.T, dir, name, want string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{name}) {
		t.Errorf("%s holds %v, want only %s", dir, names, name)
	}
	if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
		t.Errorf("%s = %q, %v; want %q", name, data, err, want)
	}
}
