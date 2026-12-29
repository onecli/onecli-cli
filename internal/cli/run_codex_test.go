package cli

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// oldCodexAuth is the placeholder login versions up to 3.24 wrote.
const oldCodexAuth = `{
  "auth_mode": "chatgpt",
  "OPENAI_API_KEY": null,
  "tokens": {
    "id_token": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJvbmVjbGktbWFuYWdlZCIsImVtYWlsIjoib25lY2xpQG9uZWNsaS5zaCIsImV4cCI6NDEwMjQ0NDgwMCwiaWF0IjoxNzM1Njg5NjAwLCJodHRwczovL2FwaS5vcGVuYWkuY29tL2F1dGgiOnsiY2hhdGdwdF9wbGFuX3R5cGUiOiJmcmVlIiwiY2hhdGdwdF91c2VyX2lkIjoib25lY2xpLW1hbmFnZWQiLCJjaGF0Z3B0X2FjY291bnRfaWQiOiJvbmVjbGktbWFuYWdlZCJ9fQ.b25lY2xpLW1hbmFnZWQtc2lnbmF0dXJl",
    "access_token": "onecli-managed",
    "refresh_token": "onecli-managed",
    "account_id": "onecli-managed"
  },
  "last_refresh": "2026-12-01T00:00:00Z"
}
`

// codexSession is a held session with no login for Codex, and the path
// Codex reads its login from.
func codexSession(t *testing.T) (authPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in agent is a shell script")
	}
	home := agentHome(t)
	return filepath.Join(home, ".codex", "auth.json")
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// apiCodexAuth is a placeholder ChatGPT login that names an account, as the
// API gives it.
const apiCodexAuth = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":"h.p.s","access_token":"onecli-managed",` +
	`"refresh_token":"onecli-managed","account_id":"acc_a"},"last_refresh":"2026-12-22T00:00:00Z"}`

// wantBuiltIn checks that path holds the built-in login.
func wantBuiltIn(t *testing.T, path string) {
	t.Helper()
	want, err := builtInCodexAuth()
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); codexAuthIn([]byte(got)).Tokens != codexAuthIn(want).Tokens {
		t.Errorf("auth.json = %s, want the built-in login", got)
	}
}

// Codex 0.156 and later refuses an account the real login does not have,
// and turns features off by the plan: the built-in login names neither.
func TestRunCodexGetsALoginThatNamesNoAccountAndNoPlan(t *testing.T) {
	path := codexSession(t)
	h := newHarness(t)
	runAs(t, h, "codex")

	got := readFile(t, path)
	var file struct {
		AuthMode string            `json:"auth_mode"`
		Tokens   map[string]string `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(got), &file); err != nil {
		t.Fatalf("%v in %s", err, got)
	}
	if file.AuthMode != "chatgpt" || file.Tokens["access_token"] != "onecli-managed" || file.Tokens["refresh_token"] != "onecli-managed" {
		t.Errorf("not the placeholder login: %s", got)
	}
	if account, named := file.Tokens["account_id"]; named {
		t.Errorf("account_id = %q, want none", account)
	}
	parts := strings.Split(file.Tokens["id_token"], ".")
	if len(parts) != 3 {
		t.Fatalf("id_token = %q, want three parts", file.Tokens["id_token"])
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Email string            `json:"email"`
		Auth  map[string]string `json:"https://api.openai.com/auth"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("%v in %s", err, payload)
	}
	if claims.Email == "" || len(claims.Auth) != 1 || claims.Auth["chatgpt_user_id"] == "" {
		t.Errorf("claims = %s, want an email and only the user id", payload)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode = %v, want 0600", mode)
	}
}

// A placeholder login that names an account is replaced once: the one an
// older version made up, or one the API gave for an account the vault may no
// longer have. The next run leaves the new one as it is.
func TestRunCodexReplacesAPlaceholderThatNamesAnAccountOnce(t *testing.T) {
	for name, held := range map[string]string{"an older version's": oldCodexAuth, "the API's": apiCodexAuth} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			put(t, path, held)
			h := newHarness(t)
			runAs(t, h, "codex")

			wantBuiltIn(t, path)
			if !strings.Contains(h.stderr.String(), "wrote "+path) {
				t.Errorf("stderr does not say so: %s", h.stderr)
			}

			// Codex writes its own last_refresh: that alone is no reason to write.
			aged := strings.Replace(readFile(t, path), `"last_refresh": "2`, `"last_refresh": "1`, 1)
			put(t, path, aged)
			runAs(t, newHarness(t), "codex")
			if got := readFile(t, path); got != aged {
				t.Errorf("written again: %s", got)
			}
		})
	}
}

