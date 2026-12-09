package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// The one rule for which credential a command uses, for every mix of
// stored and environment keys: starting a session takes the auth key,
// else the API key. Reading takes the API key, else the auth key. Managing
// takes the API key alone. A key in the environment is the whole sign-in
// of the run: nothing stored is used with it, not even the other kind.
func TestWhichCredentialACommandUses(t *testing.T) {
	const (
		storedAPI, storedAuth = "oc_key_stored_KEY111", "oc_auth_stored_KEY222"
		envAPI, envAuth       = "oc_key_env_KEY333", "oc_auth_env_KEY444"
		// The answers that are no key.
		none      = exitcode.CodeAuthRequired
		forbidden = exitcode.CodeForbidden
	)
	for _, tc := range []struct {
		name                  string
		stored, env           auth.SignIn
		owner, starter, reads string
	}{
		{name: "nothing", owner: none, starter: none, reads: none},
		{name: "stored: an API key (a sign-in from before identities)", stored: auth.SignIn{APIKey: storedAPI},
			owner: storedAPI, starter: storedAPI, reads: storedAPI},
		{name: "stored: an auth key (login --use-only)", stored: auth.SignIn{AuthKey: storedAuth},
			owner: forbidden, starter: storedAuth, reads: storedAuth},
		{name: "stored: both (a plain login)", stored: auth.SignIn{APIKey: storedAPI, AuthKey: storedAuth},
			owner: storedAPI, starter: storedAuth, reads: storedAPI},
		{name: "environment: an API key", env: auth.SignIn{APIKey: envAPI},
			owner: envAPI, starter: envAPI, reads: envAPI},
		{name: "environment: an auth key", env: auth.SignIn{AuthKey: envAuth},
			owner: forbidden, starter: envAuth, reads: envAuth},
		{name: "environment: both", env: auth.SignIn{APIKey: envAPI, AuthKey: envAuth},
			owner: envAPI, starter: envAuth, reads: envAPI},
		{name: "an API key in the environment switches a stored auth key off", stored: auth.SignIn{APIKey: storedAPI, AuthKey: storedAuth},
			env: auth.SignIn{APIKey: envAPI}, owner: envAPI, starter: envAPI, reads: envAPI},
		{name: "an auth key in the environment switches a stored API key off", stored: auth.SignIn{APIKey: storedAPI, AuthKey: storedAuth},
			env: auth.SignIn{AuthKey: envAuth}, owner: forbidden, starter: envAuth, reads: envAuth},
		{name: "both in the environment over both stored", stored: auth.SignIn{APIKey: storedAPI, AuthKey: storedAuth},
			env: auth.SignIn{APIKey: envAPI, AuthKey: envAuth}, owner: envAPI, starter: envAuth, reads: envAPI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			h := newHarness(t)
			t.Setenv("ONECLI_API_HOST", h.api.srv.URL)
			if !tc.stored.Empty() {
				storeSignIn(t, h, tc.stored)
			}
			t.Setenv(config.APIKeyVar, tc.env.APIKey)
			t.Setenv(config.AuthKeyVar, tc.env.AuthKey)
			f := realHosts(h)

			// want is the key, or the code of the refusal.
			check := func(what, want, key string, err error) {
				t.Helper()
				got := key
				if ce, ok := errors.AsType[*cliError](err); ok {
					got = ce.code
				}
				if got != want {
					t.Errorf("%s: %q, want %q", what, got, want)
				}
			}
			key, err := f.ownerKey()
			check("managing", tc.owner, key, err)
			key, err = f.starterKey()
			check("starting a session", tc.starter, key, err)

			// The clients carry the same keys: what each sends is seen at
			// the API.
			sent := func(call func() error) string {
				before := len(h.api.allCalls())
				if err := call(); err != nil {
					if ce, ok := errors.AsType[*cliError](err); ok {
						return ce.code
					}
				}
				calls := h.api.allCalls()
				if len(calls) == before {
					return ""
				}
				return strings.TrimPrefix(calls[len(calls)-1].Auth, "Bearer ")
			}
			if got := sent(func() error {
				c, err := f.readerClient()
				if err != nil {
					return err
				}
				_, _ = c.FirstVaults(t.Context(), 1)
				return nil
			}); got != tc.reads {
				t.Errorf("reading: %q, want %q", got, tc.reads)
			}
			for what, want := range map[string]string{"managing": tc.owner, "starting a session": tc.starter} {
				client := f.ownerClient
				if what != "managing" {
					client = f.starterClient
				}
				if got := sent(func() error {
					c, err := client()
					if err != nil {
						return err
					}
					_, _ = c.FirstVaults(t.Context(), 1)
					return nil
				}); got != want {
					t.Errorf("%s, the client: %q, want %q", what, got, want)
				}
			}
		})
	}
}

