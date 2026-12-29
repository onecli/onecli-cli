package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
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
		return nil, errors.New("the file is not plain JSON. It was left as it is")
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
// keeping every other key. Then git gets the rewrites of GitHub's SSH
// addresses after any git settings the object already passes, as agent.env
// adds them (sessionenv.GitConfigPairs): Claude Code started without
// agent.env, such as from an editor, still sends SSH remotes through the
// gateway. The object's values are fixed, so they take the place of git
// settings a shell passes the same way.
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
	for _, kv := range sessionenv.GitConfigPairs(settingValue(env)) {
		env[kv[0]] = kv[1]
	}
	settings["env"] = env
	return writeSettings(path, settings)
}

// unsetSettingsEnv removes from the "env" object each key that still holds
// the value connect wrote, and the git rewrites while they are as connect
// left them (sessionenv.GitConfigUndo). A value someone changed since is
// left. Reports whether the file changed.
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
	if remove, count, ok := sessionenv.GitConfigUndo(settingValue(env)); ok {
		for _, key := range remove {
			delete(env, key)
		}
		if count == "" {
			delete(env, "GIT_CONFIG_COUNT")
		} else {
			env["GIT_CONFIG_COUNT"] = count
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	if len(env) == 0 {
		delete(settings, "env")
	}
	return true, writeSettings(path, settings)
}

// settingValue reads a settings "env" object as getenv reads an
// environment: a value that is not a string is taken as unset.
func settingValue(env map[string]any) func(string) string {
	return func(key string) string {
		v, _ := env[key].(string)
		return v
	}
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
// dry run's list of files, and the agents it would give a stand-in login:
// each only when the session holds a model key of its provider. It makes no
// folder or file.
func addConnectSettingsFile(files map[string]any, getenv func(string) string) {
	if path := claudeSettingsPath(); path != "" {
		files["settings"] = path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	var logins []agentLogin
	for _, a := range agentsWithNoLogin(home, getenv) {
		logins = append(logins, a.agentLogin)
	}
	if len(logins) > 0 {
		files["agent_logins"] = logins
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
	return append(changed, undoRunConfig(home, false)...)
}
