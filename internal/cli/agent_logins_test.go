package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// sessionServicesRoute is where a session reads which services it holds.
const sessionServicesRoute = "GET /v2/agent-sessions/me/services"

// modelServices makes the held session's services the model keys of the
// providers named, beside an app.
func modelServices(h *harness, providers ...string) {
	modelServicesAfter(h, func() {}, providers...)
}

// modelServicesAfter is modelServices with something that happens while the
// API is asked for them.
func modelServicesAfter(h *harness, meanwhile func(), providers ...string) {
	data := []any{map[string]any{"id": "svc_1", "kind": "app", "name": "GitHub", "app": "github", "hosts": []string{"api.github.com"}}}
	for _, p := range providers {
		// "openai" is a ChatGPT sign-in, "openai-key" an OpenAI API key.
		app, host := p, "api."+p+".com"
		switch p {
		case "openai":
			host = chatGPTHost
		case "openai-key":
			app, host = "openai", "api.openai.com"
		}
		data = append(data, map[string]any{"id": "svc_" + p, "kind": "llm_key", "name": p, "app": app, "hosts": []string{host}, "allows": []string{"read", "write"}})
	}
	h.api.on(sessionServicesRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		meanwhile()
		writeJSON(w, 200, map[string]any{"data": data, "nextCursor": nil})
	}))
}

// agentHome is a session home where the agents named are set up: each has
// its folder, and nothing in it.
func agentHome(t *testing.T, agents ...string) (home string) {
	t.Helper()
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	for _, a := range agents {
		if err := os.MkdirAll(filepath.Join(home, a), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range claudeLoginVars {
		t.Setenv(name, "") // restored after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	// Each agent in its folder under home, and no login in the shell.
	for _, name := range append([]string{"JCODE_HOME", "CODEX_HOME", "ANTHROPIC_CONFIG_DIR"}, jcodeLoginVars...) {
		t.Setenv(name, "")
	}
	managed := claudeManagedSettings
	claudeManagedSettings = func() []string { return nil }
	t.Cleanup(func() { claudeManagedSettings = managed })
	return home
}

// holdsCodexStandIn reports whether the auth.json at path is a stand-in.
func holdsCodexStandIn(path string) bool {
	data, err := os.ReadFile(path)
	return err == nil && codexStandIn(data)
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func claudeEnv(t *testing.T, home string) map[string]any {
	t.Helper()
	var s map[string]any
	data, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	env, _ := s["env"].(map[string]any)
	return env
}

// An agent that is set up here with no login of its own sends no model
// call. For the model keys its session holds, connect gives it a stand-in,
// and disconnect takes each one out again.
func TestConnectGivesAgentsAStandInLoginAndDisconnectTakesItOut(t *testing.T) {
	home := agentHome(t, ".claude", ".codex", ".jcode")
	h := newHarness(t)
	modelServices(h, "anthropic", "openai")
	h.ok("connect", "--from-env")

	jcode := filepath.Join(home, ".jcode", "auth.json")
	codex := filepath.Join(home, ".codex", "auth.json")
	settings := filepath.Join(home, ".claude", "settings.json")
	var res struct {
		AgentLogins []agentLogin `json:"agent_logins"`
	}
	if err := json.Unmarshal(h.stdout.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	want := []agentLogin{{"Claude Code", settings, "anthropic"}, {"jcode", jcode, "anthropic"}, {"Codex", codex, "openai"}}
	if !slices.Equal(res.AgentLogins, want) {
		t.Fatalf("agent_logins = %+v, want %+v", res.AgentLogins, want)
	}
	if got := claudeEnv(t, home)[claudeTokenVar]; got != claudeTokenPlaceholder {
		t.Errorf("%s = %v", claudeTokenVar, got)
	}
	stub, _ := jcodeAuthStub()
	if data, err := os.ReadFile(jcode); err != nil || string(data) != string(stub) {
		t.Errorf("jcode auth.json = %q, %v", data, err)
	}
	if !holdsCodexStandIn(codex) {
		t.Error("Codex's auth.json is not the stand-in login")
	}
	// Codex reads its proxy from the environment, so the session's token
	// goes into none of its files.
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("connect wrote Codex's config.toml (%v)", err)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{jcode, codex, settings} {
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v, %v; want 0600", path, fi.Mode().Perm(), err)
			}
		}
	}
	// No stand-in is a credential, and none goes into agent.env.
	if env, _ := os.ReadFile(filepath.Join(os.Getenv(sessionenv.HomeVar), sessionenv.FileName)); strings.Contains(string(env), claudeTokenVar) {
		t.Error("agent.env holds Claude Code's stand-in token: it is for Claude Code alone")
	}

	// jcode writes its file again as it uses the login: it is still the
	// stand-in, and still taken out.
	put(t, jcode, `{"anthropic_accounts":[{"label":"onecli","access":"sk-ant-oat01-onecli-managed","refresh":"","expires":4102444800000,`+
		`"email":"ada@example.com"}],"active_anthropic_account":"onecli"}`)

	h.ok("disconnect", "--local-only")
	var gone struct {
		LoginsRemoved []string `json:"agent_logins_removed"`
	}
	if err := json.Unmarshal(h.stdout.Bytes(), &gone); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gone.LoginsRemoved, []string{settings, jcode, codex}) {
		t.Errorf("agent_logins_removed = %v", gone.LoginsRemoved)
	}
	if _, ok := claudeEnv(t, home)[claudeTokenVar]; ok {
		t.Error("Claude Code's stand-in token stays after disconnect")
	}
	for _, path := range []string{jcode, codex} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s stays after disconnect (%v)", path, err)
		}
	}
}

