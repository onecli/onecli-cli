package cli

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/output"
)

// gatewayDetectHook is the script a run installs for Claude Code, the
// agent that takes a UserPromptSubmit hook (agentSpec.promptHook). Under
// the gateway it tells the agent, on every prompt, to load the onecli
// skill.
//
// The skill's description alone is not enough. In live runs of Claude Code
// on a task where a local tool asked for its own Google sign-in, the agent
// loaded the skill in 3 of 9 runs without this hook and in 9 of 9 with it:
// without it, the agent mostly told its person to sign the tool in.
//
//go:embed hook_gateway_detect.sh
var gatewayDetectHook string

// The hook script, as a run installs it under an agent's config folder.
const (
	hookScript = "onecli_gateway_detect.sh"
	// hookMark is in the first lines of every version of the script: how a
	// run knows the script is its own.
	hookMark = "OneCLI gateway detection hook"
)

// hookScriptPath is where the hook script of the agent whose config folder
// is baseDir is kept, under home.
func hookScriptPath(home, baseDir string) string {
	return filepath.Join(home, baseDir, "hooks", "UserPromptSubmit", hookScript)
}

// maybeInstallGatewayHook installs the gateway detection hook script for
// agent a and registers it in its settings.json, so the agent knows the
// gateway is active without running any visible check. A script of an
// older version, which named the old onecli-gateway skill, is written
// again. The hook tells the agent to load the onecli skill, so it is
// installed only when that skill is in the agent's skills folder: a run
// that could not put it there has said so (see ensureSkill).
func maybeInstallGatewayHook(out *output.Printer, a agentSpec) {
	home, err := os.UserHomeDir()
	if err != nil || !hasOneSkill(home, a.syncedSkillsDir()) {
		return
	}

	hookPath := hookScriptPath(home, a.baseDir)
	existing, err := os.ReadFile(hookPath) //nolint:gosec // a fixed path under the home folder
	if err != nil || !bytes.Equal(existing, []byte(gatewayDetectHook)) {
		err := os.MkdirAll(filepath.Dir(hookPath), 0o750)
		if err == nil {
			err = os.WriteFile(hookPath, []byte(gatewayDetectHook), 0o755) //nolint:gosec // a script the agent runs
		}
		if err != nil {
			out.Stderr(fmt.Sprintf("onecli: could not write the gateway hook to %s (%v), so %s may not load the onecli skill on its own.",
				hookPath, err, a.agentName))
			return
		}
	}

	settings := filepath.Join(home, a.baseDir, "settings.json")
	changed, err := registerUserPromptHook(settings, "bash "+hookPath)
	switch {
	case err != nil:
		out.Stderr(fmt.Sprintf("onecli: could not register the gateway hook in %s (%v), so %s may not load the onecli skill on its own.",
			settings, err, a.agentName))
	case changed:
		out.Stderr(fmt.Sprintf("onecli: installed gateway hook for %s.", a.agentName))
	}
}

// registerUserPromptHook adds a UserPromptSubmit command hook to a Claude
// Code-style settings file (see editPromptHooks), and reports whether it
// changed the file. A command already registered is left as it is.
func registerUserPromptHook(path, hookCommand string) (bool, error) {
	return editPromptHooks(path, func(entries []json.RawMessage) ([]json.RawMessage, bool, error) {
		for _, entry := range entries {
			if slices.ContainsFunc(hooksOf(entry), func(h json.RawMessage) bool { return commandOf(h) == hookCommand }) {
				return entries, false, nil
			}
		}
		ours, err := rawJSON(promptEntry{Hooks: []commandHook{{Type: "command", Command: hookCommand}}})
		return append(entries, ours), err == nil, err
	})
}

// promptEntry is a UserPromptSubmit entry as a run writes it: an empty
// matcher, and its hooks.
type promptEntry struct {
	Matcher string        `json:"matcher"`
	Hooks   []commandHook `json:"hooks"`
}

