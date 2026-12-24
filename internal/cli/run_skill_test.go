package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/skill"
)

// reading makes h's skill sync read a page and its files from memory, and
// counts the reads, which come at once.
func (h *harness) reading(page string, err error) *atomic.Int32 {
	h.t.Helper()
	var reads atomic.Int32
	s := h.skills()
	s.Fetch = func(context.Context) (string, error) {
		reads.Add(1)
		return page, err
	}
	s.FetchFile = func(_ context.Context, name string) (string, error) {
		reads.Add(1)
		return "# OneCLI: " + name + "\n", err
	}
	return &reads
}

// skillFile is the file called name in the skill folder of the agent whose
// skills folder is in dir, under home.
func skillFile(home, dir, name string) string {
	return filepath.Join(home, dir, "skills", "onecli", name)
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

	path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true)
	if want := filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"); path != want {
		t.Fatalf("path %q, want %q (stderr %q)", path, want, h.stderr)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != skill.Document("# OneCLI for agents\n") {
		t.Fatalf("skill = %q, %v", data, err)
	}
	for _, name := range skill.Files {
		if got, err := os.ReadFile(skillFile(home, ".claude", name)); err != nil || string(got) != "# OneCLI: "+name+"\n" {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
	if n := reads.Load(); n != int32(1+len(skill.Files)) || h.stderr.Len() != 0 {
		t.Fatalf("%d reads, stderr %q", n, h.stderr)
	}
	// No folder is made for an agent nobody started, and no second skill.
	for _, gone := range []string{".cursor", ".hermes", filepath.Join(".onecli", "skills"), filepath.Join(".claude", "skills", "onecli-gateway"), filepath.Join(".claude", "hooks")} {
		if exists(filepath.Join(home, gone)) {
			t.Errorf("%s was made", gone)
		}
	}

	// The next run reads nothing: the skill is there and no sync is due.
	if again := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); again != path || reads.Load() != int32(1+len(skill.Files)) {
		t.Fatalf("a second run: path %q, %d reads", again, reads.Load())
	}
}

// OpenCode reads skills from ~/.config/opencode, not from ~/.opencode.
func TestARunPutsOpenCodesSkillWhereOpenCodeReadsIt(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "opencode"), true)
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
	path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, agentSpec{}, false)
	if want := filepath.Join(home, ".onecli", "skills", "onecli", "SKILL.md"); path != want || !exists(want) {
		t.Fatalf("path %q, want %q", path, want)
	}
	if !exists(skillFile(home, ".onecli", "run.md")) {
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
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != "" {
		t.Fatalf("path %q", path)
	}
	if got := h.stderr.String(); !strings.Contains(got, "the agent starts without it") || !strings.Contains(got, "no route to the API") {
		t.Fatalf("stderr %q", got)
	}
	if exists(filepath.Join(home, ".claude", "skills")) {
		t.Fatal("a skill folder was made with no skill")
	}
}

// A skill an earlier sync wrote is still the skill when the API is away,
// and a person is told it could not be brought up to date.
func TestARunKeepsTheSkillItHasWhenTheAPIIsAway(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("", errors.New("no route to the API"))
	mine := filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")
	write(t, mine, skill.Document("an older page"))
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != mine {
		t.Fatalf("path %q", path)
	}
	if got := h.stderr.String(); !strings.Contains(got, "could not bring the OneCLI skill up to date, so the agent starts with the one it has") || !strings.Contains(got, "no route to the API") {
		t.Fatalf("stderr %q", got)
	}
	if data, _ := os.ReadFile(mine); string(data) != skill.Document("an older page") {
		t.Fatalf("the skill changed: %q", data)
	}
}

