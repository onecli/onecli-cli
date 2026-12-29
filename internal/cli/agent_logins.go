package cli

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// An agent with no login of its own sends no model call, so the gateway
// has nothing to put the vault's credential on: in a fresh sandbox Claude
// Code and Codex say "Not logged in". Connect gives each agent that is set
// up here a stand-in login, for the model keys its session holds. A
// stand-in is a fixed, public value and never a credential: the gateway
// replaces it on every call. An agent that has a login of its own keeps
// it, and disconnect takes the stand-ins out again.

const (
	// claudeTokenVar is the variable Claude Code reads a bearer token
	// from. Unlike ANTHROPIC_API_KEY, it asks the person nothing at the
	// first start. It goes before every other login but a cloud
	// provider's: claudeHasLogin has to know them all.
	claudeTokenVar = "ANTHROPIC_AUTH_TOKEN"

	// claudeTokenPlaceholder stands in for Claude Code's token.
	claudeTokenPlaceholder = "onecli-gateway-placeholder"

	llmKeyKind        = "llm_key"
	anthropicProvider = "anthropic"
	openAIProvider    = "openai"

	// chatGPTHost is the host a ChatGPT sign-in is used on. Codex calls it
	// when its login is a ChatGPT one, and api.openai.com with a key.
	chatGPTHost = "chatgpt.com"

	// codexAPIKeyStandIn is Codex's auth.json with a stand-in key, as the
	// API gives it for a vault that holds OpenAI keys and no ChatGPT
	// sign-in.
	codexAPIKeyStandIn = "{\n  \"auth_mode\": \"apikey\",\n  \"OPENAI_API_KEY\": \"" + gatewayManagedToken + "\"\n}"
)

// agentLogin is an agent's stand-in login: the file it is in, and the
// provider whose model key it is for.
type agentLogin struct {
	Agent    string `json:"agent"`
	File     string `json:"file"`
	Provider string `json:"provider"`
}

// agentStandIn is how one agent is given its stand-in login, and how that
// is taken out again.
type agentStandIn struct {
	agentLogin
	// fits reports whether the agent is set up here and has no login of
	// its own. A stand-in is not one.
	fits func() bool
	// give writes the stand-in, for a model key used on hosts.
	give func(hosts []string) error
	// remove takes the stand-in out, and reports whether there was one.
	// With dryRun it only looks.
	remove func(dryRun bool) (bool, error)
}

// standIns are the agents that can be given a stand-in login, each in the
// folder it reads under home, or in the one its own variable names. None
// of them makes an agent's folder.
func standIns(home string, getenv func(string) string) []agentStandIn {
	settings := filepath.Join(home, ".claude", "settings.json")
	jcode := filepath.Join(jcodeDir(home, getenv), "auth.json")
	codex := filepath.Join(codexDir(home, getenv), "auth.json")
	claudeToken := [][2]string{{claudeTokenVar, claudeTokenPlaceholder}}
	return []agentStandIn{{
		agentLogin: agentLogin{Agent: "Claude Code", File: settings, Provider: anthropicProvider},
		fits:       func() bool { return isDir(filepath.Dir(settings)) && !claudeHasLogin(home, getenv) },
		give:       func([]string) error { return setSettingsEnv(settings, claudeToken) },
		remove: func(dryRun bool) (bool, error) {
			held, err := claudeHoldsStandIn(settings)
			if err != nil || !held || dryRun {
				return held, err
			}
			return unsetSettingsEnv(settings, claudeToken)
		},
	}, {
		agentLogin: agentLogin{Agent: "jcode", File: jcode, Provider: anthropicProvider},
		fits:       func() bool { return isDir(filepath.Dir(jcode)) && !jcodeHasLogin(jcode, getenv) },
		give: func([]string) error {
			_, err := createJcodeAuthStub(filepath.Dir(jcode))
			return err
		},
		remove: func(dryRun bool) (bool, error) { return removeJcodeStandIn(jcode, dryRun) },
	}, {
		agentLogin: agentLogin{Agent: "Codex", File: codex, Provider: openAIProvider},
		fits:       func() bool { return isDir(filepath.Dir(codex)) && !codexHasLogin(codex) },
		give: func(hosts []string) error {
			_, err := giveCodexLogin(codex, slices.Contains(hosts, chatGPTHost))
			return err
		},
		remove: func(dryRun bool) (bool, error) { return removeCodexStandIn(codex, dryRun) },
	}}
}

