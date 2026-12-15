package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The hook's own entry in a settings file, as a run registers it.
func hookEntries(t *testing.T, path string) []any {
	t.Helper()
	hooks, _ := settingsOf(t, path)["hooks"].(map[string]any)
	entries, _ := hooks["UserPromptSubmit"].([]any)
	return entries
}

// A run of an agent that takes the hook installs it: the script, and its
// entry in the agent's settings. The next run changes nothing and says
// nothing.
func TestARunInstallsTheHookForAnAgentThatTakesOne(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, `{"model":"opus<4>","budget":12345678901234567890,"hooks":{"UserPromptSubmit":[{"matcher":"","hooks":[{"type":"command","command":"bash mine.sh"}]}]}}`)
	if err := os.Chmod(settings, 0o640); err != nil {
		t.Fatal(err)
	}

	f := h.factory()
	a := specOf(t, "claude")
	maybeInstallGatewayHook(f.Printer(), a.agentName, a.baseDir)

	script := hookScriptPath(home, ".claude")
	if data, err := os.ReadFile(script); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("the script = %q, %v", data, err)
	}
	if fi, err := os.Stat(script); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("the script cannot be run: %v, %v", fi, err)
	}
	entries := hookEntries(t, settings)
	if len(entries) != 2 {
		t.Fatalf("%d UserPromptSubmit entries, want theirs and ours: %v", len(entries), entries)
	}
	ours := entries[1].(map[string]any)
	if m, has := ours["matcher"]; !has || m != "" {
		t.Errorf("matcher = %v (present %v), want an empty one", m, has)
	}
	if inner := ours["hooks"].([]any)[0].(map[string]any); inner["type"] != "command" || inner["command"] != "bash "+script {
		t.Errorf("our entry = %v", inner)
	}
	// The rest of the file is as it was written, numbers and all, and it
	// keeps its mode.
	data, _ := os.ReadFile(settings)
	for _, want := range []string{`"model": "opus<4>"`, `"budget": 12345678901234567890`, `"bash mine.sh"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("settings lost %s:\n%s", want, data)
		}
	}
	if fi, _ := os.Stat(settings); fi.Mode().Perm() != 0o640 {
		t.Errorf("settings mode = %v, want the one it had", fi.Mode().Perm())
	}
	if got := h.stderr.String(); got != "onecli: installed gateway hook for Claude Code.\n" {
		t.Fatalf("stderr %q", got)
	}

	f = h.factory()
	maybeInstallGatewayHook(f.Printer(), a.agentName, a.baseDir)
	after, _ := os.ReadFile(settings)
	if h.stderr.Len() != 0 || !bytes.Equal(data, after) {
		t.Fatalf("a second run: stderr %q", h.stderr)
	}
}

// The hook names the one skill, never the one older versions installed.
func TestTheHookNamesTheOneSkill(t *testing.T) {
	t.Parallel()
	if !strings.Contains(gatewayDetectHook, "load the onecli skill") || strings.Contains(gatewayDetectHook, oldSkillName) {
		t.Fatalf("the hook's text: %s", gatewayDetectHook)
	}
	// A run knows its own script by this, in the first lines.
	if !bytes.Contains(headOf([]byte(gatewayDetectHook)), []byte(hookMark)) {
		t.Fatal("the hook script does not start with its mark")
	}
}

// Which agents take the hook. Codex shows injected hook context in its
// transcript (Claude injects it silently), so it gets none: there the
// skill's description has to do.
func TestWhichAgentsTakeTheHook(t *testing.T) {
	t.Parallel()
	for cmd, takes := range map[string]bool{
		"claude": true, "cursor": true, "agent": true, "opencode": true,
		"codex": false, "hermes": false, "jcode": false, "openclaw": false,
	} {
		if got := !specOf(t, cmd).skipHook; got != takes {
			t.Errorf("%s takes the hook: %v, want %v", cmd, got, takes)
		}
	}
}

func TestRegisterUserPromptHookInANewFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ".claude", "settings.json")
	changed, err := registerUserPromptHook(path, "bash detect.sh")
	if err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	if entries := hookEntries(t, path); len(entries) != 1 {
		t.Fatalf("entries = %v", entries)
	}
	if changed, err := registerUserPromptHook(path, "bash detect.sh"); err != nil || changed {
		t.Fatalf("a second call: changed %v, %v, want nothing", changed, err)
	}
	if entries := hookEntries(t, path); len(entries) != 1 {
		t.Fatalf("entries after a second call = %v", entries)
	}
}

func TestRegisterUserPromptHookKeepsTheOtherHooks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.json")
	write(t, path, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"notify.sh session"}]}],"UserPromptSubmit":[{"hooks":[{"type":"command","command":"notify.sh prompt"}]}],"Stop":[{"hooks":[{"type":"command","command":"notify.sh stop"}]}]}}`)
	if changed, err := registerUserPromptHook(path, "bash detect.sh"); err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	hooks := settingsOf(t, path)["hooks"].(map[string]any)
	for _, event := range []string{"SessionStart", "Stop"} {
		if entries, ok := hooks[event].([]any); !ok || len(entries) != 1 {
			t.Errorf("the %s hooks were dropped", event)
		}
	}
	entries := hooks["UserPromptSubmit"].([]any)
	if len(entries) != 2 {
		t.Fatalf("%d UserPromptSubmit entries, want theirs and ours", len(entries))
	}
	if first := entries[0].(map[string]any)["hooks"].([]any)[0].(map[string]any); first["command"] != "notify.sh prompt" {
		t.Errorf("their entry moved: %v", first["command"])
	}
}