// A login of the agent's own is never replaced, by connect or by
// disconnect.
func TestConnectAndDisconnectLeaveAnAgentsOwnLogin(t *testing.T) {
	const mine = `{"mine":true}`
	for name, own := range map[string]func(t *testing.T, home string){
		"stored credentials": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude", ".credentials.json"), mine)
		},
		"an account in the state file": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"emailAddress":"ada@example.com"}}`)
		},
		"a key in the state file": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude.json"), `{"primaryApiKey":"mine"}`)
		},
		"a state file that cannot be read": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude.json"), `{not json`)
		},
		"a key helper": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude", "settings.json"), `{"apiKeyHelper":"/bin/key"}`)
		},
		"a token in its settings": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"CLAUDE_CODE_OAUTH_TOKEN":"mine"}}`)
		},
		"a key in the environment": func(t *testing.T, _ string) { t.Setenv("ANTHROPIC_API_KEY", "mine") },
		"settings an organization manages": func(t *testing.T, home string) {
			path := filepath.Join(home, "managed-settings.json")
			put(t, path, `{"apiKeyHelper":"/bin/key"}`)
			claudeManagedSettings = func() []string { return []string{path} }
		},
		"a rule on which login to use": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".claude", "settings.json"), `{"forceLoginMethod":"claudeai"}`)
		},
		"an Anthropic profile": func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".config", "anthropic", "configs", "default.json"), `{}`)
		},
		"a profiles folder that cannot be listed": func(t *testing.T, home string) {
			// A file where the folder should be fails the listing for
			// every user, root too.
			put(t, filepath.Join(home, ".config", "anthropic", "configs"), "")
		},
		"a profile named in the environment": func(t *testing.T, _ string) { t.Setenv("ANTHROPIC_PROFILE", "work") },
		"another config folder":              func(t *testing.T, home string) { t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "other")) },
		"a cloud provider's login":           func(t *testing.T, _ string) { t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1") },
	} {
		t.Run("Claude Code with "+name, func(t *testing.T) {
			home := agentHome(t, ".claude")
			own(t, home)
			h := newHarness(t)
			modelServices(h, "anthropic")
			h.ok("connect", "--from-env")
			if _, ok := h.object()["agent_logins"]; ok {
				t.Errorf("agent_logins = %v", h.object()["agent_logins"])
			}
			if got, ok := claudeEnv(t, home)[claudeTokenVar]; ok {
				t.Errorf("%s = %v: Claude Code has a login of its own", claudeTokenVar, got)
			}
		})
	}

	t.Run("jcode and Codex", func(t *testing.T) {
		home := agentHome(t, ".codex", ".jcode")
		jcode := filepath.Join(home, ".jcode", "auth.json")
		codex := filepath.Join(home, ".codex", "auth.json")
		put(t, jcode, mine)
		put(t, codex, `{"auth_mode":"chatgpt","tokens":{"access_token":"mine","refresh_token":"mine","id_token":"mine"}}`)
		h := newHarness(t)
		modelServices(h, "anthropic", "openai")
		h.ok("connect", "--from-env")
		if _, ok := h.object()["agent_logins"]; ok {
			t.Errorf("agent_logins = %v", h.object()["agent_logins"])
		}
		h.ok("disconnect", "--local-only")
		if _, ok := h.object()["agent_logins_removed"]; ok {
			t.Errorf("agent_logins_removed = %v", h.object()["agent_logins_removed"])
		}
		for path, want := range map[string]string{jcode: mine, codex: `"access_token":"mine"`} {
			if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), want) {
				t.Errorf("%s = %q, %v", path, data, err)
			}
		}
	})
}