// commandHook is a hook that runs a command.
type commandHook struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// unregisterOldHook takes the old hook's entries out of a Claude
// Code-style settings file (see editPromptHooks), and reports whether it
// changed the file. A missing file, and one that does not name the script,
// are not parsed or written at all.
func unregisterOldHook(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !bytes.Contains(data, []byte(hookScript))) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return editPromptHooks(path, func(entries []json.RawMessage) ([]json.RawMessage, bool, error) {
		kept := make([]json.RawMessage, 0, len(entries))
		changed := false
		for _, entry := range entries {
			inner := hooksOf(entry)
			rest := slices.DeleteFunc(slices.Clone(inner), func(h json.RawMessage) bool { return isOldHookCommand(commandOf(h)) })
			switch {
			case len(rest) == len(inner):
				kept = append(kept, entry)
				continue
			case len(rest) > 0:
				// The entry keeps every other key and hook as written.
				var e map[string]json.RawMessage
				if err := json.Unmarshal(entry, &e); err != nil {
					return nil, false, err
				}
				raw, err := rawJSON(rest)
				if err != nil {
					return nil, false, err
				}
				e["hooks"] = raw
				if entry, err = rawJSON(e); err != nil {
					return nil, false, err
				}
				kept = append(kept, entry)
			}
			// An entry that held only the old hook goes whole.
			changed = true
		}
		return kept, changed, nil
	})
}

// isOldHookCommand reports whether cmd is the command the old hook was
// registered with: "bash <path>/onecli_gateway_detect.sh".
func isOldHookCommand(cmd string) bool {
	script, isBash := strings.CutPrefix(cmd, "bash ")
	// The path may hold spaces: it is under the home folder.
	return isBash && filepath.Base(script) == hookScript
}

// editPromptHooks changes the UserPromptSubmit entries of the Claude
// Code-style settings file at path ({"hooks": {"UserPromptSubmit": [...]}}).
// edit gets the entries, each as written, and returns them, and whether it
// changed them; the file is written only then. Every other key, event and
// hook stays as written, numbers too, and the file keeps its mode. A list
// left empty is taken out, and so is a hooks key left empty. A missing
// file reads as {}. A file that is not one JSON object, or whose hooks are
// not an object of lists, is an error, and stays as it is: a settings file
// is not only ours.
func editPromptHooks(path string, edit func(entries []json.RawMessage) ([]json.RawMessage, bool, error)) (bool, error) {
	settings := map[string]json.RawMessage{}
	mode := fs.FileMode(0o600)
	data, err := os.ReadFile(path) //nolint:gosec // a fixed path under the home folder
	switch {
	case err == nil:
		if err := decodeSettings(data, &settings); err != nil {
			return false, err
		}
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, err
	}

	var hooks map[string]json.RawMessage
	if err := unmarshalSet(settings["hooks"], &hooks); err != nil {
		return false, fmt.Errorf("hooks: %w", err)
	}
	var entries []json.RawMessage
	if err := unmarshalSet(hooks["UserPromptSubmit"], &entries); err != nil {
		return false, fmt.Errorf("hooks.UserPromptSubmit: %w", err)
	}
	entries, changed, err := edit(entries)
	if err != nil || !changed {
		return false, err
	}
	if hooks == nil {
		hooks = map[string]json.RawMessage{}
	}
	if err := setOrDelete(hooks, "UserPromptSubmit", entries, len(entries) == 0); err != nil {
		return false, err
	}
	if err := setOrDelete(settings, "hooks", hooks, len(hooks) == 0); err != nil {
		return false, err
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, buf.Bytes(), mode); err != nil {
		return false, err
	}
	return true, nil
}

// decodeSettings reads data as one JSON object into settings, each key as
// written. An empty file, and a null, are {}. Anything after the object (a
// comment, a second object) makes it not JSON: written back, it would be
// lost.
func decodeSettings(data []byte, settings *map[string]json.RawMessage) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(settings); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more follows the settings object")
	}
	if *settings == nil {
		*settings = map[string]json.RawMessage{}
	}
	return nil
}

// unmarshalSet reads raw into v when it holds a value: a key that is not
// there, and a null, leave v as it is.
func unmarshalSet[T any](raw json.RawMessage, v *T) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

// setOrDelete puts v under key in m, or takes key out when v is empty.
func setOrDelete[T any](m map[string]json.RawMessage, key string, v T, empty bool) error {
	if empty {
		delete(m, key)
		return nil
	}
	raw, err := rawJSON(v)
	if err != nil {
		return err
	}
	m[key] = raw
	return nil
}

// rawJSON is v as JSON, as a settings file holds it: "<" and ">" as they
// are, not escaped for HTML.
func rawJSON[T any](v T) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// hooksOf is the hooks of one UserPromptSubmit entry, each as written, or
// none when the entry has no list of them.
func hooksOf(entry json.RawMessage) []json.RawMessage {
	var e struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(entry, &e) != nil {
		return nil
	}
	return e.Hooks
}

// commandOf is the command of one hook of a UserPromptSubmit entry, or "".
func commandOf(hook json.RawMessage) string {
	var h struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(hook, &h) != nil {
		return ""
	}
	return h.Command
}
