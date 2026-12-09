package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeHasOwnLogin(t *testing.T) {
	cases := []struct {
		name  string
		env   []string
		files map[string]string // home-relative path: content
		want  bool
	}{
		{name: "a machine nobody signed Claude Code in on", want: false},
		{name: "started before, never signed in", files: map[string]string{".claude.json": `{"hasCompletedOnboarding":true,"oauthAccount":null}`, ".claude/settings.json": `{"hooks":{}}`}, want: false},
		{name: "an API key in the shell", env: []string{"ANTHROPIC_API_KEY=sk-ant-mine"}, want: true},
		{name: "a subscription token in the shell", env: []string{"CLAUDE_CODE_OAUTH_TOKEN=tok"}, want: true},
		{name: "another provider", env: []string{"CLAUDE_CODE_USE_BEDROCK=1"}, want: true},
		{name: "an empty variable is no login", env: []string{"ANTHROPIC_API_KEY="}, want: false},
		{name: "a subscription login", files: map[string]string{".claude.json": `{"oauthAccount":{"emailAddress":"dana@acme.test"}}`}, want: true},
		{name: "a console key", files: map[string]string{".claude.json": `{"primaryApiKey":"sk-ant-x"}`}, want: true},
		{name: "a credentials file", files: map[string]string{".claude/.credentials.json": `{}`}, want: true},
		{name: "a key helper", files: map[string]string{".claude/settings.json": `{"apiKeyHelper":"/bin/key"}`}, want: true},
		{name: "a state file that cannot be read counts as a login", files: map[string]string{".claude.json": `{not json`}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			for rel, content := range tc.files {
				writeTestFile(t, filepath.Join(home, rel), content)
			}
			if got := claudeHasOwnLogin(tc.env, home); got != tc.want {
				t.Fatalf("claudeHasOwnLogin = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("CLAUDE_CONFIG_DIR moves both files", func(t *testing.T) {
		home, custom := t.TempDir(), t.TempDir()
		writeTestFile(t, filepath.Join(custom, ".claude.json"), `{"oauthAccount":{"emailAddress":"dana@acme.test"}}`)
		if !claudeHasOwnLogin([]string{"CLAUDE_CONFIG_DIR=" + custom}, home) {
			t.Fatal("the login under CLAUDE_CONFIG_DIR was not seen")
		}
	})
}

func TestClaudeGatewayLogin(t *testing.T) {
	t.Run("no login: a placeholder sign-in and no file written", func(t *testing.T) {
		home := t.TempDir()
		env := claudeGatewayLogin([]string{"PATH=/bin"}, home)
		if firstEnv(env, "CLAUDE_CODE_OAUTH_TOKEN") != claudeTokenPlaceholder {
			t.Fatalf("env = %v", env)
		}
		if firstEnv(env, "ANTHROPIC_API_KEY") != "" {
			t.Fatalf("an API key was set: %v", env)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Fatalf("wrote into the home folder: %v", entries)
		}
	})
	t.Run("a login: nothing is touched", func(t *testing.T) {
		home := t.TempDir()
		state := `{"oauthAccount":{"emailAddress":"dana@acme.test"}}`
		writeTestFile(t, filepath.Join(home, ".claude.json"), state)
		in := []string{"PATH=/bin"}
		env := claudeGatewayLogin(in, home)
		if !slices.Equal(env, in) {
			t.Fatalf("env = %v", env)
		}
		if after, _ := os.ReadFile(filepath.Join(home, ".claude.json")); string(after) != state {
			t.Fatalf("state rewritten: %s", after)
		}
	})
	t.Run("the person's own key wins", func(t *testing.T) {
		env := claudeGatewayLogin([]string{"ANTHROPIC_API_KEY=sk-ant-mine"}, t.TempDir())
		if firstEnv(env, "CLAUDE_CODE_OAUTH_TOKEN") != "" {
			t.Fatalf("env = %v", env)
		}
	})
}