// A person can sign an agent in while connect asks the API what the session
// holds. That login is theirs, and is kept.
func TestConnectLeavesALoginMadeWhileItAskedTheAPI(t *testing.T) {
	for name, login := range map[string]struct{ folder, file, content string }{
		"Claude Code": {".claude", "settings.json", `{"env":{"ANTHROPIC_AUTH_TOKEN":"mine"}}`},
		"jcode":       {".jcode", "openai-auth.json", `{"mine":true}`},
		"Codex":       {".codex", "auth.json", `{"auth_mode":"apikey","OPENAI_API_KEY":"mine"}`},
	} {
		t.Run(name, func(t *testing.T) {
			home := agentHome(t, login.folder)
			path := filepath.Join(home, login.folder, login.file)
			h := newHarness(t)
			modelServicesAfter(h, func() {
				if err := os.WriteFile(path, []byte(login.content), 0o600); err != nil {
					t.Error(err)
				}
			}, "anthropic", "openai-key")
			h.ok("connect", "--from-env")
			if given, ok := h.object()["agent_logins"]; ok {
				t.Errorf("agent_logins = %v", given)
			}
			if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "mine") {
				t.Errorf("%s = %q, %v", path, data, err)
			}
			if login.folder == ".jcode" && exists(filepath.Join(home, ".jcode", "auth.json")) {
				t.Error("jcode was given a stand-in, which goes before the person's OpenAI login")
			}
		})
	}
}

// jcode keeps every login in one file. Only the stand-in goes: a login of
// the person's own beside it stays, and so does the file.
func TestDisconnectTakesOnlyTheStandInOutOfJcodesLogins(t *testing.T) {
	home := agentHome(t, ".jcode")
	path := filepath.Join(home, ".jcode", "auth.json")
	put(t, path, `{"anthropic_accounts":[`+
		`{"label":"onecli","access":"sk-ant-oat01-onecli-managed","refresh":"","expires":4102444800000},`+
		`{"label":"mine","access":"sk-ant-oat01-mine","refresh":"r","expires":9007199254740993,"other":{"b":1,"a":2}}],`+
		`"active_anthropic_account":"onecli","openai_accounts":[{"label":"work"}]}`)
	h := newHarness(t)
	h.ok("disconnect", "--local-only")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Anthropic []map[string]any `json:"anthropic_accounts"`
		Active    *string          `json:"active_anthropic_account"`
		OpenAI    []map[string]any `json:"openai_accounts"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Anthropic) != 1 || file.Anthropic[0]["label"] != "mine" || file.Active != nil || len(file.OpenAI) != 1 {
		t.Errorf("auth.json = %s", data)
	}
	if strings.Contains(string(data), "onecli-managed") {
		t.Errorf("the stand-in stays: %s", data)
	}
	// What is not the stand-in is not read into numbers and written back
	// rounded, nor its keys sorted: only the white space may differ.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(compact.String(), `"expires":9007199254740993,"other":{"b":1,"a":2}`) {
		t.Errorf("the person's own account was rewritten: %s", data)
	}
}

// The stand-in connect wrote is not a login of Claude Code's own: a place
// connected again gets it again.
func TestAStandInTokenIsNotALoginOfClaudeCodesOwn(t *testing.T) {
	home := agentHome(t, ".claude")
	put(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"`+claudeTokenVar+`":"`+claudeTokenPlaceholder+`"}}`)
	if claudeHasLogin(home, os.Getenv) {
		t.Error("the stand-in token counts as a login")
	}
	put(t, filepath.Join(home, ".claude", "settings.json"), `{"env":{"`+claudeTokenVar+`":"mine"}}`)
	if !claudeHasLogin(home, os.Getenv) {
		t.Error("a token of the person's own does not count as a login")
	}
}

