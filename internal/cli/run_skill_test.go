package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/skill"
)

// reading makes h's skill sync read a page and its files from memory, and
// counts the reads.
func (h *harness) reading(page string, err error) *int {
	h.t.Helper()
	reads := 0
	s := h.skills()
	s.Fetch = func(context.Context) (string, error) {
		reads++
		return page, err
	}
	s.FetchFile = func(_ context.Context, name string) (string, error) {
		reads++
		return "# OneCLI: " + name + "\n", err
	}
	return &reads
}

func specOf(t *testing.T, cmd string) agentSpec {
	t.Helper()
	a, ok := agentSkillDir(cmd)
	if !ok {
		t.Fatalf("no agent %q", cmd)
	}
	return a
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A run puts the one skill, with its files, where the agent it starts
// reads skills, before the agent starts, even on the agent's first run.
func TestARunPutsTheSkillInPlaceBeforeTheAgentStarts(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	reads := h.reading("# OneCLI for agents\n", nil)
	f := h.factory()

	path := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "claude"), true)
	if want := filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"); path != want {
		t.Fatalf("path %q, want %q (stderr %q)", path, want, h.stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != skill.Document("# OneCLI for agents\n") {
		t.Fatalf("skill = %q, %v", data, err)
	}
	for _, name := range skill.Files {
		if got, err := os.ReadFile(skill.FilePath(home, ".claude", name)); err != nil || string(got) != "# OneCLI: "+name+"\n" {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
	if *reads != 1+len(skill.Files) || h.stderr.Len() != 0 {
		t.Fatalf("%d reads, stderr %q", *reads, h.stderr)
	}
	// No folder is made for an agent nobody started, and no second skill.
	for _, gone := range []string{".cursor", ".hermes", filepath.Join(".onecli", "skills"), filepath.Join(".claude", "skills", "onecli-gateway"), filepath.Join(".claude", "hooks")} {
		if exists(filepath.Join(home, gone)) {
			t.Errorf("%s was made", gone)
		}
	}

	// The next run reads nothing: the skill is there and no sync is due.
	if again := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "claude"), true); again != path || *reads != 1+len(skill.Files) {
		t.Fatalf("a second run: path %q, %d reads", again, *reads)
	}
}

// OpenCode reads skills from ~/.config/opencode, not from ~/.opencode.
func TestARunPutsOpenCodesSkillWhereOpenCodeReadsIt(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	path := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "opencode"), true)
	if want := filepath.Join(home, ".config", "opencode", "skills", "onecli", "SKILL.md"); path != want || !exists(want) {
		t.Fatalf("path %q, want %q", path, want)
	}
	if exists(filepath.Join(home, ".opencode", "skills")) {
		t.Fatal("a skill was written where OpenCode does not read")
	}
}

// An agent this CLI does not know gets the skill under ~/.onecli.
func TestARunKeepsTheSkillForAnAgentItDoesNotKnow(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	path := f.ensureSkill(t.Context(), f.Printer(), agentSpec{}, false)
	if want := filepath.Join(home, ".onecli", "skills", "onecli", "SKILL.md"); path != want || !exists(want) {
		t.Fatalf("path %q, want %q", path, want)
	}
	if !exists(skill.FilePath(home, ".onecli", "run.md")) {
		t.Fatal("the files are not beside the skill")
	}
	if exists(filepath.Join(home, ".claude")) {
		t.Fatal("a known agent's folder was made")
	}
}

// A skill that cannot be read never stops the run: a person is told.
func TestARunStartsWithoutASkillItCannotRead(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("", errors.New("no route to the API"))
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "claude"), true); path != "" {
		t.Fatalf("path %q", path)
	}
	if got := h.stderr.String(); !strings.Contains(got, "the agent starts without it") || !strings.Contains(got, "no route to the API") {
		t.Fatalf("stderr %q", got)
	}
	if exists(filepath.Join(home, ".claude", "skills")) {
		t.Fatal("a skill folder was made with no skill")
	}
}

