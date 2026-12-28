package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// modelServices makes the held session's services the model keys of the
// providers named, beside an app.
func modelServices(h *harness, providers ...string) {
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
		data = append(data, map[string]any{"id": "svc_" + p, "kind": "llm_key", "name": p, "app": app, "hosts": []string{host}})
	}
	h.api.on("GET /v2/agent-sessions/me/services", session(func(w http.ResponseWriter, _ *http.Request) {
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
	// Never the jcode folder of whoever runs the tests.
	t.Setenv("JCODE_HOME", "")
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
	want := []agentLogin{{"Claude Code", settings}, {"jcode", jcode}, {"Codex", codex}}
	if len(res.AgentLogins) != len(want) {
		t.Fatalf("agent_logins = %+v, want %+v", res.AgentLogins, want)
	}
	for i, w := range want {
		if res.AgentLogins[i] != w {
			t.Errorf("agent_logins[%d] = %+v, want %+v", i, res.AgentLogins[i], w)
		}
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
	config, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if !strings.Contains(string(config), `proxy_url = "http://x:`+testToken+`@gw.example.com:10255"`) {
		t.Errorf("Codex's config.toml does not send it through the gateway: %q", config)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{jcode, codex, filepath.Join(home, ".codex", "config.toml"), settings} {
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
	if len(gone.LoginsRemoved) != 2 || gone.LoginsRemoved[0] != jcode || gone.LoginsRemoved[1] != codex {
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
	if config, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); strings.Contains(string(config), testToken) {
		t.Errorf("the token stays in Codex's config.toml after disconnect: %q", config)
	}
}

// A login of the agent's own is never replaced, by connect or by
// disconnect, and Codex with its own login is not sent through the gateway.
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
		"another config folder":    func(t *testing.T, home string) { t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "other")) },
		"a cloud provider's login": func(t *testing.T, _ string) { t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1") },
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
		if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
			t.Errorf("Codex with a login of its own was sent through the gateway (%v)", err)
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

// The services could not be read: the session is connected all the same,
// and the answer says what was not done.
func TestConnectStaysConnectedWhenTheServicesCannotBeRead(t *testing.T) {
	home := agentHome(t, ".claude")
	h := newHarness(t)
	h.api.on("GET /v2/agent-sessions/me/services", session(func(w http.ResponseWriter, _ *http.Request) {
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
// in its environment and nowhere else. With a login of its own it gets none.
func TestRunGivesClaudeCodeAStandInTokenOnlyWithNoLoginOfItsOwn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	t.Run("no login", func(t *testing.T) {
		home := agentHome(t, ".claude")
		env := runAs(t, newHarness(t), "claude")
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
		if v, ok := envValue(runAs(t, newHarness(t), "claude"), claudeTokenVar); ok {
			t.Errorf("%s = %q: Claude Code has a login of its own", claudeTokenVar, v)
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
	if got := codexAuthIn(data); got.AuthMode != codexAPIKeyMode || got.OpenAIKey == nil || *got.OpenAIKey != gatewayManagedToken {
		t.Errorf("auth.json = %s", data)
	}
	if config, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); !strings.Contains(string(config), "proxy_url") {
		t.Errorf("Codex with a stand-in key is not sent through the gateway: %q", config)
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

// Codex with a proxy of its own would send the stand-in somewhere else
// than the gateway: it gets none, and the answer says why.
func TestCodexWithAProxyOfItsOwnGetsNoStandIn(t *testing.T) {
	home := agentHome(t, ".codex")
	config := filepath.Join(home, ".codex", "config.toml")
	const mine = "[network]\nproxy_url = \"http://proxy.example.com:3128\"\n"
	put(t, config, mine)
	h := newHarness(t)
	modelServices(h, "openai")
	h.ok("connect", "--from-env")
	res := h.object()
	if _, ok := res["agent_logins"]; ok {
		t.Errorf("agent_logins = %v", res["agent_logins"])
	}
	if warning, _ := res["agent_logins_warning"].(string); !strings.Contains(warning, "Codex") || !strings.Contains(warning, "proxy_url of its own") {
		t.Errorf("warning = %q", warning)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "auth.json")); !os.IsNotExist(err) {
		t.Errorf("Codex got a stand-in it would send past the gateway (%v)", err)
	}
	if data, _ := os.ReadFile(config); string(data) != mine {
		t.Errorf("config.toml = %q", data)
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

// A [network] table that is there takes the proxy line: a second header
// of the same name would stop Codex from loading its config.
func TestTheProxyGoesUnderANetworkTableThatIsThere(t *testing.T) {
	const proxy = "http://x:" + testToken + "@gw.example.com:10255"
	got, status := upsertGatewayProxyURL("model = \"x\"\n\n[network] # mine\nallowed = true\n\n[other]\na = 1\n", proxy)
	want := "model = \"x\"\n\n[network] # mine\nproxy_url = \"" + proxy + "\"\nallowed = true\n\n[other]\na = 1\n"
	if status != proxyURLAdded || got != want {
		t.Errorf("status %v, config:\n%s", status, got)
	}
	if strings.Count(got, "[network]") != 1 {
		t.Errorf("more than one [network] table:\n%s", got)
	}
	// And it comes out again, the table and what was in it left.
	if back, ok := removeOwnProxyURL(got); !ok || strings.Contains(back, "proxy_url") || !strings.Contains(back, "[network] # mine\nallowed = true") {
		t.Errorf("removed = %v:\n%s", ok, back)
	}
	// A blank line under the header is not the table's end: what follows
	// it stays in its table.
	spaced, _ := upsertGatewayProxyURL("[network]\n\nallowed = true\n", proxy)
	if back, ok := removeOwnProxyURL(spaced); !ok || back != "[network]\n\nallowed = true\n" {
		t.Errorf("removed = %v from\n%s\ngives\n%s", ok, spaced, back)
	}
	// A table that held only the proxy line goes with it.
	alone, _ := upsertGatewayProxyURL("[network]\n\n[other]\na = 1\n", proxy)
	if back, ok := removeOwnProxyURL(alone); !ok || strings.Contains(back, "[network]") || !strings.Contains(back, "[other]\na = 1") {
		t.Errorf("removed = %v from\n%s\ngives\n%s", ok, alone, back)
	}
}

// A login Codex wrote for the person after connect looked is theirs: its
// proxy setting is left, so that login is not sent through the gateway.
func TestCodexsOwnLoginIsNotSentThroughTheGateway(t *testing.T) {
	home := agentHome(t, ".codex")
	auth, config := filepath.Join(home, ".codex", "auth.json"), filepath.Join(home, ".codex", "config.toml")
	const mine, withProxy = "model = \"x\"\n", "model = \"x\"\n\n[network]\nproxy_url = \"http://gw.example.com\"\n"
	put(t, config, mine)
	// The step after the first read, with a login that appeared since.
	put(t, auth, `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`)
	if set, err := setCodexProxy(auth, config, withProxy); set || err != nil {
		t.Errorf("set = %v, err = %v", set, err)
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != mine {
		t.Errorf("config.toml changed beside a login of the person's own (%v):\n%s", err, data)
	}
	// With the stand-in still there, the proxy is written.
	put(t, auth, codexAPIKeyStandIn)
	if set, err := setCodexProxy(auth, config, withProxy); !set || err != nil {
		t.Errorf("set = %v, err = %v", set, err)
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != withProxy {
		t.Errorf("config.toml (%v):\n%s", err, data)
	}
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
	if left := heldStandIns(home, ""); len(left) != 0 {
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
	h.ok("disconnect", "--local-only")
	left, _ := h.object()["agent_logins_left"].([]any)
	if len(left) != 1 || !strings.Contains(left[0].(string), path) {
		t.Errorf("agent_logins_left = %v", left)
	}
}

// A run with a login of the agent's own leaves only onecli's proxy line.
// With no session held, a dry run shows it and a disconnect takes it out.
func TestDisconnectTakesOutAProxyLineLeftWithNoSession(t *testing.T) {
	home, h := standInsWithNoSession(t)
	config := filepath.Join(home, ".codex", "config.toml")
	if owned := ownedRunConfig(home); len(owned) != 1 || owned[0] != config {
		t.Fatalf("connect wrote no proxy line: %v", owned)
	}
	// The logins are the person's own now: only the proxy line is onecli's.
	for _, f := range heldStandIns(home, "") {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	h.ok("disconnect", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	shown, _ := payload["proxy_settings"].([]any)
	if len(shown) != 1 || shown[0] != config {
		t.Errorf("dry run = %v", h.object())
	}
	if after, err := os.ReadFile(config); err != nil || string(after) != string(before) {
		t.Errorf("the dry run changed %s (%v)", config, err)
	}
	h.ok("disconnect")
	if owned := ownedRunConfig(home); len(owned) != 0 {
		t.Errorf("the proxy line stays in %v", owned)
	}
}