// No model key in the session, no stand-in: an agent would then send the
// stand-in itself to its provider. And connect makes no agent's folder.
func TestConnectGivesNoStandInWithoutAModelKeyOrAnAgent(t *testing.T) {
	t.Run("no model key", func(t *testing.T) {
		home := agentHome(t, ".claude", ".codex", ".jcode")
		h := newHarness(t)
		h.ok("connect", "--from-env")
		if _, ok := h.object()["agent_logins"]; ok {
			t.Errorf("agent_logins = %v", h.object()["agent_logins"])
		}
		if _, ok := claudeEnv(t, home)[claudeTokenVar]; ok {
			t.Error("Claude Code got a stand-in token with no Anthropic key in the session")
		}
		for _, path := range []string{filepath.Join(home, ".jcode", "auth.json"), filepath.Join(home, ".codex", "auth.json")} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("%s was written (%v)", path, err)
			}
		}
	})
	t.Run("one provider", func(t *testing.T) {
		home := agentHome(t, ".claude", ".codex")
		h := newHarness(t)
		modelServices(h, "openai")
		h.ok("connect", "--from-env")
		if _, ok := claudeEnv(t, home)[claudeTokenVar]; ok {
			t.Error("Claude Code got a stand-in token for an OpenAI key")
		}
		if !holdsCodexStandIn(filepath.Join(home, ".codex", "auth.json")) {
			t.Error("Codex got no stand-in login for an OpenAI key")
		}
	})
	t.Run("no agent", func(t *testing.T) {
		home := agentHome(t)
		h := newHarness(t)
		modelServices(h, "anthropic", "openai")
		h.ok("connect", "--from-env")
		for _, dir := range []string{".claude", ".codex", ".jcode"} {
			if _, err := os.Stat(filepath.Join(home, dir)); !os.IsNotExist(err) {
				t.Errorf("connect made %s (%v)", dir, err)
			}
		}
	})
}

// A model key the vault's permissions keep from the session gets no
// stand-in: the gateway puts nothing on its calls, so the stand-in itself
// would reach the provider.
func TestConnectGivesNoStandInForAKeyTheSessionMayNotUse(t *testing.T) {
	agentHome(t, ".claude", ".codex", ".jcode")
	h := newHarness(t)
	h.api.on(sessionServicesRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		key := func(app, host string) map[string]any {
			return map[string]any{"id": app, "kind": "llm_key", "name": app, "app": app, "hosts": []string{host}, "allows": []string{}}
		}
		writeJSON(w, 200, map[string]any{"data": []any{key("anthropic", "api.anthropic.com"), key("openai", "api.openai.com")}, "nextCursor": nil})
	}))
	h.ok("connect", "--from-env")
	if given, ok := h.object()["agent_logins"]; ok {
		t.Errorf("agent_logins = %v", given)
	}
}

// Every agent here has a login: nothing is asked for them.
func TestConnectAsksForNoServicesWhenNoAgentNeedsALogin(t *testing.T) {
	home := agentHome(t, ".codex")
	put(t, filepath.Join(home, ".codex", "auth.json"), `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`)
	h := newHarness(t)
	h.ok("connect", "--from-env")
	if n := len(h.api.callsTo(sessionServicesRoute)); n != 0 {
		t.Errorf("%d calls for the services, want 0", n)
	}
}

