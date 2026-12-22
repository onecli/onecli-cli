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

const codexStubRoute = "GET /v1/credential-stubs/codex"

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
	home, dir := sessionHome(t)
	writeEnvFile(t, dir)
	return filepath.Join(home, ".codex", "auth.json")
}

func holdCodexAuth(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// apiCodexAuth is the auth.json the API gives for a vault with a ChatGPT
// sign-in, and apiKeyCodexAuth the one for a vault with API keys only.
const (
	apiCodexAuth = `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"tokens":{"id_token":"h.p.s","access_token":"onecli-managed",` +
		`"refresh_token":"onecli-managed","account_id":"acc_a"},"last_refresh":"2026-12-22T00:00:00Z"}`
	apiKeyCodexAuth = `{"auth_mode":"apikey","OPENAI_API_KEY":"onecli-managed"}`
)

func answersCodexAuth(content string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]string{"content": content})
	}
}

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
	if n := len(h.api.callsTo(codexStubRoute)); n != 0 {
		t.Errorf("%d calls for the stub with no API key, want 0", n)
	}
}

// A placeholder login that names an account is replaced once: the one an
// older version made up, or one the API gave for an account the vault may no
// longer have. The next run leaves the new one as it is.
func TestRunCodexReplacesAPlaceholderThatNamesAnAccountOnce(t *testing.T) {
	for name, held := range map[string]string{"an older version's": oldCodexAuth, "the API's": apiCodexAuth} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			holdCodexAuth(t, path, held)
			h := newHarness(t)
			h.key = testKey
			runAs(t, h, "codex")

			wantBuiltIn(t, path)
			if !strings.Contains(h.stderr.String(), "updated ~/.codex/auth.json") {
				t.Errorf("stderr does not say so: %s", h.stderr)
			}
			if n := len(h.api.callsTo(codexStubRoute)); n != 0 {
				t.Errorf("%d calls for the stub, want 0", n)
			}

			// Codex writes its own last_refresh: that alone is no reason to write.
			aged := strings.Replace(readFile(t, path), `"last_refresh": "2`, `"last_refresh": "1`, 1)
			holdCodexAuth(t, path, aged)
			runAs(t, newHarness(t), "codex")
			if got := readFile(t, path); got != aged {
				t.Errorf("written again: %s", got)
			}
		})
	}
}

// A person's own login, an API key and a file that is not JSON stay byte
// for byte, and nothing is asked of the API.
func TestRunCodexKeepsWhatIsThere(t *testing.T) {
	for name, mine := range map[string]string{
		"a ChatGPT login": `{"auth_mode":"chatgpt","tokens":{"id_token":"a.b.c","access_token":"mine","refresh_token":"r","account_id":"acc"}}`,
		"an API key":      apiKeyCodexAuth,
		"not JSON":        `onecli-managed`,
	} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			holdCodexAuth(t, path, mine)
			h := newHarness(t)
			h.key = testKey
			runAs(t, h, "codex")

			if got := readFile(t, path); got != mine {
				t.Errorf("auth.json = %s, want it untouched", got)
			}
			if n := len(h.api.callsTo(codexStubRoute)); n != 0 {
				t.Errorf("%d calls for the stub, want 0", n)
			}
		})
	}
}

// With an API key and no file, the API says when the vault holds only API
// keys. Any other answer gives the built-in login, and so does a ChatGPT
// login: its account can be another vault's than the run's.
func TestRunCodexTakesOnlyAnAPIKeyLoginFromTheAPI(t *testing.T) {
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		taken  bool
	}{
		"API keys only":   {answersCodexAuth(apiKeyCodexAuth), true},
		"a ChatGPT login": {answersCodexAuth(apiCodexAuth), false},
		"an empty stub":   {answersCodexAuth(""), false},
		"no vault named": {func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 401, "unauthorized", "no vault")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			path := codexSession(t)
			h := newHarness(t)
			h.key = testKey
			h.api.on(codexStubRoute, tc.answer)
			runAs(t, h, "codex")

			if !tc.taken {
				wantBuiltIn(t, path)
			} else if got := readFile(t, path); got != apiKeyCodexAuth {
				t.Errorf("auth.json = %s, want the API's", got)
			}
			if n := len(h.api.callsTo(codexStubRoute)); n != 1 {
				t.Errorf("%d calls for the stub, want 1", n)
			}
		})
	}
}

// A login the person makes while the API is asked stays.
func TestRunCodexKeepsALoginMadeMeanwhile(t *testing.T) {
	const mine = `{"auth_mode":"chatgpt","tokens":{"access_token":"mine"}}`
	path := codexSession(t)
	h := newHarness(t)
	h.key = testKey
	h.api.on(codexStubRoute, func(w http.ResponseWriter, r *http.Request) {
		holdCodexAuth(t, path, mine)
		answersCodexAuth(apiKeyCodexAuth)(w, r)
	})
	runAs(t, h, "codex")
	if got := readFile(t, path); got != mine {
		t.Errorf("auth.json = %s, want the person's", got)
	}
}

// A dry run writes no login, and leaves the old placeholder.
func TestRunCodexDryRunWritesNoLogin(t *testing.T) {
	path := codexSession(t)
	holdCodexAuth(t, path, oldCodexAuth)
	standIn(t, "codex")
	newHarness(t).ok("run", "--dry-run", "--", "codex")
	if got := readFile(t, path); got != oldCodexAuth {
		t.Errorf("a dry run wrote %s", got)
	}
}
