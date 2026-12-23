package cli

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// hookEntry is one UserPromptSubmit entry as a test reads it. Matcher is
// nil when the entry has none.
type hookEntry struct {
	Matcher *string       `json:"matcher"`
	Hooks   []commandHook `json:"hooks"`
}

// hooksIn is the hooks of a settings file by event. A file whose hooks are
// not lists of entries fails the test.
func hooksIn(t *testing.T, path string) map[string][]hookEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks map[string][]hookEntry `json:"hooks"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("%s does not hold hooks: %v\n%s", path, err, data)
	}
	return s.Hooks
}

// The UserPromptSubmit entries of a settings file, where a run registers
// the hook.
func hookEntries(t *testing.T, path string) []hookEntry {
	t.Helper()
	return hooksIn(t, path)["UserPromptSubmit"]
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
	write(t, skillFile(home, ".claude", "SKILL.md"), "the onecli skill")

	f := h.factory()
	a := specOf(t, "claude")
	maybeInstallGatewayHook(f.Printer(), a)

	script := hookScriptPath(home, ".claude")
	if data, err := os.ReadFile(script); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("the script = %q, %v", data, err)
	}
	if fi, err := os.Stat(script); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0) {
		t.Fatalf("the script cannot be run: %v, %v", fi, err)
	}
	entries := hookEntries(t, settings)
	if len(entries) != 2 {
		t.Fatalf("%d UserPromptSubmit entries, want theirs and ours: %v", len(entries), entries)
	}
	ours := entries[1]
	if ours.Matcher == nil || *ours.Matcher != "" {
		t.Errorf("matcher = %v, want an empty one", ours.Matcher)
	}
	if want := []commandHook{{Type: "command", Command: "bash " + script}}; !slices.Equal(ours.Hooks, want) {
		t.Errorf("our entry = %+v, want %+v", ours.Hooks, want)
	}
	// The rest of the file is as it was written, numbers and all, and it
	// keeps its mode.
	data, _ := os.ReadFile(settings)
	for _, want := range []string{`"model": "opus<4>"`, `"budget": 12345678901234567890`, `"bash mine.sh"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("settings lost %s:\n%s", want, data)
		}
	}
	if fi, _ := os.Stat(settings); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Errorf("settings mode = %v, want the one it had", fi.Mode().Perm())
	}
	if got := h.stderr.String(); got != "onecli: installed gateway hook for Claude Code.\n" {
		t.Fatalf("stderr %q", got)
	}

	f = h.factory()
	maybeInstallGatewayHook(f.Printer(), a)
	after, _ := os.ReadFile(settings)
	if h.stderr.Len() != 0 || !bytes.Equal(data, after) {
		t.Fatalf("a second run: stderr %q", h.stderr)
	}
}