// A skill an earlier sync wrote is still the skill when the API is away.
func TestARunKeepsTheSkillItHasWhenTheAPIIsAway(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("", errors.New("no route to the API"))
	mine := filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")
	write(t, mine, skill.Document("an older page"))
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "claude"), true); path != mine || h.stderr.Len() != 0 {
		t.Fatalf("path %q, stderr %q", path, h.stderr)
	}
	if data, _ := os.ReadFile(mine); string(data) != skill.Document("an older page") {
		t.Fatalf("the skill changed: %q", data)
	}
}

// A person who turned the skill off gets none from a run either.
func TestARunWritesNoSkillWhenTheSkillIsOff(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.ok("config", "set", "skill", "off")
	reads := h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), specOf(t, "claude"), true); path != "" || *reads != 0 {
		t.Fatalf("path %q, %d reads", path, *reads)
	}
	if exists(filepath.Join(home, ".claude")) || h.stderr.Len() != 0 {
		t.Fatalf("something was written or said: stderr %q", h.stderr)
	}
}

const oldHook = "#!/bin/bash\n# OneCLI gateway detection hook (UserPromptSubmit) for Claude Code and Codex.\necho hi\n"

const oldSkill = "---\nname: onecli-gateway\ndescription: >-\n  OneCLI Gateway\n---\n\n# OneCLI Gateway: Auth Error Override\n"

// oldInstall writes what an older onecli run left for one agent, and
// returns its script's path.
func oldInstall(t *testing.T, home, baseDir string) string {
	t.Helper()
	script := filepath.Join(home, baseDir, "hooks", "UserPromptSubmit", "onecli_gateway_detect.sh")
	write(t, script, oldHook)
	write(t, filepath.Join(home, baseDir, "skills", "onecli-gateway", "SKILL.md"), oldSkill)
	return script
}

func settingsOf(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", path, err, data)
	}
	return s
}

// A run takes out the second skill an older version installed. An agent
// that takes the hook keeps it: its entry stays as it is, and the script,
// which named the old skill, is written again to name the one skill.
func TestARunRemovesTheOldGatewaySkillAndKeepsTheHook(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".claude")
	settings := filepath.Join(home, ".claude", "settings.json")
	before := `{
  "model": "opus<4>",
  "budget": 12345678901234567890,
  "hooks": {
    "UserPromptSubmit": [
      {"matcher": "", "hooks": [{"type": "command", "command": "bash ` + script + `"}]},
      {"matcher": "", "hooks": [{"type": "command", "command": "bash mine.sh"}]}
    ]
  }
}
`
	write(t, settings, before)
	// The old skill for an agent the CLI did not know.
	universal := filepath.Join(home, ".onecli", "skills", "gateway.md")
	write(t, universal, oldSkill)

	f := h.factory()
	removeOldGatewaySetup(f.Printer())

	for _, gone := range []string{filepath.Join(home, ".claude", "skills", "onecli-gateway"), universal} {
		if exists(gone) {
			t.Errorf("%s stays", gone)
		}
	}
	if data, err := os.ReadFile(script); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("the hook script = %q, %v, want the one that names the onecli skill", data, err)
	}
	if data, _ := os.ReadFile(settings); string(data) != before {
		t.Fatalf("settings were rewritten:\n%s", data)
	}
	if got := h.stderr.String(); got != "onecli: removed the old onecli-gateway setup from Claude Code: the onecli skill replaces it.\n" {
		t.Fatalf("stderr %q", got)
	}

	// A second run finds nothing, says nothing and writes nothing.
	f = h.factory()
	removeOldGatewaySetup(f.Printer())
	if after, _ := os.ReadFile(settings); h.stderr.Len() != 0 || string(after) != before {
		t.Fatalf("a second run: stderr %q", h.stderr)
	}
}

// An old hook script is written again for every agent that takes the
// hook, not only the one a run starts: left as it was, it would send that
// agent to a skill this run removed.
func TestAnOldHookScriptIsWrittenAgainForEveryAgentThatTakesIt(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	cursor := oldInstall(t, home, ".cursor")
	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	if data, err := os.ReadFile(cursor); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("Cursor's hook script = %q, %v", data, err)
	}
	// No script is made for an agent that had none.
	if exists(hookScriptPath(home, ".claude")) || exists(hookScriptPath(home, ".opencode")) {
		t.Fatal("a hook script was made for an agent that had none")
	}
}