// A person's own login, a setting that keeps logins in the system's keychain
// and a file that is not JSON stay as they are, and nothing is asked of the
// API.
func TestRunCodexKeepsWhatIsThere(t *testing.T) {
	for name, mine := range map[string]struct{ auth, config string }{
		"a ChatGPT login":           {`{"auth_mode":"chatgpt","tokens":{"id_token":"a.b.c","access_token":"mine","refresh_token":"r","account_id":"acc"}}`, ""},
		"an API key":                {`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-mine"}`, ""},
		"a key beside a stand-in":   {`{"OPENAI_API_KEY":"sk-mine","tokens":{"access_token":"onecli-managed"}}`, ""},
		"not JSON":                  {`onecli-managed`, ""},
		"a login in the keychain":   {"", "cli_auth_credentials_store = \"keyring\"\n"},
		"a login in either of both": {"", "model = \"x\"\ncli_auth_credentials_store = 'auto' # mine\n"},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			if mine.auth != "" {
				put(t, path, mine.auth)
			}
			if mine.config != "" {
				put(t, filepath.Join(filepath.Dir(path), "config.toml"), mine.config)
			}
			h := newHarness(t)
			runAs(t, h, "codex")

			if data, err := os.ReadFile(path); mine.auth == "" && !os.IsNotExist(err) || string(data) != mine.auth {
				t.Errorf("auth.json = %s (%v), want it untouched", data, err)
			}
			if n := len(h.api.callsTo(sessionServicesRoute)); n != 0 {
				t.Errorf("%d calls for the services, want 0", n)
			}
		})
	}
}

// The login follows the kind of OpenAI key the run's session holds, also
// where a stand-in of the other kind is there: with a ChatGPT login Codex
// calls a host an API key is not for, and the other way round. Without an
// answer, or an OpenAI key, it is a ChatGPT login.
func TestRunCodexsLoginFollowsTheKindOfKeyTheSessionHolds(t *testing.T) {
	builtIn, err := builtInCodexAuth()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		services []string
		held     string
		mode     string
	}{
		"an API key":                      {[]string{"openai-key"}, "", "apikey"},
		"an API key and the other login":  {[]string{"openai-key"}, string(builtIn), "apikey"},
		"a ChatGPT sign-in":               {[]string{"openai"}, "", "chatgpt"},
		"a sign-in and the other login":   {[]string{"openai"}, codexAPIKeyStandIn, "chatgpt"},
		"both":                            {[]string{"openai", "openai-key"}, "", "chatgpt"},
		"no OpenAI key":                   {[]string{"anthropic"}, "", "chatgpt"},
		"services that could not be read": {nil, "", "chatgpt"},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			if c.held != "" {
				put(t, path, c.held)
			}
			h := newHarness(t)
			modelServices(h, c.services...)
			if c.services == nil {
				h.api.on(sessionServicesRoute, session(func(w http.ResponseWriter, _ *http.Request) {
					writeV2Error(w, 500, "internal", "boom")
				}))
			}
			runAs(t, h, "codex")
			data := []byte(readFile(t, path))
			if got := codexAuthIn(data); got.AuthMode != c.mode || !codexStandIn(data) {
				t.Errorf("auth.json = %s, want a stand-in of the %s kind", data, c.mode)
			}
			if c.services == nil && !strings.Contains(h.stderr.String(), "could not read the session's services") {
				t.Errorf("stderr does not say the services were not read: %s", h.stderr)
			}
		})
	}
}

// A login the person makes while the API is asked stays.
func TestRunCodexKeepsALoginMadeMeanwhile(t *testing.T) {
	const mine = `{"auth_mode":"chatgpt","tokens":{"access_token":"mine"}}`
	path := codexSession(t)
	h := newHarness(t)
	h.api.on(sessionServicesRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		put(t, path, mine)
		writeJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": nil})
	}))
	runAs(t, h, "codex")
	if got := readFile(t, path); got != mine {
		t.Errorf("auth.json = %s, want the person's", got)
	}
}

// Codex reads its login in the folder CODEX_HOME names: the stand-in goes
// there.
func TestRunCodexsLoginIsInTheFolderCodexReads(t *testing.T) {
	path := codexSession(t)
	custom := filepath.Join(t.TempDir(), "codex")
	t.Setenv("CODEX_HOME", custom)
	runAs(t, newHarness(t), "codex")
	wantBuiltIn(t, filepath.Join(custom, "auth.json"))
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("a login in a folder Codex does not read (%v)", err)
	}
}

// A dry run writes no login, and leaves the old placeholder.
func TestRunCodexDryRunWritesNoLogin(t *testing.T) {
	path := codexSession(t)
	put(t, path, oldCodexAuth)
	standIn(t, "codex")
	newHarness(t).ok("run", "--dry-run", "--", "codex")
	if got := readFile(t, path); got != oldCodexAuth {
		t.Errorf("a dry run wrote %s", got)
	}
}
