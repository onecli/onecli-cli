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
	"slices"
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

	// chatGPTHost is the host a ChatGPT sign-in is used on. Codex calls it
	// when its login is a ChatGPT one, and api.openai.com with a key.
	chatGPTHost = "chatgpt.com"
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

// modelProviders are the providers whose model keys the services hold,
// each with the hosts its keys are for.
func modelProviders(services []sessionapi.Service) map[string][]string {
	found := map[string][]string{}
	for _, s := range services {
		if s.Kind == llmKeyKind && s.App != nil {
			found[*s.App] = append(found[*s.App], s.Hosts...)
		}
	}
	return found
}

// claudeLoginSettings is what a login shows as in Claude Code's settings.
type claudeLoginSettings struct {
	// APIKeyHelper is a command that prints a key.
	APIKeyHelper json.RawMessage `json:"apiKeyHelper"`
	// Env are the variables Claude Code starts with.
	Env map[string]json.RawMessage `json:"env"`
}

// claudeState is what a login shows as in Claude Code's state file.
type claudeState struct {
	// OAuthAccount is the account signed in, with its credentials in the
	// system's keychain where there is one.
	OAuthAccount json.RawMessage `json:"oauthAccount"`
	// PrimaryAPIKey is a key a person gave Claude Code.
	PrimaryAPIKey string `json:"primaryApiKey"`
}

// readIfThere reads the file at path. A missing file, and one with only
// white space in it, read as nothing and are no error.
func readIfThere(path string) ([]byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return bytes.TrimSpace(data), nil
}

// readClaudeSettings reads what a login shows as in Claude Code's
// settings under home.
func readClaudeSettings(home string) (claudeLoginSettings, error) {
	var settings claudeLoginSettings
	data, err := readIfThere(filepath.Join(home, ".claude", "settings.json"))
	if err != nil || len(data) == 0 {
		return settings, err
	}
	return settings, json.Unmarshal(data, &settings)
}

