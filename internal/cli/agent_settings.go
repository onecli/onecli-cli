package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// readSettings reads a JSON settings file, or an empty one when missing.
func readSettings(path string) (map[string]any, error) {
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return settings, nil
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, errors.New("the file is not plain JSON; it was left as it is")
	}
	if settings == nil {
		return nil, errors.New("the file is not a JSON object. It was left as it is")
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	// In place, private first: the file may be a link into a person's
	// dotfiles folder, and the link stays (see writePrivateInPlace).
	return writePrivateInPlace(path, append(data, '\n'))
}

// setSettingsEnv puts pairs into the "env" object of a settings file,
// keeping every other key.
func setSettingsEnv(path string, pairs [][2]string) error {
	settings, err := readSettings(path)
	if err != nil {
		return err
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	for _, kv := range pairs {
		env[kv[0]] = kv[1]
	}
	settings["env"] = env
	return writeSettings(path, settings)
}

// unsetSettingsEnv removes from the "env" object each key that still holds
// the value connect wrote. A value someone changed since is left. Reports
// whether the file changed.
func unsetSettingsEnv(path string, pairs [][2]string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	env, _ := settings["env"].(map[string]any)
	changed := false
	for _, kv := range pairs {
		if v, ok := env[kv[0]].(string); ok && v == kv[1] {
			delete(env, kv[0])
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if len(env) == 0 {
		delete(settings, "env")
	}
	return true, writeSettings(path, settings)
}

// claudeSettingsPath is the settings file connect writes, only when
// Claude Code's config folder exists. Connect never creates the folder of
// an agent that has not been set up here.
func claudeSettingsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".claude")
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	return filepath.Join(dir, "settings.json")
}

// addConnectSettingsFile names the settings connect would write, for a
// dry run's list of files. It makes no folder or file.
func addConnectSettingsFile(files map[string]any) {
	if path := claudeSettingsPath(); path != "" {
		files["settings"] = path
	}
}

// undoAgentSettings takes this session's values out of Claude Code's
// settings, and undoes the proxy lines run wrote in other agents' config.
// A value someone changed since is left. The skill belongs to no session,
// and stays installed.
func undoAgentSettings(home string, pairs [][2]string) []string {
	var changed []string
	if len(pairs) > 0 {
		settings := filepath.Join(home, ".claude", "settings.json")
		if ok, err := unsetSettingsEnv(settings, pairs); err == nil && ok {
			changed = append(changed, settings)
		}
	}
	return append(changed, undoRunConfig(home)...)
}
