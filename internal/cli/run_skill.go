package cli

import (
	"bytes"
	"context"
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

// otherAgents is where a run keeps the skill for an agent this CLI does not
// know: under ~/.onecli, where the agent finds it by ONECLI_SKILL_PATH. The
// skill sync keeps it new once a run made it (see newSkillSyncer).
var otherAgents = skill.Agent{Name: "other agents", Dir: ".onecli"}

// ensureSkill makes sure the OneCLI skill, read from the API at apiHost,
// is where the agent a run starts reads its skills, before it starts (see
// skill.Syncer.Ensure), and returns the skill file's path, or "" when there
// is none. For an agent this CLI does not know, that is under ~/.onecli.
//
// A person who turned the skill off ('onecli config set skill off') gets
// none written. A skill that cannot be read or brought up to date never
// stops the run: the agent starts with the one it has, or without one, and
// a person is told. So are they when a skill here is someone else's, which
// the sync leaves as it is: the agent starts with that one, however old
// (see noticeSkippedSkill).
func (f *Factory) ensureSkill(ctx context.Context, out *output.Printer, apiHost string, a agentSpec, known bool) string {
	if config.SkillMode() == skill.Off {
		return ""
	}
	agent := otherAgents
	if known {
		agent = skill.Agent{Name: a.agentName, Dir: a.syncedSkillsDir(), Found: a.ownDir}
	}
	s, path, err := f.putSkill(ctx, apiHost, agent)
	// The error may hold the API's own words: they are cleaned like any.
	switch {
	case path == "":
		out.Stderr("onecli: could not put the OneCLI skill in place, so the agent starts without it: " + output.Clean(fmt.Sprint(err)))
	case err != nil:
		out.Stderr("onecli: could not bring the OneCLI skill up to date, so the agent starts with the one it has: " + output.Clean(err.Error()))
	}
	if s != nil && f.personWatches() {
		noticeSkippedSkill(ctx, out, s)
	}
	return path
}

// putSkill is ensureSkill's work, given runSkillTimeout. It returns the
// syncer it used, nil when there is none for this API.
func (f *Factory) putSkill(ctx context.Context, apiHost string, agent skill.Agent) (*skill.Syncer, string, error) {
	s, err := f.Skills(apiHost)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, runSkillTimeout)
	defer cancel()
	path, err := s.Ensure(ctx, agent)
	return s, path, err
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
// The old skill goes only from an agent whose onecli skill is in its skills
// folder (see hasOneSkill): an agent with no new skill (it could not be
// read, or the skill sync is off) keeps the old one, which still works.
//
// The hook follows the agent. One that takes the hook (Claude Code) keeps
// its entry, and a script of an older version is written again here once
// the onecli skill is there for it: the old script told the agent to load
// the skill this removes, so when it cannot be written again the old skill
// stays too. An agent that takes no hook (Cursor, OpenCode and Codex once
// had one) loses the entry and then the script, whatever skill it has: an
// entry left pointing at a missing script would fail on every prompt.
func removeOldGatewaySetup(out *output.Printer) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	var cleaned []string
	for _, known := range supportedAgents {
		a := known.spec
		replaced := hasOneSkill(home, a.syncedSkillsDir())
		did, keepSkill := false, !replaced
		switch {
		case !a.promptHook:
			did = removeOldHook(out, home, a)
		case replaced:
			script := hookScriptPath(home, a.baseDir)
			if err := refreshOwned(script, hookMark, gatewayDetectHook); err != nil {
				keepSkill = true
				out.Stderr(fmt.Sprintf("onecli: could not write %s's hook script again (%v), so its old %s skill stays.",
					a.agentName, err, oldSkillName))
			}
		}
		if !keepSkill && removeOwned(filepath.Join(home, a.baseDir, "skills", oldSkillName, "SKILL.md"), oldSkillMark, 1) {
			did = true
		}
		if did {
			cleaned = append(cleaned, a.agentName)
		}
	}
	if hasOneSkill(home, otherAgents.Dir) {
		removeOwned(filepath.Join(home, filepath.FromSlash(oldUniversalSkill)), oldSkillMark, 1)
	}
	if len(cleaned) > 0 {
		out.Stderr(fmt.Sprintf("onecli: removed the old %s setup from %s: the onecli skill replaces it.",
			oldSkillName, strings.Join(cleaned, ", ")))
	}
}

// hasOneSkill reports whether the onecli skill is in the skills folder in
// dir, under home, whoever put it there.
func hasOneSkill(home, dir string) bool {
	fi, err := os.Stat(skill.Path(home, dir))
	return err == nil && fi.Mode().IsRegular()
}

// removeOldHook takes the hook an older version registered out of the
// settings of agent a, which takes no hook, then its script, and reports
// whether it removed anything. A settings file that cannot be read as JSON
// is left as it is, and so is the script its entry may still run: a person
// is told.
func removeOldHook(out *output.Printer, home string, a agentSpec) bool {
	registrations := []string{filepath.Join(a.baseDir, "settings.json")}
	if a.nativeProxyConfig == ".codex" {
		registrations = append(registrations, filepath.FromSlash(oldCodexHooks))
	}
	did, entriesGone := false, true
	for _, rel := range registrations {
		path := filepath.Join(home, rel)
		changed, err := unregisterOldHook(path)
		if err != nil {
			entriesGone = false
			out.Stderr(fmt.Sprintf("onecli: could not take the old OneCLI hook out of %s (%v): remove the entry that runs %s by hand.",
				path, err, hookScript))
		}
		did = did || changed
	}
	if entriesGone && removeOwned(hookScriptPath(home, a.baseDir), hookMark, 2) {
		did = true
	}
	return did
}

// refreshOwned writes text to the file at path when the file is there, its
// text holds mark near its start, and it differs. A file of another text,
// and a missing one, stay as they are. It fails only when it could not
// write a file of its own.
func refreshOwned(path, mark, text string) error {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if bytes.Equal(data, []byte(text)) || !bytes.Contains(headOf(data), []byte(mark)) {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), fi.Mode().Perm()) //nolint:gosec // the mode the script had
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