// A skill that is someone else's is the one the agent starts with, and the
// sync never brings it up to date. A run says so to a person who watches,
// before the agent starts, and leaves the file as it is.
func TestARunSaysTheAgentsSkillIsNotKeptUpToDate(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t).terminal()
	h.reading("# OneCLI for agents\n", nil)
	mine := filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")
	write(t, mine, "my own skill")
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != mine {
		t.Fatalf("path %q, want the skill that is there", path)
	}
	got := h.stderr.String()
	if !strings.Contains(got, "onecli does not update the OneCLI skill of Claude Code") || !strings.Contains(got, "delete "+mine) || strings.Count(got, "\n") != 1 {
		t.Fatalf("stderr %q, want the one line that names the file", got)
	}
	if data, _ := os.ReadFile(mine); string(data) != "my own skill" {
		t.Fatalf("the skill changed: %q", data)
	}
	// The next run has nothing new to say.
	f = h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != mine || h.stderr.Len() != 0 {
		t.Fatalf("a second run: path %q, stderr %q", path, h.stderr)
	}
}

// A skill changed after the last sync is not kept up to date from then on.
// The next run says so though no sync is due and it reads nothing: the
// agent is about to start on that file.
func TestARunSaysTheAgentsSkillWasChangedSinceTheLastSync(t *testing.T) {
	sessionHome(t)
	h := newHarness(t).terminal()
	reads := h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	mine := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true)
	if mine == "" || h.stderr.Len() != 0 {
		t.Fatalf("the first run: path %q, stderr %q", mine, h.stderr)
	}
	first := reads.Load()
	write(t, mine, "my own skill")
	f = h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != mine || reads.Load() != first {
		t.Fatalf("path %q, %d reads after %d: want the skill that is there, and no read", path, reads.Load(), first)
	}
	got := h.stderr.String()
	if !strings.Contains(got, "onecli does not update the OneCLI skill of Claude Code") || !strings.Contains(got, "delete "+mine) || strings.Count(got, "\n") != 1 {
		t.Fatalf("stderr %q, want the one line that names the file", got)
	}
	// The run after has nothing new to say.
	f = h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != mine || h.stderr.Len() != 0 {
		t.Fatalf("a third run: path %q, stderr %q", path, h.stderr)
	}
}

// A run nobody watches says nothing of it, and leaves it to be told.
func TestARunNobodyWatchesKeepsTheNoticeOfASkillNotKeptUpToDate(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.reading("# OneCLI for agents\n", nil)
	write(t, filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"), "my own skill")
	f := h.factory()
	f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true)
	if h.stderr.Len() != 0 || len(h.syncer.SkippedNotice()) != 1 {
		t.Fatalf("stderr %q, left to tell %v", h.stderr, h.syncer.SkippedNotice())
	}
}

// A skill that cannot be read from this API at all (plain http to another
// host) never stops the run either, and a person is told why.
func TestARunSaysWhyItCannotReadTheSkill(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	f := h.factory()
	f.Skills = func(apiHost string) (*skill.Syncer, error) { return newSkillSyncer("3.4.0-test", apiHost) }
	if path := f.ensureSkill(t.Context(), f.Printer(), "http://onecli.internal:10254", specOf(t, "claude"), true); path != "" {
		t.Fatalf("path %q", path)
	}
	if got := h.stderr.String(); !strings.Contains(got, "the agent starts without it: "+errPlainHTTPSkill.Error()) {
		t.Fatalf("stderr %q", got)
	}
}

// What the API says in an error reaches the terminal cleaned.
func TestARunCleansTheAPIsWordsInASkillError(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	h.reading("", errors.New("refused \x1b]0;owned\x07"))
	f := h.factory()
	f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true)
	if got := h.stderr.String(); strings.ContainsAny(got, "\x1b\x07") || !strings.Contains(got, "refused") {
		t.Fatalf("stderr %q", got)
	}
}