// Settings that are not JSON (comments, say) are left as they are.
func TestRegisterUserPromptHookLeavesSettingsThatAreNotJSON(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.json")
	write(t, path, "{\n  // mine\n}\n")
	if changed, err := registerUserPromptHook(path, "bash detect.sh"); err == nil || changed {
		t.Fatalf("changed %v, %v, want an error and no change", changed, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{\n  // mine\n}\n" {
		t.Fatalf("settings changed: %s", data)
	}
}

// The script says something only under the gateway, in the envelope the
// agents read.
func TestTheHookScriptSpeaksOnlyUnderTheGateway(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook script needs bash")
	}
	script := filepath.Join(t.TempDir(), "hook.sh")
	if err := os.WriteFile(script, []byte(gatewayDetectHook), 0o700); err != nil {
		t.Fatal(err)
	}

	on := exec.Command("bash", script)
	on.Env = []string{"ONECLI_GATEWAY=true", "HTTPS_PROXY=http://onecli:pw@127.0.0.1:41234"}
	out, err := on.Output()
	if err != nil {
		t.Fatalf("the hook failed: %v", err)
	}
	var envelope struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &envelope); err != nil {
		t.Fatalf("the hook's output is not JSON: %v\n%s", err, out)
	}
	if got := envelope.HookSpecificOutput; got.HookEventName != "UserPromptSubmit" || !strings.Contains(got.AdditionalContext, "load the onecli skill") {
		t.Fatalf("envelope = %+v", got)
	}

	off := exec.Command("bash", script)
	off.Env = []string{"HTTPS_PROXY=http://corp-proxy:8080"}
	if out, err := off.Output(); err != nil || len(bytes.TrimSpace(out)) != 0 {
		t.Fatalf("with no gateway: %q, %v, want nothing", out, err)
	}
}

// The whole command: a run of Claude Code installs the hook before it
// starts the agent, and a run of Codex, which takes none, installs none.
func TestRunInstallsTheHookOnlyForAnAgentThatTakesOne(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	// A run looks its command up before anything else, so the two agents
	// are here as programs that do nothing: the test must not pass only on
	// a computer that has them installed.
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := newHarness(t)
	h.reading("# OneCLI for agents\n", nil)

	h.ok("run", "--", "claude")
	if len(h.execed) != 1 {
		t.Fatalf("run started %d commands", len(h.execed))
	}
	script := hookScriptPath(home, ".claude")
	if data, err := os.ReadFile(script); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("Claude Code's hook script = %q, %v", data, err)
	}
	entries := hookEntries(t, filepath.Join(home, ".claude", "settings.json"))
	if len(entries) != 1 {
		t.Fatalf("Claude Code's UserPromptSubmit entries = %v", entries)
	}
	if !strings.Contains(h.stderr.String(), "onecli: installed gateway hook for Claude Code.") {
		t.Fatalf("stderr %q", h.stderr)
	}

	h.ok("run", "--", "codex")
	if exists(hookScriptPath(home, ".agents")) || exists(filepath.Join(home, ".codex", "hooks.json")) || strings.Contains(h.stderr.String(), "hook for Codex") {
		t.Fatalf("a hook was installed for Codex: stderr %q", h.stderr)
	}
}