// An agent that takes no hook loses the one an older version registered.
// A file that held only that hook is left with no hooks key.
func TestRemovingTheOnlyHookLeavesNoEmptyKeys(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".agents")
	hooks := filepath.Join(home, ".codex", "hooks.json")
	write(t, hooks, `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"bash `+script+`"}]}]},"theme":"dark"}`)
	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	s := settingsOf(t, hooks)
	if _, has := s["hooks"]; has || s["theme"] != "dark" || len(s) != 1 {
		t.Fatalf("hooks file = %v", s)
	}
	for _, gone := range []string{script, filepath.Dir(script), filepath.Join(home, ".agents", "hooks")} {
		if exists(gone) {
			t.Errorf("%s stays", gone)
		}
	}
	if !strings.Contains(h.stderr.String(), "from Codex:") {
		t.Fatalf("stderr %q", h.stderr)
	}
}

// Codex had its hook in ~/.codex/hooks.json, and the script and the skill
// under ~/.agents.
func TestRemovingCodexsOldHook(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".agents")
	hooks := filepath.Join(home, ".codex", "hooks.json")
	write(t, hooks, `{"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"bash `+script+`"}]}],"Stop":[{"hooks":[{"type":"command","command":"bash done.sh"}]}]}}`)
	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	s := settingsOf(t, hooks)["hooks"].(map[string]any)
	if _, has := s["UserPromptSubmit"]; has || s["Stop"] == nil {
		t.Fatalf("hooks = %v", s)
	}
	if exists(script) || exists(filepath.Join(home, ".agents", "skills", "onecli-gateway")) {
		t.Fatal("the script or the skill stays")
	}
	if !strings.Contains(h.stderr.String(), "from Codex:") {
		t.Fatalf("stderr %q", h.stderr)
	}
}

// What is not onecli's stays, whatever its name.
func TestRemovingLeavesWhatIsNotOnecli(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	theirSkill := filepath.Join(home, ".claude", "skills", "onecli-gateway", "SKILL.md")
	write(t, theirSkill, "---\nname: my-gateway-notes\n---\nmine\n")
	theirScript := filepath.Join(home, ".claude", "hooks", "UserPromptSubmit", "onecli_gateway_detect.sh")
	write(t, theirScript, "#!/bin/bash\necho mine\n")
	// A settings file that does not name the script is not even rewritten.
	settings := filepath.Join(home, ".claude", "settings.json")
	odd := "{\"hooks\" :   {\"UserPromptSubmit\":[{\"hooks\":[{\"type\":\"command\",\"command\":\"bash mine.sh\"}]}]}}"
	write(t, settings, odd)
	// Files beside the old skill that are not ours keep its folder.
	kept := filepath.Join(home, ".cursor", "skills", "onecli-gateway", "notes.md")
	write(t, filepath.Join(home, ".cursor", "skills", "onecli-gateway", "SKILL.md"), oldSkill)
	write(t, kept, "mine")

	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	for _, path := range []string{theirSkill, theirScript, kept} {
		if !exists(path) {
			t.Errorf("%s was removed", path)
		}
	}
	if data, _ := os.ReadFile(theirScript); string(data) != "#!/bin/bash\necho mine\n" {
		t.Errorf("a script that is not onecli's was written over: %q", data)
	}
	if data, _ := os.ReadFile(settings); string(data) != odd {
		t.Fatalf("settings were rewritten: %s", data)
	}
	if exists(filepath.Join(home, ".cursor", "skills", "onecli-gateway", "SKILL.md")) {
		t.Fatal("the old skill beside someone's notes stays")
	}
}

// A hooks file that is not JSON is left as it is, and so is the script
// its entry may still run: an entry with no script fails on every prompt.
func TestSettingsThatAreNotJSONKeepTheHookWhole(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".agents")
	hooks := filepath.Join(home, ".codex", "hooks.json")
	jsonc := "{\n  // my hooks\n  \"hooks\": {\"UserPromptSubmit\": [{\"hooks\": [{\"type\": \"command\", \"command\": \"bash " + script + "\"}]}]}\n}\n"
	write(t, hooks, jsonc)
	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	if data, _ := os.ReadFile(hooks); string(data) != jsonc {
		t.Fatalf("the hooks file changed: %s", data)
	}
	if data, err := os.ReadFile(script); err != nil || string(data) != oldHook {
		t.Fatalf("the script went or changed while its entry stays: %q, %v", data, err)
	}
}