// The hook tells the agent to load the onecli skill, so a run that could
// not put the skill in place installs no hook, and leaves an old script,
// which names the old skill, as it is.
func TestNoHookWithoutTheSkillItNames(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".claude")
	f := h.factory()
	maybeInstallGatewayHook(f.Printer(), specOf(t, "claude"))
	if data, _ := os.ReadFile(script); string(data) != oldHook {
		t.Fatalf("the old script was written over: %q", data)
	}
	if exists(filepath.Join(home, ".claude", "settings.json")) || h.stderr.Len() != 0 {
		t.Fatalf("a hook was registered: stderr %q", h.stderr)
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

// Which agents take the hook: only Claude Code runs a UserPromptSubmit
// hook from its settings.json. Codex shows injected hook context in its
// transcript, Cursor and OpenCode never read that file, and the others
// have hooks of their own: there the skill's description has to do.
func TestWhichAgentsTakeTheHook(t *testing.T) {
	t.Parallel()
	for _, known := range supportedAgents {
		if got, want := known.spec.promptHook, known.spec.agentName == "Claude Code"; got != want {
			t.Errorf("%s takes the hook: %v, want %v", known.spec.agentName, got, want)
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
	hooks := hooksIn(t, path)
	for _, event := range []string{"SessionStart", "Stop"} {
		if len(hooks[event]) != 1 {
			t.Errorf("the %s hooks were dropped", event)
		}
	}
	entries := hooks["UserPromptSubmit"]
	if len(entries) != 2 {
		t.Fatalf("%d UserPromptSubmit entries, want theirs and ours", len(entries))
	}
	if theirs := entries[0].Hooks; len(theirs) != 1 || theirs[0].Command != "notify.sh prompt" {
		t.Errorf("their entry moved: %+v", theirs)
	}
}

// What a run does not change is written back as it was written, deep in
// the file too: a number of any size, and "<", ">" and "&" in a command.
func TestRegisterUserPromptHookKeepsWhatItDoesNotChange(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "settings.json")
	write(t, path, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"a < b && c > d","timeout":12345678901234567890}]}]}}`)
	if changed, err := registerUserPromptHook(path, "bash detect.sh"); err != nil || !changed {
		t.Fatalf("changed %v, %v", changed, err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{`"a < b && c > d"`, `"timeout": 12345678901234567890`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("settings lost %s:\n%s", want, data)
		}
	}
}

// Settings that are not one JSON object (comments, say, or something after
// it), or whose hooks are not where a settings file keeps them, are left as
// they are: written back, what is there would be lost.
func TestRegisterUserPromptHookLeavesSettingsThatAreNotJSON(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"{\n  // mine\n}\n", "{}\n// mine\n", "{} {}\n", "[]\n", `{"hooks":"mine"}`, `{"hooks":{"UserPromptSubmit":{"mine":true}}}`} {
		path := filepath.Join(t.TempDir(), "settings.json")
		write(t, path, text)
		if changed, err := registerUserPromptHook(path, "bash detect.sh"); err == nil || changed {
			t.Fatalf("%q: changed %v, %v, want an error and no change", text, changed, err)
		}
		if data, _ := os.ReadFile(path); string(data) != text {
			t.Fatalf("settings changed: %s", data)
		}
	}
}

// An empty file, and a null, are no settings yet.
func TestRegisterUserPromptHookInAnEmptyFile(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "\n", "null\n"} {
		path := filepath.Join(t.TempDir(), "settings.json")
		write(t, path, text)
		if changed, err := registerUserPromptHook(path, "bash detect.sh"); err != nil || !changed {
			t.Fatalf("%q: changed %v, %v", text, changed, err)
		}
		if entries := hookEntries(t, path); len(entries) != 1 {
			t.Fatalf("%q: entries = %v", text, entries)
		}
	}
}

// A run that cannot register the hook says so: the agent may then not load
// the skill.
func TestARunSaysWhenItCannotRegisterTheHook(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, "{\n  // mine\n}\n")
	write(t, skillFile(home, ".claude", "SKILL.md"), "the onecli skill")
	f := h.factory()
	maybeInstallGatewayHook(f.Printer(), specOf(t, "claude"))
	if got := h.stderr.String(); !strings.Contains(got, "could not register the gateway hook in "+settings) || !strings.Contains(got, "Claude Code may not load the onecli skill") {
		t.Fatalf("stderr %q", got)
	}
	if data, _ := os.ReadFile(settings); string(data) != "{\n  // mine\n}\n" {
		t.Fatalf("settings changed: %s", data)
	}
}

// A run that cannot write the hook script says so, and registers nothing:
// an entry that runs no script would fail on every prompt.
func TestARunSaysWhenItCannotWriteTheHook(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	// A file where the hooks folder would be.
	write(t, filepath.Join(home, ".claude", "hooks"), "mine")
	write(t, skillFile(home, ".claude", "SKILL.md"), "the onecli skill")
	f := h.factory()
	maybeInstallGatewayHook(f.Printer(), specOf(t, "claude"))
	if got := h.stderr.String(); !strings.Contains(got, "could not write the gateway hook to "+hookScriptPath(home, ".claude")) || !strings.Contains(got, "Claude Code may not load the onecli skill") {
		t.Fatalf("stderr %q", got)
	}
	if exists(filepath.Join(home, ".claude", "settings.json")) {
		t.Fatal("the hook was registered with no script")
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
// starts the agent, and a run of an agent that takes none installs none.
func TestRunInstallsTheHookOnlyForAnAgentThatTakesOne(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	// A run looks its command up before anything else, so the agents are
	// here as programs that do nothing: the test must not pass only on a
	// computer that has them installed.
	others := map[string]string{"codex": ".agents", "cursor": ".cursor", "agent": ".cursor", "cursor-agent": ".cursor", "opencode": ".opencode"}
	bin := t.TempDir()
	for _, name := range append(slices.Sorted(maps.Keys(others)), "claude") {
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

	for cmd, baseDir := range others {
		h.ok("run", "--", cmd)
		if exists(hookScriptPath(home, baseDir)) || exists(filepath.Join(home, baseDir, "settings.json")) ||
			exists(filepath.Join(home, ".codex", "hooks.json")) || strings.Contains(h.stderr.String(), "installed gateway hook") {
			t.Fatalf("a hook was installed for %s: stderr %q", cmd, h.stderr)
		}
	}
}
