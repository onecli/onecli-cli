package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/update"
)

func TestEnvDefault(t *testing.T) {
	t.Setenv("ONECLI_ENV", "")
	if got := Env(); got != "production" {
		t.Errorf("Env() = %q, want production", got)
	}
}

func TestEnvDev(t *testing.T) {
	t.Setenv("ONECLI_ENV", "dev")
	if got := Env(); got != "dev" {
		t.Errorf("Env() = %q, want dev", got)
	}
}

func TestEnvUnknownValueDefaultsToProduction(t *testing.T) {
	t.Setenv("ONECLI_ENV", "staging")
	if got := Env(); got != "production" {
		t.Errorf("Env() = %q, want production (unknown value should default)", got)
	}
}

func TestAPIHostDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_API_HOST", "")
	// Env var not set and no config file → default
	got := APIHost()
	if got != "https://api.onecli.sh" {
		t.Errorf("APIHost() = %q, want default", got)
	}
}

func TestAPIHostEnvOverride(t *testing.T) {
	t.Setenv("ONECLI_API_HOST", "http://localhost:3000")
	got := APIHost()
	if got != "http://localhost:3000" {
		t.Errorf("APIHost() = %q, want env var value", got)
	}
}

func TestAPIKeyFromEnv(t *testing.T) {
	t.Setenv("ONECLI_API_KEY", "oc_envkey")
	if got := APIKeyFromEnv(); got != "oc_envkey" {
		t.Errorf("APIKeyFromEnv() = %q, want oc_envkey", got)
	}
}

func TestAPIKeyFromEnvEmpty(t *testing.T) {
	t.Setenv("ONECLI_API_KEY", "")
	if got := APIKeyFromEnv(); got != "" {
		t.Errorf("APIKeyFromEnv() = %q, want empty", got)
	}
}

func TestGetConfigValueUnknownKey(t *testing.T) {
	_, err := GetConfigValue("nonexistent")
	if !errors.Is(err, ErrUnknownConfigKey) {
		t.Errorf("expected ErrUnknownConfigKey, got %v", err)
	}
}

func TestSetConfigValueUnknownKey(t *testing.T) {
	err := SetConfigValue("nonexistent", "value")
	if !errors.Is(err, ErrUnknownConfigKey) {
		t.Errorf("expected ErrUnknownConfigKey, got %v", err)
	}
}

func TestSetConfigValueEmptyURLRejected(t *testing.T) {
	for _, bad := range []string{"", "not a url", "ftp://x", "https://", "https://u:p@x.com", "https://x.com/?k=1", "https://x.com/#f", "https://x.com/\x1b"} {
		if err := SetConfigValue("api-host", bad); !errors.Is(err, ErrInvalidConfigValue) {
			t.Errorf("SetConfigValue(api-host, %q) = %v, want ErrInvalidConfigValue", bad, err)
		}
	}
}

func TestConfigFileRoundTrip(t *testing.T) {
	// Use temp dir as home to isolate config file
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_API_HOST", "")

	// Set a value
	if err := SetConfigValue("api-host", "http://custom:8080"); err != nil {
		t.Fatal(err)
	}

	// Read it back
	val, err := GetConfigValue("api-host")
	if err != nil {
		t.Fatal(err)
	}
	if val != "http://custom:8080" {
		t.Errorf("got %q, want %q", val, "http://custom:8080")
	}

	// Verify file exists
	path := filepath.Join(dir, ".onecli", "config.json")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("config file should exist at %s", path)
	}
}

func TestGetConfigValueAPIHostEnvTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")

	// Set file value
	_ = SetConfigValue("api-host", "http://from-file:8080")

	// Env var should win
	t.Setenv("ONECLI_API_HOST", "http://from-env:9090")
	val, err := GetConfigValue("api-host")
	if err != nil {
		t.Fatal(err)
	}
	if val != "http://from-env:9090" {
		t.Errorf("got %q, env var should take precedence", val)
	}
}

