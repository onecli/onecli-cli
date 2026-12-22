package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/skill"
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

func TestAuthKeyFromEnv(t *testing.T) {
	t.Setenv("ONECLI_AUTH_KEY", "oc_auth_envkey")
	if got := AuthKeyFromEnv(); got != "oc_auth_envkey" {
		t.Errorf("AuthKeyFromEnv() = %q, want oc_auth_envkey", got)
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

// The config folder and file are for their owner alone.
func TestConfigIsWrittenForItsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Unix modes on Windows")
	}
	t.Setenv("HOME", t.TempDir())
	if err := SetConfigValue("update", "notify"); err != nil {
		t.Fatal(err)
	}
	path, err := ConfigFilePath()
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", p, got, want)
		}
	}
}

// ONECLI_CREDENTIALS_DIR names another folder for the sign-in, made for
// its owner alone. With it unset the folder is the one in the home folder,
// and dev keeps its own.
func TestCredentialsDirCanBeNamed(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(envVar, "")
	t.Setenv(CredentialsDirVar, "")
	got, err := CredentialsDir()
	if err != nil || got != filepath.Join(home, credentialsDirProd) {
		t.Fatalf("CredentialsDir() = %q, %v, want the folder in the home folder", got, err)
	}

	named := filepath.Join(t.TempDir(), "an app", "onecli")
	t.Setenv(CredentialsDirVar, named+string(filepath.Separator))
	// The named folder wins over dev's too: it is one sign-in, wherever it is used.
	t.Setenv(envVar, envDev)
	got, err = CredentialsDir()
	if err != nil || got != named {
		t.Fatalf("CredentialsDir() = %q, %v, want %q", got, err, named)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(named)
		if err != nil {
			t.Fatal(err)
		}
		if mode := st.Mode().Perm(); mode != 0o700 {
			t.Errorf("%s has mode %o, want 700", named, mode)
		}
	}
	// Nothing was made in the home folder for it.
	if _, err := os.Stat(filepath.Join(home, credentialsDirDev)); !os.IsNotExist(err) {
		t.Errorf("the home folder got a credentials folder too: %v", err)
	}
}

// A relative folder would be another one in each working folder.
func TestCredentialsDirRefusesARelativePath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(CredentialsDirVar, filepath.Join("some", "folder"))
	if dir, err := CredentialsDir(); err == nil || !strings.Contains(err.Error(), CredentialsDirVar) {
		t.Fatalf("CredentialsDir() = %q, %v, want a refusal that names the variable", dir, err)
	}
}

// NamedCredentialsDir is the named folder's path alone, which an enforced
// run asks for before it starts anything. It says the folder
// CredentialsDir uses, and it makes nothing: a refused run must not leave
// a folder behind.
func TestNamedCredentialsDirSaysTheFolderAndMakesNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(CredentialsDirVar, "")
	if got, err := NamedCredentialsDir(); err != nil || got != "" {
		t.Fatalf("with the variable unset: %q, %v", got, err)
	}

	named := filepath.Join(t.TempDir(), "an app", "onecli")
	t.Setenv(CredentialsDirVar, named+string(filepath.Separator))
	got, err := NamedCredentialsDir()
	if err != nil || got != named {
		t.Fatalf("NamedCredentialsDir() = %q, %v, want %q", got, err, named)
	}
	if _, err := os.Stat(named); !os.IsNotExist(err) {
		t.Fatalf("the folder was made: %v", err)
	}
	if used, err := CredentialsDir(); err != nil || used != got {
		t.Fatalf("CredentialsDir() = %q, %v: not the folder NamedCredentialsDir says", used, err)
	}

	t.Setenv(CredentialsDirVar, filepath.Join("some", "folder"))
	if got, err := NamedCredentialsDir(); err == nil || got != "" || !strings.Contains(err.Error(), CredentialsDirVar) {
		t.Fatalf("a relative path: %q, %v, want a refusal that names the variable", got, err)
	}
}

// An API is named by the variable or by api-host in the config file. The
// hosted default that APIHost falls back to is not a name.
func TestAPIHostNamed(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	t.Setenv(apiHostVar, "")
	if APIHostNamed() {
		t.Fatal("nothing is named, yet APIHostNamed is true")
	}
	if APIHost() != defaultAPIHost {
		t.Fatalf("APIHost = %q", APIHost())
	}
	t.Setenv(apiHostVar, "http://127.0.0.1:1")
	if !APIHostNamed() {
		t.Fatal("the variable names an API")
	}
	t.Setenv(apiHostVar, "")
	if err := SetConfigValue("api-host", "http://127.0.0.1:2"); err != nil {
		t.Fatal(err)
	}
	if !APIHostNamed() || APIHost() != "http://127.0.0.1:2" {
		t.Fatalf("the config file names an API: named %v, host %q", APIHostNamed(), APIHost())
	}
}

// The keys leave the process's environment as it starts, so nothing it
// starts inherits one, and the run goes on answering with them from its
// memory. Keys an earlier onecli handed over stand in for a variable
// that is gone, and a variable set since wins.
func TestTakeKeysFromEnvMovesThemToMemory(t *testing.T) {
	t.Setenv(APIKeyVar, "oc_key_in_the_env")
	t.Setenv(AuthKeyVar, "")
	t.Cleanup(func() { TakeKeysFromEnv(nil, nil) })
	TakeKeysFromEnv(map[string]string{AuthKeyVar: "oc_auth_handed_over", "OTHER": "not a key"}, nil)
	for _, name := range KeyVars {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s is still in the environment", name)
		}
	}
	if APIKeyFromEnv() != "oc_key_in_the_env" || AuthKeyFromEnv() != "oc_auth_handed_over" || KeyFromEnv("OTHER") != "" {
		t.Fatalf("after the keys were taken: API key %q, auth key %q", APIKeyFromEnv(), AuthKeyFromEnv())
	}
	t.Setenv(APIKeyVar, "oc_key_set_since")
	if got := APIKeyFromEnv(); got != "oc_key_set_since" {
		t.Errorf("a variable set since does not win: %q", got)
	}
	if got := EnvKeysLost(); got != "" {
		t.Errorf("keys that were taken read as lost: %q", got)
	}
}

