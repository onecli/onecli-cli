package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/skill"
)

// runSkillTimeout bounds how long a run waits for the skill before it
// starts the agent without it.
const runSkillTimeout = 8 * time.Second

// otherAgentsSkillDir is the folder, relative to the home folder, a run
// keeps the skill under for an agent this CLI does not know. The agent
// finds the skill file by ONECLI_SKILL_PATH.
const otherAgentsSkillDir = ".onecli"

// ensureSkill makes sure the OneCLI skill is where the agent a run starts
// reads its skills, before it starts (see skill.Syncer.Ensure), and
// returns the skill file's path, or "" when there is none. For an agent
// this CLI does not know, that is under ~/.onecli.
//
// A person who turned the skill off ('onecli config set skill off') gets
// none written. A skill that cannot be read never stops the run: the agent
// starts without it, and a person is told.
func (f *Factory) ensureSkill(ctx context.Context, out *output.Printer, a agentSpec, known bool) string {
	if config.SkillMode() == skill.Off {
		return ""
	}
	s, err := f.Skills()
	if err != nil {
		return ""
	}
	agent := skill.Agent{Name: "other agents", Dir: otherAgentsSkillDir}
	if known {
		agent = skill.Agent{Name: a.agentName, Dir: a.syncedSkillsDir(), Found: a.ownDir}
	}
	ctx, cancel := context.WithTimeout(ctx, runSkillTimeout)
	defer cancel()
	path, err := s.Ensure(ctx, agent)
	if path == "" {
		why := ""
		if err != nil {
			why = ": " + err.Error()
		}
		out.Stderr("onecli: could not put the OneCLI skill in place, so the agent starts without it" + why)
	}
	return path
}

// What older versions of onecli run installed, so an agent under the
// gateway knew how to work: a second skill, which the hook told the agent
// to load. The one OneCLI skill replaces it, and the hook names that one.
const (
	oldSkillName = "onecli-gateway"
	oldSkillMark = "---\nname: " + oldSkillName + "\n"
	// oldUniversalSkill is where the old skill was kept for an agent the
	// CLI did not know, relative to the home folder.
	oldUniversalSkill = ".onecli/skills/gateway.md"
	// oldCodexHooks is the hooks file an earlier version registered the
	// hook in for Codex, relative to the home folder.
	oldCodexHooks = ".codex/hooks.json"
)

// removeOldGatewaySetup takes the old skill out of every known agent's
// config folder, and tells a person once when it did. It touches only what
// onecli wrote: a skill file that starts as the old one did, the hook
// script by its own first lines, and a hook entry whose command runs that
// script. Everything else in a settings file stays.
//
// The hook follows the agent. One that takes the hook keeps its entry, and
// a script of an older version is written again here, for every such
// agent and not only the one this run starts: the old script told the
// agent to load the skill this just removed. An agent that takes no hook
// (Codex once had one) loses the entry and then the script: an entry left
// pointing at a missing script would fail on every prompt.
func removeOldGatewaySetup(out *output.Printer) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	var cleaned []string
	for _, known := range supportedAgents {
		a := known.spec
		did := false
		script := hookScriptPath(home, a.baseDir)
		if a.skipHook {
			registrations := []string{filepath.Join(a.baseDir, "settings.json")}
			if a.nativeProxyConfig == ".codex" {
				registrations = append(registrations, filepath.FromSlash(oldCodexHooks))
			}
			entriesGone := true
			for _, rel := range registrations {
				changed, err := unregisterOldHook(filepath.Join(home, rel))
				if err != nil {
					// A settings file that cannot be read as JSON is left as
					// it is, and so is the script its entry may still run.
					entriesGone = false
				}
				did = did || changed
			}
			if entriesGone && removeOwned(script, hookMark, 2) {
				did = true
			}
		} else {
			refreshOwned(script, hookMark, gatewayDetectHook)
		}
		if removeOwned(filepath.Join(home, a.baseDir, "skills", oldSkillName, "SKILL.md"), oldSkillMark, 1) {
			did = true
		}
		if did {
			cleaned = append(cleaned, a.agentName)
		}
	}
	removeOwned(filepath.Join(home, filepath.FromSlash(oldUniversalSkill)), oldSkillMark, 1)
	if len(cleaned) > 0 {
		out.Stderr(fmt.Sprintf("onecli: removed the old %s setup from %s: the onecli skill replaces it.",
			oldSkillName, strings.Join(cleaned, ", ")))
	}
}