// "project" is a 2.x key nothing reads: a script that sets it keeps
// working, and ONECLI_PROJECT no longer changes what it reads back.
func TestProjectIsAStoredKeyOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_PROJECT", "env-proj")

	if err := SetConfigValue("project", "file-proj"); err != nil {
		t.Fatal(err)
	}
	val, err := GetConfigValue("project")
	if err != nil {
		t.Fatal(err)
	}
	if val != "file-proj" {
		t.Errorf("GetConfigValue(project) = %q, want the stored file-proj", val)
	}
}

func TestAgentDefault(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_AGENT", "")

	if got := Agent(); got != "" {
		t.Errorf("Agent() = %q, want empty", got)
	}
}

func TestAgentEnvOverride(t *testing.T) {
	t.Setenv("ONECLI_AGENT", "env-agent")
	if got := Agent(); got != "env-agent" {
		t.Errorf("Agent() = %q, want env-agent", got)
	}
}

func TestAgentFromConfigFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_AGENT", "")

	if err := SetConfigValue("agent", "file-agent"); err != nil {
		t.Fatal(err)
	}
	if got := Agent(); got != "file-agent" {
		t.Errorf("Agent() = %q, want file-agent", got)
	}
}

func TestAgentEnvTakesPrecedenceOverFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")

	_ = SetConfigValue("agent", "file-agent")
	t.Setenv("ONECLI_AGENT", "env-agent")

	if got := Agent(); got != "env-agent" {
		t.Errorf("Agent() = %q, env var should take precedence", got)
	}
}

func TestGetConfigValueAgentRespectsEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")

	_ = SetConfigValue("agent", "file-agent")
	t.Setenv("ONECLI_AGENT", "env-agent")

	val, err := GetConfigValue("agent")
	if err != nil {
		t.Fatal(err)
	}
	if val != "env-agent" {
		t.Errorf("GetConfigValue(agent) = %q, env var should take precedence", val)
	}
}

func TestSetConfigValueAgentRejectsInvalidIdentifier(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")

	// The agent value reaches URLs and shell contexts downstream — reject
	// hardened-input violations at the boundary, like the --agent flag does.
	for _, bad := range []string{"", "two words", "a?b", "a%20b", "../etc"} {
		if err := SetConfigValue("agent", bad); !errors.Is(err, ErrInvalidConfigValue) {
			t.Errorf("SetConfigValue(agent, %q) = %v, want ErrInvalidConfigValue", bad, err)
		}
	}
}

func TestGetConfigValueDefaultWhenNoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_API_HOST", "")

	val, err := GetConfigValue("api-host")
	if err != nil {
		t.Fatal(err)
	}
	if val != "https://api.onecli.sh" {
		t.Errorf("got %q, want default", val)
	}
}

func TestUpdateMode(t *testing.T) {
	for _, tc := range []struct {
		name, env, file string
		want            update.Mode
	}{
		{"default", "", "", update.Auto},
		{"from the config file", "", "notify", update.Notify},
		{"the variable over the file", "off", "notify", update.Off},
		{"a variable that is not a mode", "false", "auto", update.Off},
		{"a file value that is not a mode", "", "never", update.Off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("ONECLI_ENV", "")
			t.Setenv(update.ModeVar, tc.env)
			if tc.file != "" {
				// Written by hand: config set takes only a mode.
				path := filepath.Join(dir, ".onecli", "config.json")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(`{"update":"`+tc.file+`"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := UpdateMode(); got != tc.want {
				t.Errorf("UpdateMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSetConfigValueUpdateTakesOnlyAMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	if err := SetConfigValue("update", "sometimes"); !errors.Is(err, ErrInvalidConfigValue) {
		t.Fatalf("err = %v, want ErrInvalidConfigValue", err)
	}
	if err := SetConfigValue("update", "notify"); err != nil {
		t.Fatal(err)
	}
}