// agentsWithNoLogin are the agents set up under home that have no login of
// their own: the ones connect gives a stand-in, each when the session
// holds a model key of its provider.
func agentsWithNoLogin(home string, getenv func(string) string) []agentStandIn {
	return slices.DeleteFunc(standIns(home, getenv), func(s agentStandIn) bool { return !s.fits() })
}

// giveAgentLogins gives each agent with no login under home a stand-in,
// when the session of token holds a model key for it, and returns the ones
// it gave. The API is asked only when an agent needs one.
func giveAgentLogins(ctx context.Context, client *sessionapi.Client, token, home string, getenv func(string) string) ([]agentLogin, error) {
	agents := agentsWithNoLogin(home, getenv)
	if len(agents) == 0 {
		return nil, nil
	}
	services, err := client.Services(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("could not read the session's services: %w", err)
	}
	keys := modelKeyHosts(services)
	var given []agentLogin
	var failed []string
	for _, a := range agents {
		hosts, held := keys[a.Provider]
		// Looked at again: a person may have signed the agent in while the
		// API was asked.
		if !held || !a.fits() {
			continue
		}
		if err := a.give(hosts); err != nil {
			failed = append(failed, a.Agent+" ("+err.Error()+")")
			continue
		}
		given = append(given, a.agentLogin)
	}
	if len(failed) > 0 {
		return given, fmt.Errorf("could not write one for %s", strings.Join(failed, ", "))
	}
	return given, nil
}

// undoAgentLogins takes the stand-in logins out again, and returns the
// files they were in. A login someone changed since, or made themselves,
// is left. For each file that could not be changed or read, left names it
// and says why: a stand-in may still be there. With dryRun nothing is
// changed, and removed is what would be.
func undoAgentLogins(home string, getenv func(string) string, dryRun bool) (removed, left []string) {
	for _, s := range standIns(home, getenv) {
		switch held, err := s.remove(dryRun); {
		case err != nil:
			left = append(left, s.File+" ("+err.Error()+")")
		case held:
			removed = append(removed, s.File)
		}
	}
	return removed, left
}

// modelKeyHosts are the hosts of the model keys among services, by
// provider. A key the vault's permissions keep from the session allows
// nothing: the gateway would let the stand-in itself through to the
// provider, so it does not count.
func modelKeyHosts(services []sessionapi.Service) map[string][]string {
	hosts := map[string][]string{}
	for _, s := range services {
		if s.Kind == llmKeyKind && s.App != nil && len(s.Allows) > 0 {
			hosts[*s.App] = append(hosts[*s.App], s.Hosts...)
		}
	}
	return hosts
}

// isDir reports whether path is a folder.
func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// exists reports whether something is at path. A path that cannot be
// looked at counts: a login may be there.
func exists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// holdsFile reports whether the folder dir holds a file whose name ends in
// suffix. A folder that cannot be listed counts, as in exists.
func holdsFile(dir, suffix string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return strings.HasSuffix(e.Name(), suffix) })
}

// matchesIn reports whether the settings file at path matches setting. One
// that cannot be read counts, as in exists.
func matchesIn(path string, setting *regexp.Regexp) bool {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return setting.Match(data)
}

