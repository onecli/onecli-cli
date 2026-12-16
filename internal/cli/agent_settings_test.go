package cli

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

func TestConnectClaudeAndDisconnectUndoesItsSettingsButKeepsTheSkill(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, []byte(`{"model":"x","env":{"MINE":"1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("connect", "--from-env")
	if res := h.object(); res["settings"] != settings {
		t.Fatalf("result = %v", res)
	}
	if err := h.skills().Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	skill, err := os.ReadFile(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md"))
	if err != nil || !strings.HasPrefix(string(skill), "---\nname: onecli\n") || !strings.Contains(string(skill), "# OneCLI for agents") {
		t.Fatalf("skill = %q %v", skill, err)
	}
	var s map[string]any
	data, _ := os.ReadFile(settings)
	_ = json.Unmarshal(data, &s)
	env := s["env"].(map[string]any)
	if s["model"] != "x" || env["MINE"] != "1" || env["HTTPS_PROXY"] != "http://x:"+testToken+"@gw.example.com:10255" {
		t.Fatalf("settings = %v", s)
	}

	// The person changes one value connect wrote: disconnect must keep it.
	env["NO_PROXY"] = "localhost,mine.internal"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(settings, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.ok("disconnect", "--local-only")
	data, _ = os.ReadFile(settings)
	if strings.Contains(string(data), testToken) {
		t.Fatalf("the token stays in settings.json after disconnect: %s", data)
	}
	s = nil
	_ = json.Unmarshal(data, &s)
	if s["model"] != "x" || s["env"].(map[string]any)["MINE"] != "1" || s["env"].(map[string]any)["NO_PROXY"] != "localhost,mine.internal" {
		t.Fatalf("disconnect removed what connect did not write: %v", s)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "onecli", "SKILL.md")); err != nil {
		t.Fatal("disconnect removed the skill")
	}
}

// Claude Code started without agent.env, such as from an editor, still
// sends GitHub's SSH remotes through the gateway: connect writes the git
// rewrites into its settings, after the git settings the file already
// passes, once. Disconnect takes them out and puts the file's own count
// back.
func TestConnectGivesClaudeTheGitRewritesAfterItsOwnAndDisconnectTakesThemOut(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := `{"env":{"GIT_CONFIG_COUNT":"1","GIT_CONFIG_KEY_0":"safe.directory","GIT_CONFIG_VALUE_0":"/work"}}`
	if err := os.WriteFile(settings, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	read := func() map[string]any {
		t.Helper()
		var s map[string]any
		data, err := os.ReadFile(settings)
		if err != nil || json.Unmarshal(data, &s) != nil {
			t.Fatalf("settings = %s %v", data, err)
		}
		env, _ := s["env"].(map[string]any)
		return env
	}

	h.ok("connect", "--from-env")
	// A second connect finds the rewrites there and adds none.
	h.ok("connect", "--from-env")
	env := read()
	want := map[string]string{
		"GH_TOKEN":             sessionenv.GHTokenPlaceholder,
		"GIT_CONFIG_KEY_0":     "safe.directory",
		"GIT_CONFIG_VALUE_0":   "/work",
		"ONECLI_GIT_CONFIG_AT": "1",
		"GIT_CONFIG_KEY_1":     "url.https://github.com/.insteadOf",
		"GIT_CONFIG_VALUE_1":   "git@github.com:",
		"GIT_CONFIG_KEY_4":     "url.https://gist.github.com/.insteadOf",
		"GIT_CONFIG_VALUE_4":   "ssh://git@gist.github.com/",
		"GIT_CONFIG_COUNT":     "5",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("after connect %s = %v, want %q", k, env[k], v)
		}
	}
	if _, ok := env["GIT_CONFIG_KEY_5"]; ok {
		t.Error("the second connect added the rewrites again")
	}

	h.ok("disconnect", "--local-only")
	if got, want := read(), map[string]any{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "safe.directory",
		"GIT_CONFIG_VALUE_0": "/work",
	}; !maps.Equal(got, want) {
		t.Fatalf("after disconnect env = %v, want %v", got, want)
	}
}

// A setting someone added after the rewrites keeps them in place: taking
// them out would lose it.
func TestDisconnectLeavesGitRewritesWithASettingAfterThem(t *testing.T) {
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("connect", "--from-env")
	var s map[string]any
	data, _ := os.ReadFile(settings)
	_ = json.Unmarshal(data, &s)
	env := s["env"].(map[string]any)
	env["GIT_CONFIG_KEY_4"], env["GIT_CONFIG_VALUE_4"], env["GIT_CONFIG_COUNT"] = "safe.directory", "/work", "5"
	data, _ = json.Marshal(s)
	if err := os.WriteFile(settings, data, 0o600); err != nil {
		t.Fatal(err)
	}

	h.ok("disconnect", "--local-only")
	s = nil
	data, _ = os.ReadFile(settings)
	_ = json.Unmarshal(data, &s)
	env = s["env"].(map[string]any)
	if env["GIT_CONFIG_COUNT"] != "5" || env["GIT_CONFIG_KEY_0"] != "url.https://github.com/.insteadOf" || env["GIT_CONFIG_VALUE_4"] != "/work" {
		t.Fatalf("disconnect changed git settings it could not take out whole: %v", env)
	}
	if _, ok := env["HTTPS_PROXY"]; ok {
		t.Fatalf("disconnect left the proxy: %v", env)
	}
}

func TestConnectWithNoClaudeFolderWritesNoSettings(t *testing.T) {
	home, _ := sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("connect", "--from-env", "--dry-run")
	if h.object()["dry_run"] != true {
		t.Fatal("no dry run answer")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("dry run made the Claude Code config folder")
	}
	h.ok("connect", "--from-env")
	if got := h.object(); got["settings"] != nil {
		t.Fatalf("connect named settings for an agent not found: %v", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Fatal("connect made the Claude Code config folder")
	}
}

func TestConnectSaysWhatFailedToWriteAndKeepsTheSession(t *testing.T) {
	for _, tc := range []struct{ name, doc string }{
		{"comments", "{ // comment\n}"}, {"null", "null"}, {"array", "[]"}, {"broken", "broken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.doc
			home, dir := sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			settings := filepath.Join(home, ".claude", "settings.json")
			if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(settings, []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			h.ok("connect", "--from-env")
			got := h.object()
			warning, _ := got["settings_warning"].(string)
			if got["connected"] != true || got["settings"] != nil || !strings.Contains(warning, settings) ||
				!strings.Contains(warning, "agent.env was kept") || !strings.Contains(warning, "onecli connect --from-env") ||
				!strings.Contains(h.stderr.String(), warning) {
				t.Fatalf("connect did not say what failed and how to retry: %v, %s", got, h.stderr)
			}
			if data, err := os.ReadFile(settings); err != nil || string(data) != doc {
				t.Fatal("the settings file was changed")
			}
			if token := sessionenv.HeldToken(dir); token != testToken {
				t.Fatal("the connected session's agent.env was lost")
			}
			h.mustNotContain(testToken)
		})
	}
}

func TestConnectDryRunNamesClaudeSettingsAndWritesNothing(t *testing.T) {
	home, dir := sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}
	h.ok("connect", "--from-env", "--dry-run")
	got := h.object()
	files, _ := got["payload"].(map[string]any)
	if got["dry_run"] != true || files["settings"] != settings {
		t.Fatalf("dry run did not name the settings: %v", got)
	}
	for _, path := range []string{settings, filepath.Join(dir, sessionenv.FileName)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("dry run wrote %s", path)
		}
	}
}

func TestConnectNamesClaudeSettingsAtATerminal(t *testing.T) {
	home, _ := sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t).terminal()
	h.ok("connect", "--from-env")
	if !strings.Contains(h.stdout.String(), filepath.Join(home, ".claude", "settings.json")) {
		t.Fatalf("connect did not name the settings file: %s", h.stdout)
	}
	h.mustNotContain(testToken)
}

// A session has already been started on the server by the time its files
// are written. A settings failure must not drop that session or start a
// second one. agent.env is kept and the command says how to retry.
func TestASettingsFailureKeepsASessionStartedWithTheSignIn(t *testing.T) {
	h, sessions := sessionHarness(t, sessionVaults[:1])
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := sessionenv.Dir()
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(settings, 0o700); err != nil {
		t.Fatal(err)
	}
	h.ok("connect", "--vault", "vlt_1")
	if got := h.object(); got["connected"] != true || got["settings_warning"] == nil {
		t.Fatalf("the started session was lost: %v", got)
	}
	if len(sessions.started) != 1 {
		t.Fatal("the settings failure started another session")
	}
	if token := sessionenv.HeldToken(dir); token != testRunToken {
		t.Fatal("the new session's token was not kept in agent.env")
	}
	h.mustNotContain(testRunToken)
}
