package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/output"
)

func openClawHome(t *testing.T, body string) string {
	t.Helper()
	home := t.TempDir()
	if body != "" {
		dir := filepath.Join(home, ".openclaw")
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "openclaw.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestOpenClawModel(t *testing.T) {
	noEnv := func(string) string { return "" }
	agent := []string{"agent", "--local", "-m", "hi"}
	const primary = `{"agents":{"defaults":{"model":{"primary":"anthropic/claude-x"}}}}`

	tests := []struct {
		name string
		body string
		args []string
		want string
	}{
		{"fresh install, no config", "", agent, ""},
		{"config without a model", `{"gateway":{"port":18789}}`, agent, ""},
		{"primary set", primary, agent, "anthropic/claude-x"},
		{"model as a string", `{"agents":{"defaults":{"model":"openai/gpt-x"}}}`, agent, "openai/gpt-x"},
		{"json5 config is not judged", "{ // comment\n agents: {} }", agent, ""},
		{"--model wins over the config", primary, []string{"agent", "--model", "openrouter/x/y", "-m", "hi"}, "openrouter/x/y"},
		{"--model= form", "", []string{"agent", "--model=xai/grok-x"}, "xai/grok-x"},
		{"long-lived gateway", primary, []string{"gateway", "run"}, "anthropic/claude-x"},
		{"setup command makes no model call", primary, []string{"models", "set", "anthropic/claude-y"}, ""},
		{"another profile is not read", primary, []string{"--profile", "work", "agent", "-m", "hi"}, ""},
		{"help", primary, []string{"--help"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := openClawModel(tt.args, noEnv, openClawHome(t, tt.body)); got != tt.want {
				t.Errorf("openClawModel(%v) = %q, want %q", tt.args, got, tt.want)
			}
		})
	}

	t.Run("OPENCLAW_CONFIG_PATH wins", func(t *testing.T) {
		custom := filepath.Join(t.TempDir(), "custom.json")
		if err := os.WriteFile(custom, []byte(primary), 0o600); err != nil {
			t.Fatal(err)
		}
		env := func(k string) string {
			if k == "OPENCLAW_CONFIG_PATH" {
				return custom
			}
			return ""
		}
		if got := openClawModel(agent, env, openClawHome(t, "")); got != "anthropic/claude-x" {
			t.Errorf("got %q", got)
		}
	})
}

func TestOpenClawProviderCall(t *testing.T) {
	tests := []struct {
		model, host string
		ok          bool
	}{
		{"anthropic/claude-x", "api.anthropic.com", true},
		{"OpenAI/gpt-x", "api.openai.com", true},
		{"openrouter/anthropic/claude-x", "openrouter.ai", true},
		{"ollama/llama3", "", false}, // local: no vault key expected
		{"claude-x", "", false},      // no provider part
	}
	for _, tt := range tests {
		_, host, ok := openClawProviderCall(tt.model)
		if ok != tt.ok || host != tt.host {
			t.Errorf("openClawProviderCall(%q) = %q, %v; want %q, %v", tt.model, host, ok, tt.host, tt.ok)
		}
	}
}

type fakeOpenClawAPI struct {
	check     agentapi.Check
	checkErr  error
	checked   string
	meErr     error
	originErr error
}

func (f *fakeOpenClawAPI) CheckCall(_ context.Context, _, method, rawURL string) (agentapi.Check, error) {
	f.checked = method + " " + rawURL
	return f.check, f.checkErr
}

func (f *fakeOpenClawAPI) Me(context.Context, string) (agentapi.Self, error) {
	return agentapi.Self{Vault: agentapi.IDName{ID: "lhnojmifhyjqyshv", Name: "Personal"}}, f.meErr
}

func (f *fakeOpenClawAPI) AppOrigin(context.Context) (string, error) {
	return "https://app.onecli.sh", f.originErr
}

func TestMaybeWarnOpenClawNoKey(t *testing.T) {
	noEnv := func(string) string { return "" }
	const primary = `{"agents":{"defaults":{"model":{"primary":"anthropic/claude-x"}}}}`
	agent := []string{"agent", "--local", "-m", "hi"}

	run := func(t *testing.T, api *fakeOpenClawAPI, cred, body string, args []string) string {
		t.Helper()
		var stderr bytes.Buffer
		out := output.NewPrinter(&output.Streams{Out: &bytes.Buffer{}, Err: &stderr}, output.ModeText, nil)
		maybeWarnOpenClawNoKey(context.Background(), out, api, cred, args, noEnv, openClawHome(t, body))
		return stderr.String()
	}

	t.Run("no key in the vault: says what is missing and where to add it", func(t *testing.T) {
		api := &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}}
		got := run(t, api, "oc_agent_x", primary, agent)
		for _, want := range []string{
			`the vault "Personal" has no key for api.anthropic.com`,
			"anthropic/claude-x",
			"Couldn't sign in to the AI service",
			"https://app.onecli.sh/w/lhnojmifhyjqyshv",
			"Do not run 'openclaw configure'",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("warning lacks %q:\n%s", want, got)
			}
		}
		if api.checked != "POST https://api.anthropic.com/v1/messages" {
			t.Errorf("checked %q", api.checked)
		}
	})

	t.Run("the vault unreadable: still warns, without a link", func(t *testing.T) {
		api := &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}, meErr: errors.New("boom")}
		got := run(t, api, "oc_agent_x", primary, agent)
		if !strings.Contains(got, "this agent's vault has no key for api.anthropic.com") || strings.Contains(got, "https://") {
			t.Errorf("got:\n%s", got)
		}
	})

	silent := []struct {
		name string
		api  *fakeOpenClawAPI
		cred string
		body string
		args []string
	}{
		{"the vault has the key", &fakeOpenClawAPI{check: agentapi.Check{Decision: "allowed"}}, "oc_agent_x", primary, agent},
		{"the call needs approval", &fakeOpenClawAPI{check: agentapi.Check{Decision: "needs_approval"}}, "oc_agent_x", primary, agent},
		{"the check failed", &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}, checkErr: errors.New("down")}, "oc_agent_x", primary, agent},
		{"no model set", &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}}, "oc_agent_x", "", agent},
		{"an unlisted provider", &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}}, "oc_agent_x", `{"agents":{"defaults":{"model":"ollama/llama3"}}}`, agent},
		{"no agent credential", &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}}, "", primary, agent},
		{"a setup command", &fakeOpenClawAPI{check: agentapi.Check{Decision: "no_item"}}, "oc_agent_x", primary, []string{"configure"}},
	}
	for _, tt := range silent {
		t.Run("silent: "+tt.name, func(t *testing.T) {
			if got := run(t, tt.api, tt.cred, tt.body, tt.args); got != "" {
				t.Errorf("want nothing, got:\n%s", got)
			}
		})
	}
}