// A dry run of connect lists the agents it would give a stand-in, each
// with the provider the key must be of, and writes none.
func TestConnectDryRunListsTheAgentsWithNoLogin(t *testing.T) {
	home := agentHome(t, ".claude", ".codex", ".jcode")
	codex := filepath.Join(home, ".codex", "auth.json")
	put(t, codex, `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`)
	h := newHarness(t)
	h.ok("connect", "--from-env", "--dry-run")
	var res struct {
		Payload struct {
			AgentLogins []agentLogin `json:"agent_logins"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(h.stdout.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	jcode := filepath.Join(home, ".jcode", "auth.json")
	want := []agentLogin{{"Claude Code", filepath.Join(home, ".claude", "settings.json"), "anthropic"}, {"jcode", jcode, "anthropic"}}
	if !slices.Equal(res.Payload.AgentLogins, want) {
		t.Errorf("agent_logins = %+v, want %+v", res.Payload.AgentLogins, want)
	}
	if _, err := os.Stat(jcode); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote %s (%v)", jcode, err)
	}
}

// The services could not be read: the session is connected all the same,
// and the answer says what was not done.
func TestConnectStaysConnectedWhenTheServicesCannotBeRead(t *testing.T) {
	home := agentHome(t, ".claude")
	h := newHarness(t)
	h.api.on(sessionServicesRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 500, "internal", "boom")
	}))
	h.ok("connect", "--from-env")
	res := h.object()
	if res["connected"] != true {
		t.Fatalf("result = %v", res)
	}
	warning, _ := res["agent_logins_warning"].(string)
	if !strings.Contains(warning, "could not read the session's services") || !strings.Contains(h.stderr.String(), warning) {
		t.Errorf("warning = %q, stderr = %q", warning, h.stderr)
	}
	if _, ok := claudeEnv(t, home)[claudeTokenVar]; ok {
		t.Error("Claude Code got a stand-in token though the services were not read")
	}
}

// Under run, Claude Code with no login of its own gets the stand-in token
// in its environment and nowhere else, when the session holds an Anthropic
// key. With a login of its own it gets none, and nothing is asked.
func TestRunGivesClaudeCodeAStandInTokenOnlyWithNoLoginOfItsOwn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	t.Run("no login", func(t *testing.T) {
		home := agentHome(t, ".claude")
		h := newHarness(t)
		modelServices(h, "anthropic")
		env := runAs(t, h, "claude")
		if v, ok := envValue(env, claudeTokenVar); !ok || v != claudeTokenPlaceholder {
			t.Errorf("%s = %q, %v", claudeTokenVar, v, ok)
		}
		if data, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); strings.Contains(string(data), claudeTokenVar) {
			t.Error("run wrote the stand-in token into Claude Code's settings")
		}
	})
	t.Run("its own login", func(t *testing.T) {
		home := agentHome(t, ".claude")
		put(t, filepath.Join(home, ".claude", ".credentials.json"), `{}`)
		h := newHarness(t)
		modelServices(h, "anthropic")
		if v, ok := envValue(runAs(t, h, "claude"), claudeTokenVar); ok {
			t.Errorf("%s = %q: Claude Code has a login of its own", claudeTokenVar, v)
		}
		if n := len(h.api.callsTo(sessionServicesRoute)); n != 0 {
			t.Errorf("%d calls for the services, want 0", n)
		}
	})
	t.Run("a login made while the API was asked", func(t *testing.T) {
		home := agentHome(t, ".claude")
		h := newHarness(t)
		modelServicesAfter(h, func() {
			if err := os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{}`), 0o600); err != nil {
				t.Error(err)
			}
		}, "anthropic")
		if v, ok := envValue(runAs(t, h, "claude"), claudeTokenVar); ok {
			t.Errorf("%s = %q: it goes before the login just made", claudeTokenVar, v)
		}
	})
	t.Run("no Anthropic key", func(t *testing.T) {
		agentHome(t, ".claude")
		h := newHarness(t)
		modelServices(h, "openai")
		if v, ok := envValue(runAs(t, h, "claude"), claudeTokenVar); ok {
			t.Errorf("%s = %q with no key to replace it", claudeTokenVar, v)
		}
	})
	t.Run("a dry run", func(t *testing.T) {
		agentHome(t, ".claude")
		standIn(t, "claude")
		h := newHarness(t)
		h.ok("run", "--dry-run", "--", "claude")
		payload, _ := h.object()["payload"].(map[string]any)
		if names, _ := payload["env_with_anthropic_key"].([]any); len(names) != 1 || names[0] != claudeTokenVar {
			t.Errorf("env_with_anthropic_key = %v, want %s", names, claudeTokenVar)
		}
	})
	t.Run("another agent", func(t *testing.T) {
		agentHome(t)
		if v, ok := envValue(runAs(t, newHarness(t), "opencode"), claudeTokenVar); ok {
			t.Errorf("%s = %q for another agent", claudeTokenVar, v)
		}
	})
}