// A person who turned the skill off gets none from a run either.
func TestARunWritesNoSkillWhenTheSkillIsOff(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	h.ok("config", "set", "skill", "off")
	reads := h.reading("# OneCLI for agents\n", nil)
	f := h.factory()
	if path := f.ensureSkill(t.Context(), f.Printer(), h.api.sessionSrv.URL, specOf(t, "claude"), true); path != "" || reads.Load() != 0 {
		t.Fatalf("path %q, %d reads", path, reads.Load())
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

// canonicalJSON is a JSON text compacted, with the keys of every object in
// order, so two texts of the same JSON compare equal however each was
// spaced or ordered.
func canonicalJSON(t *testing.T, data []byte) string {
	t.Helper()
	var obj map[string]json.RawMessage
	if json.Unmarshal(data, &obj) == nil && obj != nil {
		for k, v := range obj {
			obj[k] = json.RawMessage(canonicalJSON(t, v))
		}
		return string(mustJSON(t, obj))
	}
	var list []json.RawMessage
	if json.Unmarshal(data, &list) == nil && list != nil {
		for i, v := range list {
			list[i] = json.RawMessage(canonicalJSON(t, v))
		}
		return string(mustJSON(t, list))
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	return buf.String()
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
	// The onecli skill that replaces it, for Claude Code and other agents.
	write(t, skillFile(home, ".claude", "SKILL.md"), "the onecli skill")
	write(t, skillFile(home, ".onecli", "SKILL.md"), "the onecli skill")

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

// The old skill stays, and works, until the onecli skill is there to take
// its place: a run that could not read the new one, or a person who turned
// the skill sync off, keeps the old setup whole.
func TestTheOldSkillStaysUntilTheOneSkillReplacesIt(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".claude")
	cursorSkill := filepath.Join(home, ".cursor", "skills", "onecli-gateway", "SKILL.md")
	write(t, cursorSkill, oldSkill)
	universal := filepath.Join(home, ".onecli", "skills", "gateway.md")
	write(t, universal, oldSkill)

	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	for _, kept := range []string{filepath.Join(home, ".claude", "skills", "onecli-gateway", "SKILL.md"), cursorSkill, universal} {
		if !exists(kept) {
			t.Errorf("%s went with no onecli skill to replace it", kept)
		}
	}
	if data, _ := os.ReadFile(script); string(data) != oldHook {
		t.Fatalf("Claude Code's old script was written over: %q", data)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr %q", h.stderr)
	}
}

// An old hook script that cannot be written again still sends Claude Code
// to the old skill, so that skill stays, and a person is told.
func TestAnOldHookScriptThatCannotBeWrittenKeepsTheOldSkill(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file its owner cannot write")
	}
	home, _ := sessionHome(t)
	h := newHarness(t)
	script := oldInstall(t, home, ".claude")
	if err := os.Chmod(script, 0o500); err != nil {
		t.Fatal(err)
	}
	write(t, skillFile(home, ".claude", "SKILL.md"), "the onecli skill")
	f := h.factory()
	removeOldGatewaySetup(f.Printer())
	if !exists(filepath.Join(home, ".claude", "skills", "onecli-gateway", "SKILL.md")) {
		t.Fatal("the old skill went while the old script still names it")
	}
	if got := h.stderr.String(); !strings.Contains(got, "could not write Claude Code's hook script again") || !strings.Contains(got, "its old onecli-gateway skill stays") ||
		strings.Contains(got, "removed the old") {
		t.Fatalf("stderr %q", got)
	}
}

// An agent that takes no hook loses the one an older version registered:
// the entry, then the script. Every other key, event and hook stays, and a
// list or a hooks key left empty goes.
func TestAnAgentWithNoHookLosesTheOldOne(t *testing.T) {
	const (
		ours  = `{"matcher":"","hooks":[{"type":"command","command":OLD}]}`
		mine  = `{"type":"command","command":"bash mine.sh"}`
		other = `"Stop":[{"hooks":[{"type":"command","command":"bash done.sh"}]}]`
	)
	for _, tc := range []struct {
		name, agent, baseDir, skills, settings, before, after string
	}{
		{"Cursor", "Cursor", ".cursor", ".cursor", ".cursor/settings.json",
			`{"theme":"dark","hooks":{"UserPromptSubmit":[` + ours + `]}}`, `{"theme":"dark"}`},
		{"OpenCode", "OpenCode", ".opencode", ".config/opencode", ".opencode/settings.json",
			`{"hooks":{"UserPromptSubmit":[` + ours + `],` + other + `}}`, `{"hooks":{` + other + `}}`},
		// Codex had its hook in ~/.codex/hooks.json, and the script and the
		// skill under ~/.agents.
		{"Codex", "Codex", ".agents", ".agents", ".codex/hooks.json",
			`{"hooks":{"UserPromptSubmit":[` + ours + `]}}`, `{}`},
		{"Codex beside a hook of theirs", "Codex", ".agents", ".agents", ".codex/hooks.json",
			`{"hooks":{"UserPromptSubmit":[{"hooks":[` + mine + `,{"type":"command","command":OLD}]}]}}`,
			`{"hooks":{"UserPromptSubmit":[{"hooks":[` + mine + `]}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, _ := sessionHome(t)
			h := newHarness(t)
			script := oldInstall(t, home, tc.baseDir)
			write(t, skillFile(home, filepath.FromSlash(tc.skills), "SKILL.md"), "the onecli skill")
			settings := filepath.Join(home, filepath.FromSlash(tc.settings))
			write(t, settings, strings.ReplaceAll(tc.before, "OLD", string(mustJSON(t, "bash "+script))))
			f := h.factory()
			removeOldGatewaySetup(f.Printer())

			data, err := os.ReadFile(settings)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := canonicalJSON(t, data), canonicalJSON(t, []byte(tc.after)); got != want {
				t.Fatalf("settings = %s, want %s", got, want)
			}
			for _, gone := range []string{script, filepath.Join(home, tc.baseDir, "hooks"), filepath.Join(home, tc.baseDir, "skills", "onecli-gateway")} {
				if exists(gone) {
					t.Errorf("%s stays", gone)
				}
			}
			if !strings.Contains(h.stderr.String(), "from "+tc.agent+":") {
				t.Fatalf("stderr %q", h.stderr)
			}
		})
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
	write(t, skillFile(home, ".cursor", "SKILL.md"), "the onecli skill")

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
// A person is told, so they can take the entry out.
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
	if got := h.stderr.String(); !strings.Contains(got, "could not take the old OneCLI hook out of "+hooks) || !strings.Contains(got, "by hand") {
		t.Fatalf("a person was not told: stderr %q", got)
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
	if n := reads.Load(); n != int32(1+len(skill.Files)) {
		t.Fatalf("%d reads of the skill", n)
	}
	// The skill is read from the API of the session this place holds, by
	// the run and by the sync after it alike.
	if len(h.skillAPIs) == 0 || slices.ContainsFunc(h.skillAPIs, func(api string) bool { return api != h.api.sessionSrv.URL }) {
		t.Fatalf("the skill was read from %v, want %s", h.skillAPIs, h.api.sessionSrv.URL)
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

// The whole command, at a terminal: a run whose agent's skill was changed
// since the last sync says so, reads nothing, and starts the agent on the
// file that is there.
func TestRunSaysTheSkillWasChangedAndStartsTheAgent(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t).terminal()
	h.reading("# OneCLI for agents\n", nil)
	h.ok("run", "--", "sh")
	mine := filepath.Join(home, ".onecli", "skills", "onecli", "SKILL.md")
	if strings.Contains(h.stderr.String(), "does not update") {
		t.Fatalf("the first run: stderr %q", h.stderr)
	}
	write(t, mine, "my own skill")

	// Each run is a process of its own, with a syncer of its own.
	reads := h.reading("# OneCLI for agents\n", nil)
	h.ok("run", "--", "sh")
	if got := h.stderr.String(); !strings.Contains(got, "onecli does not update the OneCLI skill of other agents") || !strings.Contains(got, "delete "+mine) {
		t.Fatalf("stderr %q, want the line that names the file", got)
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("%d reads of the skill with no sync due", n)
	}
	if len(h.execed) != 2 || !slices.Contains(h.execed[1].Env, "ONECLI_SKILL_PATH="+mine) {
		t.Fatalf("run started %d commands, the last without the skill's path", len(h.execed))
	}
	if data, _ := os.ReadFile(mine); string(data) != "my own skill" {
		t.Fatalf("the skill changed: %q", data)
	}
}