// refreshOwned writes text to the file at path when the file is there, its
// text holds mark near its start, and it differs. A file of another text,
// and a missing one, stay as they are.
func refreshOwned(path, mark, text string) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	if err != nil || bytes.Equal(data, []byte(text)) || !bytes.Contains(headOf(data), []byte(mark)) {
		return
	}
	mode := fs.FileMode(0o755)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	_ = os.WriteFile(path, []byte(text), mode) //nolint:gosec // the mode the script had
}

// headOf is the start of data, where a file onecli wrote says so.
func headOf(data []byte) []byte {
	if len(data) > 512 {
		return data[:512]
	}
	return data
}

// removeOwned removes the file at path when its text holds mark near its
// start, then up to parents of the folders above it that this left empty,
// and reports whether it removed the file. A file of another text stays.
func removeOwned(path, mark string, parents int) bool {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	if err != nil {
		return false
	}
	if !bytes.Contains(headOf(data), []byte(mark)) {
		return false
	}
	if err := os.Remove(path); err != nil {
		return false
	}
	dir := filepath.Dir(path)
	for range parents {
		// Remove fails on a folder that still holds something.
		if os.Remove(dir) != nil {
			break
		}
		dir = filepath.Dir(dir)
	}
	return true
}

// unregisterOldHook takes the old hook's entries out of a Claude
// Code-style hook registration file ({"hooks": {"UserPromptSubmit":
// [...]}}), and reports whether it changed the file. Every other key,
// event and hook stays. A file that does not name the script is not
// parsed or written at all. A file that is not JSON is an error, and
// stays as it is.
func unregisterOldHook(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if !bytes.Contains(data, []byte(hookScript)) {
		return false, nil
	}
	// Numbers are kept as written: a settings file is not only ours.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var settings map[string]any
	if err := dec.Decode(&settings); err != nil {
		return false, err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	entries, _ := hooks["UserPromptSubmit"].([]any)
	kept := make([]any, 0, len(entries))
	changed := false
	for _, entry := range entries {
		e, _ := entry.(map[string]any)
		inner, isList := e["hooks"].([]any)
		if !isList {
			kept = append(kept, entry)
			continue
		}
		rest := make([]any, 0, len(inner))
		for _, h := range inner {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); isOldHookCommand(cmd) {
				changed = true
				continue
			}
			rest = append(rest, h)
		}
		switch {
		case len(rest) == len(inner):
			kept = append(kept, entry)
		case len(rest) > 0:
			e["hooks"] = rest
			kept = append(kept, e)
		}
		// An entry that held only the old hook goes whole.
	}
	if !changed {
		return false, nil
	}
	if len(kept) > 0 {
		hooks["UserPromptSubmit"] = kept
	} else {
		delete(hooks, "UserPromptSubmit")
		if len(hooks) == 0 {
			delete(settings, "hooks")
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return false, err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(path, buf.Bytes(), mode); err != nil {
		return false, err
	}
	return true, nil
}

// isOldHookCommand reports whether cmd is the command the old hook was
// registered with: "bash <path>/onecli_gateway_detect.sh".
func isOldHookCommand(cmd string) bool {
	script, isBash := strings.CutPrefix(cmd, "bash ")
	// The path may hold spaces: it is under the home folder.
	return isBash && filepath.Base(script) == hookScript
}