// A vault with an OpenAI key and no ChatGPT sign-in: Codex must send a
// key to be given one, so its stand-in is a key, as run writes it there.
// Disconnect knows that form too, and a real key is not one.
func TestCodexGetsAStandInKeyForAnOpenAIKey(t *testing.T) {
	home := agentHome(t, ".codex")
	path := filepath.Join(home, ".codex", "auth.json")
	h := newHarness(t)
	modelServices(h, "openai-key")
	h.ok("connect", "--from-env")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := codexAuthIn(data); got.AuthMode != "apikey" || got.OpenAIKey == nil || *got.OpenAIKey != gatewayManagedToken {
		t.Errorf("auth.json = %s", data)
	}
	h.ok("disconnect", "--local-only")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the stand-in key stays after disconnect (%v)", err)
	}

	put(t, path, `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`)
	if holdsCodexStandIn(path) {
		t.Error("a key of the person's own counts as the stand-in")
	}
}

// A stand-in of the other form, left by a session that held the other
// kind of key, is replaced: Codex would call a host this one has no key for.
func TestCodexsStandInFollowsTheKindOfKeyTheSessionHolds(t *testing.T) {
	home := agentHome(t, ".codex")
	path := filepath.Join(home, ".codex", "auth.json")
	put(t, path, codexAPIKeyStandIn)
	h := newHarness(t)
	modelServices(h, "openai")
	h.ok("connect", "--from-env")
	data, _ := os.ReadFile(path)
	if got := codexAuthIn(data); got.AuthMode != "chatgpt" || got.Tokens.AccessToken != gatewayManagedToken {
		t.Errorf("auth.json = %s", data)
	}
}

// jcode reads its login in the folder JCODE_HOME names: the stand-in goes
// there, and comes out of there.
func TestJcodesStandInIsInTheFolderJcodeReads(t *testing.T) {
	home := agentHome(t, ".jcode")
	custom := filepath.Join(home, "elsewhere")
	if err := os.MkdirAll(custom, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JCODE_HOME", custom)
	h := newHarness(t)
	modelServices(h, "anthropic")
	h.ok("connect", "--from-env")
	if _, err := os.Stat(filepath.Join(custom, "auth.json")); err != nil {
		t.Errorf("no stand-in in the folder jcode reads: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".jcode", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("a stand-in in a folder jcode does not read (%v)", err)
	}
	h.ok("disconnect", "--local-only")
	if _, err := os.Stat(filepath.Join(custom, "auth.json")); !os.IsNotExist(err) {
		t.Errorf("the stand-in stays after disconnect (%v)", err)
	}
}

// A stand-in that cannot be taken out is said, with its file, and a
// second disconnect takes it out although no session is held any more.
// So does a disconnect in a place that only ever ran 'onecli run'.
func TestDisconnectSaysAStandInItCouldNotRemoveAndTriesAgainWithNoSession(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a folder that refuses a removal needs permissions that hold")
	}
	home := agentHome(t, ".codex")
	path := filepath.Join(home, ".codex", "auth.json")
	h := newHarness(t)
	modelServices(h, "openai")
	h.ok("connect", "--from-env")
	if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(path), 0o700) })
	h.ok("disconnect", "--local-only")
	left, _ := h.object()["agent_logins_left"].([]any)
	if len(left) != 1 || !strings.Contains(left[0].(string), path) || !strings.Contains(h.stderr.String(), "could not remove the stand-in login") {
		t.Fatalf("agent_logins_left = %v, stderr = %q", left, h.stderr)
	}

	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(sessionenv.TokenVar); err != nil {
		t.Fatal(err)
	}
	h.ok("disconnect")
	removed, _ := h.object()["agent_logins_removed"].([]any)
	if len(removed) != 1 || removed[0] != path {
		t.Errorf("agent_logins_removed = %v", removed)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the stand-in stays (%v)", err)
	}
	// Nothing held and nothing to take out: as before, there is nothing
	// to disconnect.
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "disconnect")
}

