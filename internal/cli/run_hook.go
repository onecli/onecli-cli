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

// maybeInstallGatewayHook installs the gateway detection hook script and
// registers it in the agent's settings.json, so the agent knows the gateway
// is active without running any visible check. A script of an older
// version, which named the old onecli-gateway skill, is written again.
func maybeInstallGatewayHook(out *output.Printer, agentName, baseDir string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}

	hookPath := hookScriptPath(home, baseDir)
	existing, err := os.ReadFile(hookPath) //nolint:gosec // a fixed path under the home folder
	if err != nil || !bytes.Equal(existing, []byte(gatewayDetectHook)) {
		err := os.MkdirAll(filepath.Dir(hookPath), 0o750)
		if err == nil {
			err = os.WriteFile(hookPath, []byte(gatewayDetectHook), 0o755) //nolint:gosec // a script the agent runs
		}
		if err != nil {
			out.Stderr(fmt.Sprintf("onecli: could not write the gateway hook to %s (%v), so %s may not load the onecli skill on its own.",
				hookPath, err, agentName))
			return
		}
	}

	settings := filepath.Join(home, baseDir, "settings.json")
	changed, err := registerUserPromptHook(settings, "bash "+hookPath)
	switch {
	case err != nil:
		out.Stderr(fmt.Sprintf("onecli: could not register the gateway hook in %s (%v), so %s may not load the onecli skill on its own.",
			settings, err, agentName))
	case changed:
		out.Stderr(fmt.Sprintf("onecli: installed gateway hook for %s.", agentName))
	}
}

// registerUserPromptHook adds a UserPromptSubmit command hook to a Claude
// Code-style settings file (see editPromptHooks), and reports whether it
// changed the file. A command already registered is left as it is.
func registerUserPromptHook(path, hookCommand string) (bool, error) {
	return editPromptHooks(path, func(entries []any) ([]any, bool) {
		for _, entry := range entries {
			e, _ := entry.(map[string]any)
			inner, _ := e["hooks"].([]any)
			for _, h := range inner {
				if commandOf(h) == hookCommand {
					return entries, false
				}
			}
		}
		return append(entries, map[string]any{
			"matcher": "",
			"hooks":   []any{map[string]any{"type": "command", "command": hookCommand}},
		}), true
	})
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
	return editPromptHooks(path, func(entries []any) ([]any, bool) {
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
				if isOldHookCommand(commandOf(h)) {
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
		return kept, changed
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
// edit gets the entries and returns them, and whether it changed them; the
// file is written only then. Every other key, event and hook stays, numbers
// as they were written, and the file keeps its mode. A list left empty is
// taken out, and so is a hooks key left empty. A missing file reads as {}.
// A file that is not one JSON object is an error, and stays as it is: a
// settings file is not only ours.
func editPromptHooks(path string, edit func(entries []any) ([]any, bool)) (bool, error) {
	settings := map[string]any{}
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

	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	entries, _ := hooks["UserPromptSubmit"].([]any)
	entries, changed := edit(entries)
	if !changed {
		return false, nil
	}
	if len(entries) > 0 {
		hooks["UserPromptSubmit"] = entries
	} else {
		delete(hooks, "UserPromptSubmit")
	}
	if len(hooks) > 0 {
		settings["hooks"] = hooks
	} else {
		delete(settings, "hooks")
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

// decodeSettings reads data as one JSON object into settings, numbers as
// written. An empty file, and a null, are {}. Anything after the object (a
// comment, a second object) makes it not JSON: written back, it would be
// lost.
func decodeSettings(data []byte, settings *map[string]any) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(settings); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more follows the settings object")
	}
	if *settings == nil {
		*settings = map[string]any{}
	}
	return nil
}

// commandOf is the command of one hook of a UserPromptSubmit entry, or "".
func commandOf(hook any) string {
	h, _ := hook.(map[string]any)
	cmd, _ := h["command"].(string)
	return cmd
}
