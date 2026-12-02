package cli

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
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
		env, placeholder := claudeGatewayLogin([]string{"PATH=/bin"}, home)
		if !placeholder || firstEnv(env, "CLAUDE_CODE_OAUTH_TOKEN") != claudeTokenPlaceholder {
			t.Fatalf("env = %v, placeholder = %v", env, placeholder)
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
		env, placeholder := claudeGatewayLogin(in, home)
		if placeholder || !slices.Equal(env, in) {
			t.Fatalf("env = %v, placeholder = %v", env, placeholder)
		}
		if after, _ := os.ReadFile(filepath.Join(home, ".claude.json")); string(after) != state {
			t.Fatalf("state rewritten: %s", after)
		}
	})
	t.Run("the person's own key wins", func(t *testing.T) {
		env, placeholder := claudeGatewayLogin([]string{"ANTHROPIC_API_KEY=sk-ant-mine"}, t.TempDir())
		if placeholder || firstEnv(env, "CLAUDE_CODE_OAUTH_TOKEN") != "" {
			t.Fatalf("env = %v", env)
		}
	})
}

func TestClaudeVaultNote(t *testing.T) {
	noItem := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"decision": "no_item", "reason": "No item of the agent's serves this host and path."})
	}
	t.Run("no Anthropic item: says so and links to the vault", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.api.on("POST /v2/agents/me/check", noItem)
		note := strings.Join(h.factory().claudeVaultNote(context.Background()), "\n")
		if !strings.Contains(note, "no Claude subscription or Anthropic API key yet") || !strings.Contains(note, "https://app.example.com/w/vlt_1") {
			t.Fatalf("note = %q", note)
		}
		if strings.Contains(note, testCred) {
			t.Fatal("the note holds the credential")
		}
	})
	t.Run("no dashboard address: says where in words", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.api.on("POST /v2/agents/me/check", noItem)
		h.api.on("GET /v1/instance", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
		note := strings.Join(h.factory().claudeVaultNote(context.Background()), "\n")
		if !strings.Contains(note, "in your vault in the OneCLI dashboard") || strings.Contains(note, "http") {
			t.Fatalf("note = %q", note)
		}
	})
	t.Run("an item serves Anthropic: nothing to say", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		if note := h.factory().claudeVaultNote(context.Background()); note != nil {
			t.Fatalf("note = %q", note)
		}
	})
	t.Run("the check fails: nothing to say", func(t *testing.T) {
		agentEnv(t)
		t.Setenv(agentenv.CredentialVar, testCred)
		h := newHarness(t)
		h.api.on("POST /v2/agents/me/check", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
		if note := h.factory().claudeVaultNote(context.Background()); note != nil {
			t.Fatalf("note = %q", note)
		}
	})
	t.Run("not connected: no call, nothing to say", func(t *testing.T) {
		agentEnv(t)
		h := newHarness(t)
		if note := h.factory().claudeVaultNote(context.Background()); note != nil {
			t.Fatalf("note = %q", note)
		}
		if calls := h.api.callsTo("POST /v2/agents/me/check"); len(calls) != 0 {
			t.Fatal("checked with no credential")
		}
	})
}