// standInsWithNoSession is a home whose agents hold stand-in logins and
// that holds no session: what a signed-in 'onecli run' leaves.
func standInsWithNoSession(t *testing.T) (home string, h *harness) {
	t.Helper()
	home = agentHome(t, ".claude", ".codex", ".jcode")
	h = newHarness(t)
	modelServices(h, "anthropic", "openai")
	h.ok("connect", "--from-env")
	dir, err := sessionenv.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, sessionenv.FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(sessionenv.TokenVar); err != nil {
		t.Fatal(err)
	}
	return home, h
}

// A dry run shows the stand-in logins a disconnect would take out, also
// with no session held, and changes none of them.
func TestDisconnectDryRunShowsTheStandInsItWouldRemove(t *testing.T) {
	home, h := standInsWithNoSession(t)
	files := []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".jcode", "auth.json"),
		filepath.Join(home, ".codex", "auth.json"),
	}
	before := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		before[f] = string(data)
	}
	h.ok("disconnect", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	shown, _ := payload["agent_logins"].([]any)
	if h.object()["dry_run"] != true || len(shown) != len(files) {
		t.Fatalf("dry run = %v", h.object())
	}
	for i, f := range files {
		if shown[i] != f {
			t.Errorf("agent_logins[%d] = %v, want %s", i, shown[i], f)
		}
		if data, err := os.ReadFile(f); err != nil || string(data) != before[f] {
			t.Errorf("the dry run changed %s (%v)", f, err)
		}
	}
	// And the disconnect then takes out what the dry run showed.
	h.ok("disconnect")
	if left, _ := undoAgentLogins(home, os.Getenv, true); len(left) != 0 {
		t.Errorf("stand-ins stay: %v", left)
	}
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "disconnect", "--dry-run")
}

// A jcode auth.json that is a link stays a link: the stand-in is taken
// out of the file it names, where the person's own logins are.
func TestDisconnectKeepsALinkedJcodeLoginFileALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	home := agentHome(t, ".jcode")
	target := filepath.Join(home, "dotfiles", "jcode-auth.json")
	put(t, target, `{"anthropic_accounts":[`+
		`{"label":"onecli","access":"sk-ant-oat01-onecli-managed","refresh":"","expires":4102444800000},`+
		`{"label":"mine","access":"sk-ant-oat01-mine","refresh":"r","expires":1}]}`)
	path := filepath.Join(home, ".jcode", "auth.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.ok("disconnect", "--local-only")
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("auth.json is no longer a link (%v)", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "onecli-managed") || !strings.Contains(string(data), "sk-ant-oat01-mine") {
		t.Errorf("the linked file = %s", data)
	}
}

// A linked login file that holds only the stand-in goes, with the file it
// names: none of it is the person's.
func TestDisconnectRemovesALinkedStandInAndItsFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	home := agentHome(t, ".codex")
	target := filepath.Join(home, "dotfiles", "codex-auth.json")
	put(t, target, codexAPIKeyStandIn)
	path := filepath.Join(home, ".codex", "auth.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.ok("disconnect", "--local-only")
	for _, f := range []string{path, target} {
		if _, err := os.Lstat(f); !os.IsNotExist(err) {
			t.Errorf("%s stays (%v)", f, err)
		}
	}
}

