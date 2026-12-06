package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenClawNeedsModelHint(t *testing.T) {
	noEnv := func(string) string { return "" }
	write := func(t *testing.T, body string) string {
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
	agent := []string{"agent", "--local", "-m", "hi"}

	tests := []struct {
		name string
		body string
		args []string
		want bool
	}{
		{"fresh install, no config", "", agent, true},
		{"config without a model", `{"gateway":{"port":18789}}`, agent, true},
		{"empty primary", `{"agents":{"defaults":{"model":{"primary":""}}}}`, agent, true},
		{"primary set", `{"agents":{"defaults":{"model":{"primary":"anthropic/claude-x"}}}}`, agent, false},
		{"model as a string", `{"agents":{"defaults":{"model":"anthropic/claude-x"}}}`, agent, false},
		{"json5 config is not judged", "{ // comment\n agents: {} }", agent, false},
		{"the run names a model", "", []string{"agent", "--local", "--model", "anthropic/claude-x", "-m", "hi"}, false},
		{"setting the model", "", []string{"models", "set", "anthropic/claude-x"}, false},
		{"guided setup", "", []string{"onboard"}, false},
		{"another profile", "", []string{"--profile", "work", "agent", "-m", "hi"}, false},
		{"help", "", []string{"--help"}, false},
		{"long-lived gateway", "", []string{"gateway", "run"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := write(t, tt.body)
			if got := openClawNeedsModelHint(tt.args, noEnv, home); got != tt.want {
				t.Errorf("openClawNeedsModelHint(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}

	t.Run("OPENCLAW_CONFIG_PATH wins", func(t *testing.T) {
		home := write(t, "") // no config under home
		custom := filepath.Join(t.TempDir(), "custom.json")
		if err := os.WriteFile(custom, []byte(`{"agents":{"defaults":{"model":{"primary":"anthropic/claude-x"}}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := func(k string) string {
			if k == "OPENCLAW_CONFIG_PATH" {
				return custom
			}
			return ""
		}
		if openClawNeedsModelHint(agent, env, home) {
			t.Error("a model set in OPENCLAW_CONFIG_PATH must silence the hint")
		}
	})
}
