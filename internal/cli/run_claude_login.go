package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Claude Code checks for a login of its own before it sends anything. On a
// machine where nobody signed it in (a sandbox, a server) it stops at
// "Not logged in · Please run /login", so no call reaches the gateway and
// the person is sent to the wrong fix: the key belongs in their vault.
//
// For such a machine `onecli run -- claude` hands Claude Code a
// placeholder sign-in, so every call goes out through the gateway, which
// puts the vault's Claude subscription or Anthropic API key on it. A machine where Claude Code has a
// login is left exactly as it is.

// claudeOwnLoginEnv are the variables that give Claude Code a login or a
// provider of its own. Any of them set means: leave it alone.
var claudeOwnLoginEnv = []string{
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY",
}

// claudePaths are where Claude Code keeps its state: the config folder and
// the state file beside it, or both under CLAUDE_CONFIG_DIR.
func claudePaths(env []string, home string) (dir, state string) {
	if custom := firstEnv(env, "CLAUDE_CONFIG_DIR"); custom != "" {
		return custom, filepath.Join(custom, ".claude.json")
	}
	return filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json")
}

// firstEnv is the first value of key in a KEY=value list, as getenv reads it.
func firstEnv(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

// claudeHasOwnLogin reports whether Claude Code can sign in by itself here.
// When that cannot be told, the answer is yes: a login is never replaced.
func claudeHasOwnLogin(env []string, home string) bool {
	for _, key := range claudeOwnLoginEnv {
		if firstEnv(env, key) != "" {
			return true
		}
	}
	dir, state := claudePaths(env, home)
	if _, err := os.Stat(filepath.Join(dir, ".credentials.json")); err == nil {
		return true
	}
	for _, probe := range []struct {
		path string
		keys []string
	}{
		{state, []string{"oauthAccount", "primaryApiKey"}},
		{filepath.Join(dir, "settings.json"), []string{"apiKeyHelper"}},
	} {
		fields, err := readJSONObject(probe.path)
		if err != nil {
			return true
		}
		for _, key := range probe.keys {
			if value, ok := fields[key]; ok && string(value) != "null" {
				return true
			}
		}
	}
	return false
}

// readJSONObject reads a JSON object file. A missing file is an empty one.
func readJSONObject(path string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(path) //nolint:gosec // Claude Code's own state file under the person's home
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(data))) == 0 {
		return fields, nil
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// claudeTokenPlaceholder stands in for a Claude sign-in. It is never a
// real token: the gateway replaces it on each call.
const claudeTokenPlaceholder = "onecli-gateway-placeholder"

// claudeGatewayLogin prepares Claude Code to run with no login of its own.
// It returns the environment to start it with: where Claude Code has a
// login, nothing is touched.
//
// The placeholder goes in CLAUDE_CODE_OAUTH_TOKEN, not ANTHROPIC_API_KEY.
// Claude Code then sends "Authorization: Bearer", which the gateway can
// replace with a Claude subscription token or swap for an API key, so both
// kinds of vault item work. It also asks no "use this API key?" question.
func claudeGatewayLogin(env []string, home string) []string {
	if claudeHasOwnLogin(env, home) {
		return env
	}
	return ensureEnv(env, "CLAUDE_CODE_OAUTH_TOKEN", claudeTokenPlaceholder)
}