// Keys that could not be read back are said as lost, with the reason, and
// none is held. Taking them again clears it.
func TestTakeKeysFromEnvSaysKeysItLost(t *testing.T) {
	t.Setenv(APIKeyVar, "")
	t.Setenv(AuthKeyVar, "")
	t.Cleanup(func() { TakeKeysFromEnv(nil, nil) })
	TakeKeysFromEnv(nil, errors.New("nothing was handed over"))
	if got := EnvKeysLost(); got != "nothing was handed over" {
		t.Fatalf("EnvKeysLost = %q", got)
	}
	if APIKeyFromEnv() != "" || AuthKeyFromEnv() != "" {
		t.Fatal("a key is held though the keys were lost")
	}
	TakeKeysFromEnv(nil, nil)
	if got := EnvKeysLost(); got != "" {
		t.Fatalf("EnvKeysLost after a clean take = %q", got)
	}
}

// Another process's environment holds no key: not the variables that
// name one, and not a copy of a key under any other name, whether the
// key came in a variable or is held from somewhere else.
func TestWithoutKeysDropsEveryCopyOfAKey(t *testing.T) {
	const envKey, held = "oc_key_in_the_env", "oc_auth_held_in_memory"
	got := WithoutKeys([]string{
		"TERM=xterm",
		APIKeyVar + "=" + envKey,
		AuthKeyVar + "=",
		"MY_COPY=" + envKey,
		"A_URL=https://user:" + held + "@example.com",
		"EMPTY=",
		"LANG=C",
	}, held, "")
	if want := []string{"TERM=xterm", "EMPTY=", "LANG=C"}; !slices.Equal(got, want) {
		t.Fatalf("WithoutKeys = %q, want %q", got, want)
	}
}

func TestSkillMode(t *testing.T) {
	for _, tc := range []struct {
		name, env, file string
		want            skill.Mode
	}{
		{"default", "", "", skill.Auto},
		{"from the config file", "", "off", skill.Off},
		{"the variable over the file", "auto", "off", skill.Auto},
		{"a variable that is not a mode", "false", "auto", skill.Off},
		{"a file value that is not a mode", "", "notify", skill.Off},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("ONECLI_ENV", "")
			t.Setenv(skill.ModeVar, tc.env)
			if tc.file != "" {
				// Written by hand: config set takes only a mode.
				path := filepath.Join(dir, ".onecli", "config.json")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(`{"skill":"`+tc.file+`"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := SkillMode(); got != tc.want {
				t.Errorf("SkillMode() = %q, want %q", got, tc.want)
			}
			if got, err := GetConfigValue("skill"); err != nil || got != string(tc.want) {
				t.Errorf("GetConfigValue(skill) = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestSetConfigValueSkillTakesOnlyAMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	for _, bad := range []string{"sometimes", "notify", ""} {
		if err := SetConfigValue("skill", bad); !errors.Is(err, ErrInvalidConfigValue) {
			t.Fatalf("err = %v, want ErrInvalidConfigValue", err)
		}
	}
	for _, mode := range []string{"auto", "off"} {
		if err := SetConfigValue("skill", mode); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBrowser(t *testing.T) {
	for _, tc := range []struct {
		name, env, file string
		want            BrowserMode
	}{
		{"default", "", "", BrowserAuto},
		{"from the config file", "", "off", BrowserOff},
		{"the variable over the file", "auto", "off", BrowserAuto},
		{"the variable turns it off", "off", "auto", BrowserOff},
		{"a variable that is not a mode", "false", "auto", BrowserOff},
		{"a file value that is not a mode", "", "notify", BrowserOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HOME", dir)
			t.Setenv("ONECLI_ENV", "")
			t.Setenv(BrowserVar, tc.env)
			if tc.file != "" {
				// Written by hand: config set takes only a mode.
				path := filepath.Join(dir, ".onecli", "config.json")
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(`{"browser":"`+tc.file+`"}`), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := Browser(); got != tc.want {
				t.Errorf("Browser() = %q, want %q", got, tc.want)
			}
			if got, err := GetConfigValue("browser"); err != nil || got != string(tc.want) {
				t.Errorf("GetConfigValue(browser) = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestSetConfigValueBrowserTakesOnlyAMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	t.Setenv(BrowserVar, "")
	for _, bad := range []string{"sometimes", "notify", "on", ""} {
		if err := SetConfigValue("browser", bad); !errors.Is(err, ErrInvalidConfigValue) {
			t.Fatalf("%q: err = %v, want ErrInvalidConfigValue", bad, err)
		}
	}
	for _, mode := range []string{"off", "auto"} {
		if err := SetConfigValue("browser", mode); err != nil {
			t.Fatal(err)
		}
		if got, err := GetConfigValue("browser"); err != nil || got != mode {
			t.Fatalf("after set %s: %q, %v", mode, got, err)
		}
	}
	if err := UnsetConfigValue("browser"); err != nil || Browser() != BrowserAuto {
		t.Fatalf("unset: %v, mode %q", err, Browser())
	}
}
