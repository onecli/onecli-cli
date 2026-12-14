package cli

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/onecli/onecli-cli/v3/internal/output"
)

// gatewayDetectHook is the script a run installs for an agent that takes a
// Claude Code-style UserPromptSubmit hook. Under the gateway it tells the
// agent, on every prompt, to load the onecli skill.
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
		if err := os.MkdirAll(filepath.Dir(hookPath), 0o750); err != nil {
			return
		}
		if err := os.WriteFile(hookPath, []byte(gatewayDetectHook), 0o755); err != nil { //nolint:gosec // a script the agent runs
			return
		}
	}

	changed, err := registerUserPromptHook(filepath.Join(home, baseDir, "settings.json"), "bash "+hookPath)
	if err != nil || !changed {
		return
	}
	out.Stderr(fmt.Sprintf("onecli: installed gateway hook for %s.", agentName))
}

// registerUserPromptHook adds a UserPromptSubmit command hook to a Claude
// Code-style hook registration JSON file ({"hooks": {"UserPromptSubmit":
// [...]}}), preserving all other keys and hook events. Returns whether the
// file was changed; already-registered commands are left untouched.
func registerUserPromptHook(registrationPath, hookCommand string) (bool, error) {
	settings := make(map[string]any)
	data, readErr := os.ReadFile(registrationPath) //nolint:gosec // a fixed path under the home folder
	if readErr == nil && len(data) > 0 {
		// Numbers are kept as written: a settings file is not only ours.
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&settings); err != nil {
			return false, err
		}
	}

	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = make(map[string]any)
	}

	entries, _ := hooks["UserPromptSubmit"].([]any)

	// Check if our hook is already registered.
	for _, entry := range entries {
		e, _ := entry.(map[string]any)
		innerHooks, _ := e["hooks"].([]any)
		for _, h := range innerHooks {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); cmd == hookCommand {
				return false, nil
			}
		}
	}

	// Add our hook entry.
	entries = append(entries, map[string]any{
		"matcher": "",
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": hookCommand,
			},
		},
	})
	hooks["UserPromptSubmit"] = entries
	settings["hooks"] = hooks

	if err := os.MkdirAll(filepath.Dir(registrationPath), 0o750); err != nil {
		return false, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(settings); err != nil {
		return false, err
	}
	mode := fs.FileMode(0o600)
	if fi, err := os.Stat(registrationPath); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.WriteFile(registrationPath, buf.Bytes(), mode); err != nil {
		return false, err
	}
	return true, nil
}