// readClaudeState reads what a login shows as in Claude Code's state file
// under home.
func readClaudeState(home string) (claudeState, error) {
	var state claudeState
	data, err := readIfThere(filepath.Join(home, ".claude.json"))
	if err != nil || len(data) == 0 {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

// present reports whether a JSON value is there and not null.
func present(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// claudeHasLogin reports whether Claude Code under home has a login of its
// own: one of claudeLoginVars in the environment or in its settings, a
// helper that prints a key, settings an organization manages, its stored
// credentials, or the account its state file names (where the credentials
// are in the system's keychain). Settings or a state file that cannot be
// read count as a login: connect then leaves Claude Code as it is.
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
	settings, err := readClaudeSettings(home)
	if err != nil || present(settings.APIKeyHelper) {
		return true
	}
	standIn, _ := json.Marshal(claudeTokenPlaceholder)
	for _, name := range claudeLoginVars {
		if v, ok := settings.Env[name]; ok && !bytes.Equal(bytes.TrimSpace(v), standIn) {
			return true
		}
	}
	state, err := readClaudeState(home)
	return err != nil || state.PrimaryAPIKey != "" || present(state.OAuthAccount)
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

// jcodeDir is jcode's folder: the one JCODE_HOME names, which jcode uses
// as its whole directory, else .jcode under home.
func jcodeDir(jcodeHome, home string) string {
	if jcodeHome != "" {
		return jcodeHome
	}
	return filepath.Join(home, ".jcode")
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
	if _, ok := holds[anthropicProvider]; ok {
		if path := claudeSettingsPath(); path != "" && !claudeHasLogin(home, getenv) {
			err := setSettingsEnv(path, [][2]string{{claudeTokenVar, claudeTokenPlaceholder}})
			note("Claude Code", path, err == nil, err)
		}
		if dir := jcodeDir(getenv("JCODE_HOME"), home); isDir(dir) {
			done, err := createJcodeAuthStub(dir)
			note("jcode", filepath.Join(dir, "auth.json"), done, err)
		}
	}
	if hosts, ok := holds[openAIProvider]; ok {
		if dir := filepath.Join(home, ".codex"); isDir(dir) {
			path := filepath.Join(dir, "auth.json")
			done, err := giveCodexLogin(ctx, path, filepath.Join(dir, "config.toml"), proxyURL, slices.Contains(hosts, chatGPTHost))
			note("Codex", path, done, err)
		}
	}
	if len(failed) == 0 {
		return given, ""
	}
	return given, "could not give a stand-in login for its model to " + strings.Join(failed, ", ") + ". The session is connected"
}

// errCodexOwnProxy says why Codex got no stand-in login.
var errCodexOwnProxy = errors.New("its config.toml has a proxy_url of its own, so its calls would not reach the gateway")

// giveCodexLogin gives Codex a stand-in login at authPath when it has no
// login, and its proxy in configPath, where Codex reads a proxy from. It
// reports whether it wrote either. The route is checked first: with a
// proxy of the person's own Codex would send the stand-in somewhere else
// than the gateway, so it gets none. chatGPT says the session holds a
// ChatGPT sign-in: the stand-in is then one, else it is a key, which is
// what Codex must send to be given an OpenAI key.
func giveCodexLogin(ctx context.Context, authPath, configPath, proxyURL string, chatGPT bool) (bool, error) {
	if proxyURL == "" {
		return false, nil
	}
	config, err := os.ReadFile(configPath) //nolint:gosec // a fixed file under the home folder
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	updated, status := upsertGatewayProxyURL(string(config), proxyURL)
	held, err := os.ReadFile(authPath) //nolint:gosec // a fixed file under the home folder
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return false, err
	case !codexStandIn(held):
		// A login of the person's own: left, and not sent anywhere new.
		return false, nil
	}
	if status == proxyURLForeign {
		return false, errCodexOwnProxy
	}
	wrote := false
	switch {
	case held == nil && chatGPT:
		done, err := writeCodexAuth(ctx, nil, authPath)
		if err != nil {
			return false, err
		}
		wrote = done != ""
	case held == nil:
		err := writeNewFile(authPath, []byte(codexAPIKeyStandIn))
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		wrote = err == nil
	case (codexAuthIn(held).AuthMode == codexAPIKeyMode) == chatGPT:
		// A stand-in of the other form, from a session that held the other
		// kind of key: Codex would call the host this one has no key for.
		standIn := []byte(codexAPIKeyStandIn)
		if chatGPT {
			if standIn, err = builtInCodexAuth(); err != nil {
				return false, err
			}
		}
		if err := writePrivateInPlace(authPath, standIn); err != nil {
			return false, err
		}
		wrote = true
	}
	if status == proxyURLCurrent {
		return wrote, nil
	}
	set, err := setCodexProxy(authPath, configPath, updated)
	return set || (wrote && err != nil), err
}

// setCodexProxy writes config, Codex's config with the gateway's proxy in
// it, to configPath, and reports whether it did. Codex may have written a
// login of the person's own since giveCodexLogin read the file: the file
// as it is now decides, and with a login that is not a stand-in nothing
// is written, so that login is not sent anywhere new.
func setCodexProxy(authPath, configPath, config string) (bool, error) {
	if now, err := os.ReadFile(authPath); err != nil || !codexStandIn(now) { //nolint:gosec // a fixed file under the home folder
		return false, err
	}
	// The proxy holds the session's token, so the file is made private.
	if err := writePrivateInPlace(configPath, []byte(config)); err != nil {
		return false, err
	}
	return true, nil
}

// codexAPIKeyStandIn is Codex's auth.json with a stand-in key, as the API
// gives it for a vault that holds OpenAI keys and no ChatGPT sign-in.
const codexAPIKeyStandIn = "{\n  \"auth_mode\": \"" + codexAPIKeyMode + "\",\n  \"OPENAI_API_KEY\": \"" + gatewayManagedToken + "\"\n}"

// codexAPIKeyMode is the auth_mode of an auth.json that holds a key.
const codexAPIKeyMode = "apikey"

// codexStandIn reports whether data is a stand-in auth.json, in either
// form, and not a login of the person's own: the built-in ChatGPT login,
// or the stand-in key with no tokens beside it.
func codexStandIn(data []byte) bool {
	held := codexAuthIn(data)
	if builtIn, err := builtInCodexAuth(); err == nil && held.Tokens == codexAuthIn(builtIn).Tokens {
		return true
	}
	return held.Tokens == (codexLogin{}) && held.OpenAIKey != nil && *held.OpenAIKey == gatewayManagedToken
}

// writeFileAtomic puts data at path as one step: it is written whole to a
// file beside path first (mode 0600), then moved over it, so a write that
// fails or is cut short leaves what was there.
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// realPath is the file path leads to: path itself, or the file a link at
// path names, so a write goes into that file and the link stays.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// removeLogin deletes the login file at path. Where path is a link, the
// file it names goes too: that file is the one that holds the stand-in.
func removeLogin(path string) error {
	if real := realPath(path); real != path {
		if err := os.Remove(real); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// jcodeWithoutStandIn is jcode's auth.json data with the stand-in login
// taken out. found is false when data holds none. out is nil when nothing
// else is in the file. jcode writes the file again as it uses it (it adds
// the account's address), so the login is known by its token, not by the
// file's bytes. A login of the person's own, of Anthropic or of another
// provider, stays as the bytes it was read as.
func jcodeWithoutStandIn(data []byte) (out []byte, found bool, err error) {
	// A file that is not jcode's shape holds no stand-in to take out.
	var file map[string]json.RawMessage
	var accounts []json.RawMessage
	if json.Unmarshal(data, &file) != nil || json.Unmarshal(file["anthropic_accounts"], &accounts) != nil {
		return nil, false, nil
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
		return nil, false, nil
	}
	var active string
	if json.Unmarshal(file["active_anthropic_account"], &active) == nil && labels[active] {
		delete(file, "active_anthropic_account")
	}
	delete(file, "anthropic_accounts")
	if len(kept) == 0 && len(file) == 0 {
		return nil, true, nil
	}
	if len(kept) > 0 {
		if file["anthropic_accounts"], err = json.Marshal(kept); err != nil {
			return nil, false, err
		}
	}
	if out, err = json.MarshalIndent(file, "", "  "); err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// removeJcodeStandIn takes the stand-in login out of jcode's auth.json at
// path, and reports whether it did. The file goes when nothing else is in
// it. A file that holds a login of the person's own is replaced in one
// step, never cut short, and where path is a link, it is the file the
// link names that is replaced: the link stays.
func removeJcodeStandIn(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	out, found, err := jcodeWithoutStandIn(data)
	switch {
	case err != nil || !found:
		return false, err
	case out == nil:
		return true, removeLogin(path)
	}
	return true, writeFileAtomic(realPath(path), out)
}

// claudeHoldsStandIn reports whether Claude Code's settings under home
// hold the stand-in token.
func claudeHoldsStandIn(home string) bool {
	settings, err := readClaudeSettings(home)
	if err != nil {
		return false
	}
	standIn, _ := json.Marshal(claudeTokenPlaceholder)
	v, ok := settings.Env[claudeTokenVar]
	return ok && bytes.Equal(bytes.TrimSpace(v), standIn)
}

// heldStandIns names the files that hold a stand-in login now: the ones
// disconnect would change. It changes nothing.
func heldStandIns(home, jcodeHome string) []string {
	var held []string
	if claudeHoldsStandIn(home) {
		held = append(held, filepath.Join(home, ".claude", "settings.json"))
	}
	jcode := filepath.Join(jcodeDir(jcodeHome, home), "auth.json")
	if data, err := os.ReadFile(jcode); err == nil { //nolint:gosec // a fixed file under the home folder
		if _, found, err := jcodeWithoutStandIn(data); err == nil && found {
			held = append(held, jcode)
		}
	}
	codex := filepath.Join(home, ".codex", "auth.json")
	if data, err := os.ReadFile(codex); err == nil && codexStandIn(data) { //nolint:gosec // a fixed file under the home folder
		held = append(held, codex)
	}
	return held
}

// undoAgentLogins removes the stand-in logins that are still as they were
// written: the auth.json of jcode (in jcodeHome when it is named, else
// under home) and of Codex. Claude Code's token goes with the session's
// values (see undoAgentSettings, which runs first): one that is still
// there after it is named here as left. A login someone changed since, or
// made themselves, is left. It returns the files it changed, and for each
// one it could not change or read, the file and why: that login may still
// be there.
func undoAgentLogins(home, jcodeHome string) (removed, left []string) {
	if claudeHoldsStandIn(home) {
		left = append(left, filepath.Join(home, ".claude", "settings.json")+" (its "+claudeTokenVar+" could not be removed)")
	}
	jcode := filepath.Join(jcodeDir(jcodeHome, home), "auth.json")
	switch done, err := removeJcodeStandIn(jcode); {
	case err != nil:
		left = append(left, jcode+" ("+err.Error()+")")
	case done:
		removed = append(removed, jcode)
	}
	codex := filepath.Join(home, ".codex", "auth.json")
	held, err := os.ReadFile(codex) //nolint:gosec // a fixed file under the home folder
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		left = append(left, codex+" ("+err.Error()+")")
	case codexStandIn(held):
		if err := removeLogin(codex); err != nil {
			left = append(left, codex+" ("+err.Error()+")")
		} else {
			removed = append(removed, codex)
		}
	}
	return removed, left
}