// claudeLoginVars are the variables that give Claude Code a login, or
// send it somewhere else for one: a key or a token, another API address, a
// cloud provider's own sign-in, an Anthropic profile or federation, or
// another config folder than the one read here. With any of them set,
// Claude Code is left as it is.
// https://code.claude.com/docs/en/authentication#authentication-precedence
var claudeLoginVars = []string{
	"ANTHROPIC_API_KEY", claudeTokenVar, "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CONFIG_DIR",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_MANTLE", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD",
	"ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID",
}

// claudeManagedSettings are the places an organization's settings for
// Claude Code are in on this system. A variable, so a test is not ruled by
// the machine it runs on.
// https://code.claude.com/docs/en/managed-settings#where-each-mechanism-stores-the-policy
var claudeManagedSettings = func() []string {
	switch runtime.GOOS {
	case "darwin":
		const system, profiles = "/Library/Application Support/ClaudeCode", "/Library/Managed Preferences"
		return []string{
			filepath.Join(system, "managed-settings.json"), filepath.Join(system, "managed-settings.d"),
			filepath.Join(profiles, "com.anthropic.claudecode.plist"),
			filepath.Join(profiles, os.Getenv("USER"), "com.anthropic.claudecode.plist"),
		}
	case "windows":
		return []string{`C:\Program Files\ClaudeCode\managed-settings.json`, `C:\Program Files\ClaudeCode\managed-settings.d`}
	default:
		return []string{"/etc/claude-code/managed-settings.json", "/etc/claude-code/managed-settings.d"}
	}
}

