package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// An agent with no login of its own sends no model call, so the gateway
// has nothing to put the vault's credential on: in a sandbox, Claude Code
// says "Not logged in" and Codex "Not logged in" too. Connect gives each
// agent that is set up here a stand-in login, for the model services its
// session holds. A stand-in is a fixed, public value and never a
// credential: the gateway replaces it on every call. An agent that has a
// login of its own keeps it, and disconnect takes the stand-ins out again.

// agentLogin is one agent connect gave a stand-in login, and the file it
// is in.
type agentLogin struct {
	Agent string `json:"agent"`
	File  string `json:"file"`
}

const (
	// claudeTokenVar is the variable Claude Code reads a bearer token
	// from. Unlike ANTHROPIC_API_KEY, it asks the person nothing at the
	// first start.
	claudeTokenVar = "ANTHROPIC_AUTH_TOKEN"

	// claudeTokenPlaceholder stands in for Claude Code's token.
	claudeTokenPlaceholder = "onecli-gateway-placeholder"

	llmKeyKind        = "llm_key"
	anthropicProvider = "anthropic"
	openAIProvider    = "openai"
)

// claudeLoginVars are the variables that give Claude Code a login, or
// send it somewhere else for one: a key or a token, another API address,
// a cloud provider's own sign-in, or another config folder than the one
// read here. With any of them set, Claude Code is left as it is.
var claudeLoginVars = []string{
	"ANTHROPIC_API_KEY", claudeTokenVar, "CLAUDE_CODE_OAUTH_TOKEN",
	"ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CONFIG_DIR",
}

// claudeManagedSettings names the files an organization sets Claude Code
// up with on this system. A variable, so a test is not ruled by the
// machine it runs on.
var claudeManagedSettings = func() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Library/Application Support/ClaudeCode/managed-settings.json"}
	case "windows":
		return []string{`C:\Program Files\ClaudeCode\managed-settings.json`, `C:\ProgramData\ClaudeCode\managed-settings.json`}
	default:
		return []string{"/etc/claude-code/managed-settings.json"}
	}
}

// modelProviders are the providers whose model keys the services hold.
func modelProviders(services []sessionapi.Service) map[string]bool {
	found := map[string]bool{}
	for _, s := range services {
		if s.Kind == llmKeyKind && s.App != nil {
			found[*s.App] = true
		}
	}
	return found
}