func TestOldHookCommand(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]bool{
		"bash /home/u/.claude/hooks/UserPromptSubmit/onecli_gateway_detect.sh":    true,
		"bash /Users/a b/.claude/hooks/UserPromptSubmit/onecli_gateway_detect.sh": true,
		"bash /home/u/mine.sh":                              false,
		"sh /home/u/onecli_gateway_detect.sh":               false,
		"bash /home/u/onecli_gateway_detect.sh && rm -rf x": false,
		"bash /home/u/not_onecli_gateway_detect.sh":         false,
		"": false,
	} {
		if got := isOldHookCommand(cmd); got != want {
			t.Errorf("isOldHookCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// The hint the Hermes plugin gives names the one skill.
func TestNoTextOfThisCLINamesTheOldSkillAsOneToLoad(t *testing.T) {
	t.Parallel()
	if strings.Contains(hermesPluginHandler, "onecli-gateway skill") {
		t.Error("the Hermes hint still sends an agent to the onecli-gateway skill")
	}
}

// The whole command: a run of an agent this CLI does not know starts it
// with the gateway on, the one skill's path in its environment, and the
// second skill older versions installed gone. It asks the API for no
// second skill.
func TestRunStartsTheAgentWithTheOneSkill(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	reads := h.reading("# OneCLI for agents\n", nil)
	script := oldInstall(t, home, ".claude")
	settings := filepath.Join(home, ".claude", "settings.json")
	write(t, settings, `{"hooks":{"UserPromptSubmit":[{"matcher":"","hooks":[{"type":"command","command":"bash `+script+`"}]}]}}`)

	h.ok("run", "--", "sh")
	if len(h.execed) != 1 {
		t.Fatalf("run started %d commands", len(h.execed))
	}
	env := h.execed[0].Env
	want := filepath.Join(home, ".onecli", "skills", "onecli", "SKILL.md")
	for _, pair := range []string{"ONECLI_GATEWAY=true", "ONECLI_SKILL_PATH=" + want, "ONECLI_GATEWAY_SKILL_PATH=" + want} {
		if !slices.Contains(env, pair) {
			t.Errorf("the agent's environment lacks %s", pair)
		}
	}
	if data, err := os.ReadFile(want); err != nil || !strings.HasPrefix(string(data), "---\nname: onecli\n") {
		t.Fatalf("the skill at the path: %q, %v", data, err)
	}
	if *reads != 1+len(skill.Files) {
		t.Fatalf("%d reads of the skill", *reads)
	}
	// The old skill is gone. Claude Code, which takes the hook, keeps its
	// entry, and its script names the one skill now. The agent this run
	// starts is not one the CLI knows, so no hook is installed for it.
	if exists(filepath.Join(home, ".claude", "skills", "onecli-gateway")) || strings.Contains(h.stderr.String(), "installed gateway") {
		t.Fatalf("the old skill stays, or a hook was installed: stderr %q", h.stderr)
	}
	if data, err := os.ReadFile(script); err != nil || string(data) != gatewayDetectHook {
		t.Fatalf("Claude Code's hook script = %q, %v", data, err)
	}
	if data, _ := os.ReadFile(settings); !strings.Contains(string(data), "onecli_gateway_detect.sh") {
		t.Fatalf("Claude Code's hook entry went: %s", data)
	}
	if !strings.Contains(h.stderr.String(), "removed the old onecli-gateway setup from Claude Code") {
		t.Fatalf("stderr %q", h.stderr)
	}
	for _, call := range append(h.api.seenAt(doorSession), h.api.seenAt(doorPerson)...) {
		if strings.Contains(call.Path, "/skill/gateway") {
			t.Fatalf("run asked for the old skill: %+v", call)
		}
	}
}