// A login file that cannot be read may hold a stand-in: disconnect says
// so, and does not call the place clean.
func TestDisconnectSaysALoginFileItCouldNotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("a file that refuses a read needs permissions that hold")
	}
	home := agentHome(t, ".codex")
	path := filepath.Join(home, ".codex", "auth.json")
	put(t, path, codexAPIKeyStandIn)
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t)
	h.ok("disconnect", "--local-only", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	if left, _ := payload["agent_logins_left"].([]any); len(left) != 1 || !strings.Contains(left[0].(string), path) {
		t.Errorf("dry run = %v", h.object())
	}
	h.ok("disconnect", "--local-only")
	left, _ := h.object()["agent_logins_left"].([]any)
	if len(left) != 1 || !strings.Contains(left[0].(string), path) {
		t.Errorf("agent_logins_left = %v", left)
	}
}

// An agent reads its logins and writes them again under a lock of its own.
// A stand-in is changed under that lock too, so a login the agent saves at
// that moment is not lost.
func TestALoginSavedWhileAStandInIsChangedIsKept(t *testing.T) {
	stub, err := jcodeAuthStub()
	if err != nil {
		t.Fatal(err)
	}
	const codexOwn = `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`
	for name, c := range map[string]struct {
		lock, held, own string
		change          func(path string) (bool, error)
	}{
		"Codex, disconnect": {codexLoginLock, codexAPIKeyStandIn, codexOwn, func(path string) (bool, error) { return removeCodexStandIn(path, false) }},
		"Codex, connect":    {codexLoginLock, codexAPIKeyStandIn, codexOwn, func(path string) (bool, error) { return giveCodexLogin(path, true) }},
		"jcode, disconnect": {jcodeLoginLock, string(stub), `{"anthropic_accounts":[{"label":"me","access":"mine"}]}`,
			func(path string) (bool, error) { return removeJcodeStandIn(path, false) }},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "auth.json")
			put(t, path, c.held)
			release, err := filelock.Acquire(filepath.Join(filepath.Dir(path), c.lock))
			if err != nil {
				t.Fatal(err)
			}
			type result struct {
				changed bool
				err     error
			}
			done := make(chan result, 1)
			go func() {
				changed, err := c.change(path)
				done <- result{changed, err}
			}()
			select {
			case got := <-done:
				release()
				t.Fatalf("changed = %v, %v: it did not wait for the agent's lock", got.changed, got.err)
			case <-time.After(200 * time.Millisecond):
			}
			put(t, path, c.own)
			release()
			if got := <-done; got.changed || got.err != nil {
				t.Errorf("changed = %v, %v; want the person's login left", got.changed, got.err)
			}
			if got := readFile(t, path); got != c.own {
				t.Errorf("auth.json = %s, want the person's login", got)
			}
		})
	}
}

// Where there is no stand-in to take out, no lock file is left in the
// agent's folder.
func TestDisconnectLeavesNoLockBesideAnAgentsOwnLogin(t *testing.T) {
	home := agentHome(t, ".codex", ".jcode")
	put(t, filepath.Join(home, ".codex", "auth.json"), `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`)
	newHarness(t).ok("disconnect", "--local-only")
	for _, lock := range []string{filepath.Join(home, ".codex", codexLoginLock), filepath.Join(home, ".jcode", jcodeLoginLock)} {
		if exists(lock) {
			t.Errorf("%s was made", lock)
		}
	}
}

// An older version's run left its proxy line in Codex's config. With no
// session held, a dry run shows it and a disconnect takes it out.
func TestDisconnectTakesOutAProxyLineLeftWithNoSession(t *testing.T) {
	home := agentHome(t)
	h := newHarness(t)
	if err := os.Remove(filepath.Join(os.Getenv(sessionenv.HomeVar), sessionenv.FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv(sessionenv.TokenVar); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".codex", "config.toml")
	const left = "model = \"x\"\n\n[network]\nproxy_url = \"http://x:" + testToken + "@gw.example.com:10255\"\n"
	put(t, config, left)

	h.ok("disconnect", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	if shown, _ := payload["proxy_settings"].([]any); len(shown) != 1 || shown[0] != config {
		t.Errorf("dry run = %v", h.object())
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != left {
		t.Errorf("the dry run changed %s (%v)", config, err)
	}
	h.ok("disconnect")
	if data, err := os.ReadFile(config); err != nil || string(data) != "model = \"x\"\n" {
		t.Errorf("config.toml = %q, %v", data, err)
	}
}