// claudeHasLogin reports whether Claude Code under home has a login of its
// own: one of claudeLoginVars in the environment or in its settings, a
// helper that prints a key, settings an organization manages, its stored
// credentials, or the account its state file names (where the credentials
// are in the system's keychain).
// Settings or a state file that cannot be read count as a login: connect
// then leaves Claude Code as it is.
func claudeHasLogin(home string, getenv func(string) string) bool {
	for _, name := range claudeLoginVars {
		if getenv(name) != "" {
			return true
		}
	}
	// Settings an organization manages can name a key helper or a
	// provider. They are not read here: where there are any, Claude Code
	// is left as it is.
	for _, path := range claudeManagedSettings() {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	dir := filepath.Join(home, ".claude")
	if _, err := os.Stat(filepath.Join(dir, ".credentials.json")); err == nil {
		return true
	}
	settings, err := readSettings(filepath.Join(dir, "settings.json"))
	if err != nil {
		return true
	}
	if _, ok := settings["apiKeyHelper"]; ok {
		return true
	}
	env, _ := settings["env"].(map[string]any)
	for _, name := range claudeLoginVars {
		if v, ok := env[name]; ok && v != claudeTokenPlaceholder {
			return true
		}
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json")) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	var state struct {
		OAuthAccount  json.RawMessage `json:"oauthAccount"`
		PrimaryAPIKey string          `json:"primaryApiKey"`
	}
	if json.Unmarshal(data, &state) != nil {
		return true
	}
	account := bytes.TrimSpace(state.OAuthAccount)
	return state.PrimaryAPIKey != "" || (len(account) > 0 && !bytes.Equal(account, []byte("null")))
}

// claudeNeedsLogin reports whether agent is Claude Code with no login of
// its own, given the environment env it starts with. A run then gives it
// the stand-in token in its environment: with none, Claude Code says "Not
// logged in" and sends nothing for the gateway to put the vault's
// credential on.
func claudeNeedsLogin(agent string, env []string) bool {
	if agent != "claude" {
		return false
	}
	home, err := os.UserHomeDir()
	return err == nil && !claudeHasLogin(home, func(name string) string { return envLookup(env, name) })
}

// isDir reports whether path is a folder.
func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// giveAgentLogins gives each agent set up under home a stand-in login for
// the model services the session of token holds, and returns the ones it
// gave. proxyURL is the session's proxy, for an agent that reads its proxy
// from its own config. An agent's folder is never made here, and a login
// of the agent's own is never replaced. A failure never loses the session:
// it is returned as a warning to show.
func giveAgentLogins(ctx context.Context, client *sessionapi.Client, token, proxyURL, home string, getenv func(string) string) ([]agentLogin, string) {
	services, err := client.Services(ctx, token)
	if err != nil {
		return nil, "could not read the session's services, so no agent was given a stand-in login for its model: " + err.Error() +
			". The session is connected. Run 'onecli disconnect' and 'onecli connect' to try again"
	}
	holds := modelProviders(services)
	var given []agentLogin
	var failed []string
	note := func(agent, file string, done bool, err error) {
		switch {
		case err != nil:
			failed = append(failed, agent+" ("+err.Error()+")")
		case done:
			given = append(given, agentLogin{Agent: agent, File: file})
		}
	}
	if holds[anthropicProvider] {
		if path := claudeSettingsPath(); path != "" && !claudeHasLogin(home, getenv) {
			err := setSettingsEnv(path, [][2]string{{claudeTokenVar, claudeTokenPlaceholder}})
			note("Claude Code", path, err == nil, err)
		}
		if dir := filepath.Join(home, ".jcode"); isDir(dir) {
			path := filepath.Join(dir, "auth.json")
			done, err := createJcodeAuthStub(dir)
			note("jcode", path, done, err)
		}
	}
	if holds[openAIProvider] {
		if dir := filepath.Join(home, ".codex"); isDir(dir) {
			path := filepath.Join(dir, "auth.json")
			done, err := writeCodexAuth(ctx, nil, path)
			sent := false
			if err == nil && codexHoldsStandIn(path) {
				sent, err = setCodexProxy(filepath.Join(dir, "config.toml"), proxyURL)
			}
			note("Codex", path, done != "" || sent, err)
		}
	}
	if len(failed) == 0 {
		return given, ""
	}
	return given, "could not give a stand-in login for its model to " + strings.Join(failed, ", ") + ". The session is connected"
}

// codexHoldsStandIn reports whether the auth.json at path is the stand-in
// login, not one of the person's own.
func codexHoldsStandIn(path string) bool {
	held, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil {
		return false
	}
	builtIn, err := builtInCodexAuth()
	if err != nil {
		return false
	}
	return codexAuthIn(held).Tokens == codexAuthIn(builtIn).Tokens
}

// setCodexProxy points Codex at the session's proxy in its config.toml,
// which is where Codex reads a proxy from, and reports whether it wrote
// it. A proxy the person set is left. The proxy holds the session's token,
// so the file is made private (see writePrivateInPlace).
func setCodexProxy(path, proxyURL string) (bool, error) {
	if proxyURL == "" {
		return false, nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	updated, status := upsertGatewayProxyURL(string(data), proxyURL)
	if status == proxyURLCurrent || status == proxyURLForeign {
		return false, nil
	}
	err = writePrivateInPlace(path, []byte(updated))
	return err == nil, err
}

// removeJcodeStandIn takes the stand-in login out of jcode's auth.json at
// path, and reports whether it did. jcode writes the file again as it uses
// it (it adds the account's address), so the login is known by its token,
// not by the file's bytes. The file goes when nothing else is in it. A
// login of the person's own, of Anthropic or of another provider, stays.
func removeJcodeStandIn(path string) bool {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil {
		return false
	}
	// Every account is kept as its own bytes: what is not the stand-in is
	// written back exactly as it was read.
	var file map[string]json.RawMessage
	var accounts []json.RawMessage
	if json.Unmarshal(data, &file) != nil || json.Unmarshal(file["anthropic_accounts"], &accounts) != nil {
		return false
	}
	standIn := "sk-ant-oat01-" + gatewayManagedToken
	kept := make([]json.RawMessage, 0, len(accounts))
	labels := map[string]bool{}
	for _, raw := range accounts {
		var a jcodeAnthropicAccount
		if json.Unmarshal(raw, &a) == nil && a.Access == standIn {
			labels[a.Label] = true
			continue
		}
		kept = append(kept, raw)
	}
	if len(kept) == len(accounts) {
		return false
	}
	var active string
	if json.Unmarshal(file["active_anthropic_account"], &active) == nil && labels[active] {
		delete(file, "active_anthropic_account")
	}
	delete(file, "anthropic_accounts")
	if len(kept) == 0 && len(file) == 0 {
		return os.Remove(path) == nil
	}
	if len(kept) > 0 {
		if file["anthropic_accounts"], err = json.Marshal(kept); err != nil {
			return false
		}
	}
	out, err := json.MarshalIndent(file, "", "  ")
	return err == nil && writePrivateInPlace(path, append(out, '\n')) == nil
}

// undoAgentLogins removes the stand-in logins under home that are still
// as they were written: Claude Code's token (with the session's values,
// see undoAgentSettings), and the auth.json of jcode and of Codex. A login
// someone changed since, or made themselves, is left. It returns the
// files it changed.
func undoAgentLogins(home string) []string {
	var changed []string
	if path := filepath.Join(home, ".jcode", "auth.json"); removeJcodeStandIn(path) {
		changed = append(changed, path)
	}
	if path := filepath.Join(home, ".codex", "auth.json"); codexHoldsStandIn(path) {
		if os.Remove(path) == nil {
			changed = append(changed, path)
		}
	}
	return changed
}