// claudeSettings is what a login shows as in Claude Code's settings.
type claudeSettings struct {
	// APIKeyHelper is a command that prints a key.
	APIKeyHelper json.RawMessage `json:"apiKeyHelper"`
	// These say which login a person must use. Claude Code does not start
	// with a token in place of it.
	ForceLoginMethod     json.RawMessage `json:"forceLoginMethod"`
	ForceLoginOrgUUID    json.RawMessage `json:"forceLoginOrgUUID"`
	ForceLoginGatewayURL json.RawMessage `json:"forceLoginGatewayUrl"`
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

// readClaudeJSON reads one of Claude Code's files. A missing file, and one
// with only white space in it, read as an empty one.
func readClaudeJSON[T claudeSettings | claudeState](path string) (T, error) {
	var file T
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(bytes.TrimSpace(data)) == 0 {
		return file, nil
	}
	if err != nil {
		return file, err
	}
	return file, json.Unmarshal(data, &file)
}

// isClaudeStandIn reports whether a value of Claude Code's settings is the
// stand-in token.
func isClaudeStandIn(value json.RawMessage) bool {
	var token string
	return json.Unmarshal(value, &token) == nil && token == claudeTokenPlaceholder
}

// anthropicConfigDir is the folder Anthropic profiles are kept in.
// https://platform.claude.com/docs/en/manage-claude/wif-reference#configuration-directory
func anthropicConfigDir(home string, getenv func(string) string) string {
	if dir := getenv("ANTHROPIC_CONFIG_DIR"); dir != "" {
		return dir
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(getenv("APPDATA"), "Anthropic")
	}
	return filepath.Join(home, ".config", "anthropic")
}

// claudeHasLogin reports whether Claude Code under home has a login of its
// own: one of claudeLoginVars in the environment or in its settings, a
// helper that prints a key, a rule on which login to use, settings an
// organization manages, an Anthropic profile (what a Console sign-in
// without a key makes), its stored credentials, or the account its state
// file names (where the credentials are in the system's keychain).
// What cannot be read counts as a login: Claude Code is then left as it is.
func claudeHasLogin(home string, getenv func(string) string) bool {
	if slices.ContainsFunc(claudeLoginVars, func(name string) bool { return getenv(name) != "" }) ||
		slices.ContainsFunc(claudeManagedSettings(), exists) ||
		exists(filepath.Join(home, ".claude", ".credentials.json")) ||
		holdsFile(filepath.Join(anthropicConfigDir(home, getenv), "configs"), ".json") {
		return true
	}
	settings, err := readClaudeJSON[claudeSettings](filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		return true
	}
	for _, name := range claudeLoginVars {
		if v, set := settings.Env[name]; set && !isClaudeStandIn(v) {
			return true
		}
	}
	state, err := readClaudeJSON[claudeState](filepath.Join(home, ".claude.json"))
	if err != nil || state.PrimaryAPIKey != "" {
		return true
	}
	return slices.ContainsFunc([]json.RawMessage{
		settings.APIKeyHelper, settings.ForceLoginMethod, settings.ForceLoginOrgUUID, settings.ForceLoginGatewayURL, state.OAuthAccount,
	}, func(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" })
}

// claudeHoldsStandIn reports whether Claude Code's settings at path hold
// the stand-in token. Settings that name no such token need not be ones
// that can be read.
func claudeHoldsStandIn(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if errors.Is(err, fs.ErrNotExist) || err == nil && !bytes.Contains(data, []byte(claudeTokenVar)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	settings, err := readClaudeJSON[claudeSettings](path)
	return isClaudeStandIn(settings.Env[claudeTokenVar]), err
}

// claudeNeedsLogin reports whether a run started with env starts Claude
// Code with no login of its own.
func claudeNeedsLogin(agent string, env []string) bool {
	home, err := os.UserHomeDir()
	return agent == "claude" && err == nil && !claudeHasLogin(home, func(name string) string { return envLookup(env, name) })
}

// withClaudeStandIn is env with Claude Code's stand-in token, for a run
// whose session holds an Anthropic key. With no such key the token would
// only keep Claude Code from asking the person to sign in, and then fail.
func withClaudeStandIn(ctx context.Context, out *output.Printer, session sessionAccess, env []string) []string {
	services, err := session.client.Services(ctx, session.token)
	if err != nil {
		out.Warn("could not read the session's services, so Claude Code gets no stand-in login: " + err.Error())
		return env
	}
	// Looked at again, as in giveAgentLogins.
	if _, held := modelKeyHosts(services)[anthropicProvider]; !held || !claudeNeedsLogin("claude", env) {
		return env
	}
	return setVar(env, claudeTokenVar, claudeTokenPlaceholder)
}

// jcodeDir is jcode's folder: the one JCODE_HOME names, which jcode uses
// as its whole directory, else .jcode under home.
func jcodeDir(home string, getenv func(string) string) string {
	return cmp.Or(getenv("JCODE_HOME"), filepath.Join(home, ".jcode"))
}

// jcodeLoginVars are the variables that give jcode a login. GH_TOKEN and
// GITHUB_TOKEN do too, and are not here: the first is gh's placeholder, and
// jcode reads the second after it.
var jcodeLoginVars = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "COPILOT_GITHUB_TOKEN"}

// jcodeTrustedLoginRE is the setting where jcode notes each login it was let
// to use outside its own folder: another app's, or the GitHub Copilot one it
// made itself.
var jcodeTrustedLoginRE = regexp.MustCompile(`(?m)^[ \t]*trusted_external_source(s|_paths)[ \t]*=[ \t]*\[\s*[^\]\s]`)

// jcodeHasLogin reports whether jcode has a login of its own beside or in
// its auth.json at path: of another provider, a key, or one it was let to
// use. jcode takes a Claude login before each of those, so a stand-in would
// replace it.
func jcodeHasLogin(path string, getenv func(string) string) bool {
	if slices.ContainsFunc(jcodeLoginVars, func(name string) bool { return getenv(name) != "" }) ||
		matchesIn(filepath.Join(filepath.Dir(path), "config.toml"), jcodeTrustedLoginRE) {
		return true
	}
	for _, name := range []string{"openai-auth.json", "gemini_oauth.json", "antigravity_oauth.json"} {
		if exists(filepath.Join(filepath.Dir(path), name)) {
			return true
		}
	}
	// jcode keeps each provider's key in a .env file of its config folder.
	keys := ""
	if dir := getenv("JCODE_HOME"); dir != "" {
		keys = filepath.Join(dir, "config", "jcode")
	} else if dir, err := os.UserConfigDir(); err == nil {
		keys = filepath.Join(dir, "jcode")
	}
	if holdsFile(keys, ".env") {
		return true
	}
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	rest, found, err := jcodeWithoutStandIn(data)
	return err != nil || !found || rest != nil
}

// jcodeWithoutStandIn is jcode's auth.json data with the stand-in login
// taken out. found is false when data holds none. rest is nil when nothing
// else is in the file. jcode writes the file again as it uses it (it adds
// the account's address), so the login is known by its token, not by the
// file's bytes. A login of the person's own stays as the bytes it was read
// as.
func jcodeWithoutStandIn(data []byte) (rest []byte, found bool, err error) {
	// A file that is not jcode's shape holds no stand-in to take out.
	var file map[string]json.RawMessage
	var accounts []json.RawMessage
	if json.Unmarshal(data, &file) != nil || json.Unmarshal(file["anthropic_accounts"], &accounts) != nil {
		return nil, false, nil
	}
	own := make([]json.RawMessage, 0, len(accounts))
	labels := map[string]bool{}
	for _, raw := range accounts {
		var a jcodeAnthropicAccount
		if json.Unmarshal(raw, &a) == nil && a.Access == jcodeStandInToken {
			labels[a.Label] = true
			continue
		}
		own = append(own, raw)
	}
	if len(own) == len(accounts) {
		return nil, false, nil
	}
	var active string
	if json.Unmarshal(file["active_anthropic_account"], &active) == nil && labels[active] {
		delete(file, "active_anthropic_account")
	}
	delete(file, "anthropic_accounts")
	if len(own) > 0 {
		if file["anthropic_accounts"], err = json.Marshal(own); err != nil {
			return nil, false, err
		}
	}
	if len(file) == 0 {
		return nil, true, nil
	}
	if rest, err = json.MarshalIndent(file, "", "  "); err != nil {
		return nil, false, err
	}
	return append(rest, '\n'), true, nil
}

// removeJcodeStandIn takes the stand-in login out of jcode's auth.json at
// path, and reports whether it held one. The file goes when nothing else
// is in it.
func removeJcodeStandIn(path string, dryRun bool) (bool, error) {
	return changeLogin(path, jcodeLoginLock, dryRun, jcodeWithoutStandIn)
}

// codexDir is Codex's folder: the one CODEX_HOME names, else .codex under
// home. https://learn.chatgpt.com/docs/auth#credential-storage
func codexDir(home string, getenv func(string) string) string {
	return cmp.Or(getenv("CODEX_HOME"), filepath.Join(home, ".codex"))
}

// codexOtherStoreRE is a setting that has Codex keep its login somewhere
// else than in auth.json.
var codexOtherStoreRE = regexp.MustCompile(`(?m)^[ \t]*cli_auth_credentials_store[ \t]*=[ \t]*["'](keyring|auto|ephemeral)["']`)

// codexHasLogin reports whether Codex has a login of its own in its
// auth.json at path. One that cannot be read counts as a login, and so
// does a setting that keeps logins in the system's keychain, where they
// cannot be seen from here.
func codexHasLogin(path string) bool {
	if matchesIn(filepath.Join(filepath.Dir(path), "config.toml"), codexOtherStoreRE) {
		return true
	}
	data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return !codexStandIn(data)
}

// codexStandIn reports whether data is an auth.json with a stand-in login
// and nothing of the person's own: a ChatGPT login, of this version or an
// older one that named an account in it, or a key.
func codexStandIn(data []byte) bool {
	held := codexAuthIn(data)
	token, key := held.Tokens.AccessToken, ""
	if held.OpenAIKey != nil {
		key = *held.OpenAIKey
	}
	own := func(secret string) bool { return secret != "" && secret != gatewayManagedToken }
	return token+key != "" && !own(token) && !own(key)
}

// giveCodexLogin gives Codex a stand-in login at path, and reports whether
// it wrote one. chatGPT says the stand-in is a ChatGPT login: else it is a
// key, which is what Codex must send to be given an OpenAI key. A stand-in
// that is there and of the other form, or that names an account as older
// versions wrote it, is replaced: Codex would call a host the session has
// no key for, or refuse the account. A login of the person's own is left,
// also one they made since codexHasLogin looked.
func giveCodexLogin(path string, chatGPT bool) (bool, error) {
	login := []byte(codexAPIKeyStandIn)
	if chatGPT {
		var err error
		if login, err = builtInCodexAuth(); err != nil {
			return false, err
		}
	}
	if err := writeNewFile(path, login); !errors.Is(err, fs.ErrExist) {
		return err == nil, err
	}
	want := codexAuthIn(login)
	return changeLogin(path, codexLoginLock, false, func(data []byte) ([]byte, bool, error) {
		held := codexAuthIn(data)
		same := held.AuthMode == want.AuthMode && held.Tokens == want.Tokens
		return login, codexStandIn(data) && !same, nil
	})
}

// removeCodexStandIn removes Codex's auth.json at path when it is a
// stand-in, and reports whether it was one.
func removeCodexStandIn(path string, dryRun bool) (bool, error) {
	return changeLogin(path, codexLoginLock, dryRun, func(data []byte) ([]byte, bool, error) {
		return nil, codexStandIn(data), nil
	})
}

const (
	// jcodeLoginLock and codexLoginLock are the files beside auth.json that
	// each agent locks while it reads its logins and writes them again.
	// Versions of Codex before it had one (0.150.0) take no lock.
	jcodeLoginLock = ".auth.json.lock"
	codexLoginLock = "auth.lock"

	// loginLockWait is how long an agent's lock is waited for. An agent
	// holds it for file work only.
	loginLockWait = 5 * time.Second
)

// changeLogin changes the login file at path to what change makes of it,
// and reports whether it did. change says false for a file to leave, and
// gives nil for one to delete. The file is read and written under the
// agent's own lock, so a login the person makes meanwhile is never lost.
// With dryRun it only looks.
func changeLogin(path, lock string, dryRun bool, change func(data []byte) (next []byte, ok bool, err error)) (bool, error) {
	look := func() ([]byte, bool, error) {
		data, err := os.ReadFile(path) //nolint:gosec // a fixed file under the home folder
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return change(data)
	}
	// Looked at first with no lock: where there is nothing to change, none
	// is left behind in the agent's folder.
	if _, ok, err := look(); err != nil || !ok || dryRun {
		return ok, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginLockWait)
	defer cancel()
	release, err := filelock.AcquireContext(ctx, filepath.Join(filepath.Dir(path), lock))
	if errors.Is(err, context.DeadlineExceeded) {
		return false, errors.New("the agent is using its logins right now")
	}
	if err != nil {
		return false, fmt.Errorf("taking the agent's lock on its logins: %w", err)
	}
	defer release()
	next, ok, err := look()
	switch {
	case err != nil || !ok:
		return false, err
	case next == nil:
		err = removeLogin(path)
	default:
		err = replaceLogin(path, next)
	}
	return err == nil, err
}

// replaceLogin puts data in place of the login file at path in one step: an
// agent that reads it meanwhile sees the old file or the new one, whole.
// Where path is a link, the file it names is replaced and the link stays.
func replaceLogin(path string, data []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	return filelock.WriteFile(filepath.Dir(target), filepath.Base(target), data)
}

// removeLogin deletes the login file at path. Where path is a link, the
// file it names goes too: that one holds the stand-in.
func removeLogin(path string) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil || target == path {
		return err
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
