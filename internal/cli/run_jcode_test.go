package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// runAs runs `onecli run -- <agent>` over a held session, with a stand-in
// binary of that name on PATH, and returns the agent's environment.
func runAs(t *testing.T, h *harness, agent string) []string {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, agent), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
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
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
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
	const want = `{"anthropic_accounts":[{"label":"onecli","access":"sk-ant-oat01-onecli-managed","refresh":"","expires":4102444800000}],"active_anthropic_account":"onecli"}`
	if string(data) != want {
		t.Errorf("auth.json = %s\nwant       %s", data, want)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(filepath.Dir(path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf(".jcode mode = %v, %v; want 0700", fi.Mode().Perm(), err)
	}
}

// A person's own setting and logins win: the variable as they set it, and
// an auth.json that is there byte for byte.
func TestRunJcodeKeepsWhatIsThere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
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

// With JCODE_HOME set, jcode keeps everything there, so the login goes
// there and not under ~/.jcode.
func TestRunJcodeStubGoesToJcodeHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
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
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	env := runAs(t, newHarness(t), "opencode")

	if v, ok := envValue(env, "JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER"); ok {
		t.Errorf("JCODE_SAME_PROVIDER_ACCOUNT_FAILOVER = %q for opencode", v)
	}
	if _, err := os.Stat(filepath.Join(home, ".jcode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("~/.jcode/auth.json written for opencode: %v", err)
	}
}