// With an auth key alone, every command that manages is refused before
// any call: FORBIDDEN, exit 5, and the way to manage.
func TestManagingNeedsAnAPIKey(t *testing.T) {
	for _, args := range [][]string{
		{"vaults", "create", "--name", "X"},
		{"vaults", "rename", "Team", "--name", "X"},
		{"vaults", "delete", "Team", "--yes"},
		{"vaults", "services", "get", "svc_1"},
		{"vaults", "services", "rename", "svc_1", "--name", "X"},
		{"vaults", "services", "delete", "svc_1", "--yes"},
		{"identities", "list", "--vault", "Team"},
		{"identities", "create", "--vault", "Team", "--name", "X"},
		{"identities", "keys", "create", "idn_1", "--name", "X"},
		{"identities", "delete", "idn_1", "--yes"},
		{"requests", "list"},
		{"requests", "deny", "req_1"},
		{"keys", "list"},
		{"keys", "revoke", "key_1", "--yes"},
		{"demo", "status"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey = "", testAuthKey
			e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, args...)
			if !strings.Contains(e.Error, "can only start agent sessions") || !strings.Contains(e.Action, "onecli login") {
				t.Fatalf("error = %+v", e)
			}
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Fatalf("a call was made: %+v", calls)
			}
		})
	}
}

// A key of the wrong kind in a variable is never sent: an auth key where
// an API key goes, a session token where a key goes.
func TestAKeyOfTheWrongKindIsNeverSent(t *testing.T) {
	for name, in := range map[string]auth.SignIn{
		"an auth key as the API key":      {APIKey: testAuthKey},
		"a session token as the API key":  {APIKey: testToken},
		"an API key as the auth key":      {AuthKey: testKey},
		"a session token as the auth key": {AuthKey: testToken},
	} {
		t.Run(name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey = in.APIKey, in.AuthKey
			h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "list")
			h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "create", "--vault", "Team", "--services", "all")
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Fatalf("a call was made: %+v", calls)
			}
			h.mustNotContain(testKey, testAuthKey, testToken)
		})
	}
}

// A key that no longer works has a next step by where it came from:
// signing in replaces a stored one, never one a variable holds.
func TestADeadKeysNextStepIsByWhereItCameFrom(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv(config.AuthKeyVar, testAuthKey)
	if got := keyVarOf(testAuthKey); got != config.AuthKeyVar {
		t.Fatalf("keyVarOf = %q", got)
	}
	if got := keyVarOf(testKey); got != "" {
		t.Fatalf("a stored key is said to come from %q", got)
	}
	for keyVar, want := range map[string]string{
		"":                "onecli login",
		config.AuthKeyVar: "make a new auth key",
		config.APIKeyVar:  "make a new API key",
	} {
		if got := deadKeyAction(keyVar); !strings.Contains(got, want) || (keyVar != "" && !strings.Contains(got, keyVar)) {
			t.Errorf("deadKeyAction(%q) = %q", keyVar, got)
		}
	}
	// A 401 with a key from the environment does not say to sign in.
	h.authKey, h.key = "oc_auth_unknown_KEY000", ""
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "vaults", "list")
	if !strings.Contains(e.Action, "make a new auth key") || strings.Contains(e.Action, "onecli login") {
		t.Fatalf("action = %q", e.Action)
	}
	// The step is for the key that was refused. A stored API key beside
	// the variable's auth key is replaced by signing in, and the variable
	// of the other key is not blamed for it.
	h.authKey, h.key = testAuthKey, "oc_key_unknown_KEY000"
	e = h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "vaults", "list")
	if !strings.Contains(e.Action, "onecli login") || strings.Contains(e.Action, config.AuthKeyVar) {
		t.Fatalf("a refused API key beside %s: action = %q", config.AuthKeyVar, e.Action)
	}
}
