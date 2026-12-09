package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestWhoami(t *testing.T) {
	h := ownerHarness(t)
	h.ok("whoami")
	got := h.object()
	if got["email"] != "ada@example.com" || got["organization"].(map[string]any)["role"] != "owner" || got["api"] != h.api.srv.URL ||
		got["identity"] != nil {
		t.Fatalf("whoami = %v", got)
	}
	h.terminal().ok("whoami")
	if !strings.Contains(h.stdout.String(), "ada@example.com") || !strings.Contains(h.stdout.String(), "Acme") {
		t.Fatalf("detail = %s", h.stdout)
	}
	h.outTTY = false
	h.ok("whoami", "--fields", "email")
	if h.stdout.String() != `{"email":"ada@example.com"}`+"\n" {
		t.Fatalf("fields = %s", h.stdout)
	}
}

// A plain login holds both keys: whoami shows the person and the identity
// this computer starts agent sessions as, each asked with its own key.
func TestWhoamiWithBothKeys(t *testing.T) {
	h := ownerHarness(t)
	h.authKey = testAuthKey
	h.ok("whoami")
	got := h.object()
	identity, _ := got["identity"].(map[string]any)
	if got["id"] != "usr_1" || got["name"] != "Ada" || got["email"] != "ada@example.com" || identity["id"] != "idn_2" || identity["name"] != "ada-mbp" || identity["kind"] != "computer" ||
		identity["owner"] != "ada@example.com" || identity["auth_key_expires_at"] != "2027-02-19T10:00:00Z" || got["vaults"] != nil {
		t.Fatalf("whoami = %v", got)
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 1 || c[0].Auth != "Bearer "+testKey {
		t.Fatalf("the person was asked with %+v", c)
	}
	if c := h.api.callsTo("GET /v2/identity"); len(c) != 1 || c[0].Auth != "Bearer "+testAuthKey {
		t.Fatalf("the identity was asked with %+v", c)
	}
	h.mustNotContain(testKey, testAuthKey)
	h.terminal().ok("whoami")
	if out := h.stdout.String(); !strings.Contains(out, "ada@example.com") || !strings.Contains(out, "ada-mbp") {
		t.Fatalf("detail = %s", out)
	}
}

// With an auth key alone there is no person: the identity, its
// organization, and the vaults it starts agent sessions on.
func TestWhoamiWithAnAuthKeyAlone(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testVaultAuthKey
	h.ok("whoami")
	got := h.object()
	identity, _ := got["identity"].(map[string]any)
	vaults, _ := got["vaults"].([]any)
	for _, field := range []string{"id", "email", "name"} {
		if _, there := got[field]; there {
			t.Fatalf("half a person: %q is in %v", field, got)
		}
	}
	if identity["id"] != "idn_1" || identity["kind"] != "vault" || identity["vault_id"] != "vlt_1" ||
		identity["paused"] != false || got["organization"].(map[string]any)["name"] != "Acme" || len(vaults) == 0 ||
		vaults[0].(map[string]any)["name"] != "Team" {
		t.Fatalf("whoami = %v", got)
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 0 {
		t.Fatalf("a person was asked for: %+v", c)
	}
	h.mustNotContain(testVaultAuthKey)
	h.terminal().ok("whoami")
	out := h.stdout.String()
	for _, want := range []string{"ci-runner", "vault", "Acme", "Auth key ends", "It starts agent sessions on: Team"} {
		if !strings.Contains(out, want) {
			t.Fatalf("detail lacks %q:\n%s", want, out)
		}
	}
}

// What the API says to an identity has a next step an identity can take.
func TestAnIdentitysRefusalsSayWhatToDo(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testAuthKey
	// Paused: nothing to replace, it works again when turned on.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	})
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list")
	if e.Error != "This identity is paused." || !strings.Contains(e.Action, "onecli identities resume <identity>") ||
		strings.Contains(e.Action, "onecli login") {
		t.Fatalf("paused = %+v", e)
	}
	// A call only a person may make, which the server refused: the same
	// next step as when onecli refuses it first.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "An identity cannot do this.", map[string]string{"issue": wireIdentityNotAllowed})
	})
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list"); e.Action != actionManageAsPerson {
		t.Fatalf("not allowed = %+v", e)
	}
	// Any other 403 keeps the server's words and gets no guess.
	h.api.on("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "No.")
	})
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "list"); e.Action != "" {
		t.Fatalf("plain 403 = %+v", e)
	}
}

// No helper of a run is started with a key in its environment: not the
// API key, not the auth key, and not a value that holds either.
func TestHelperEnvHoldsNoKey(t *testing.T) {
	home, lang := "HO"+"ME=/home/ada", "LANG=C"
	got := helperEnv([]string{
		home,
		config.APIKeyVar + "=" + testKey,
		config.AuthKeyVar + "=" + testAuthKey,
		"COPY=" + testAuthKey,
		"HTTPS_PROXY=http://x:" + testToken + "@gw.example.com",
		lang,
	}, []string{testKey, testAuthKey})
	if len(got) != 2 || got[0] != home || got[1] != lang {
		t.Fatalf("helper environment = %q", got)
	}
	for _, name := range config.KeyVars {
		if out := config.WithoutKeys([]string{name + "=x", "A=b"}); len(out) != 1 || out[0] != "A=b" {
			t.Fatalf("%s was kept: %q", name, out)
		}
	}
}

// A paused identity's own key reads nothing (403). With the person's API
// key stored beside it, whoami still answers: the person, and the
// identity read with their key, paused. With the auth key alone there is
// nobody to ask, and the refusal stands.
func TestWhoamiWithAPausedIdentity(t *testing.T) {
	h := ownerHarness(t)
	storeSignIn(t, h, auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"})
	paused := func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This identity is paused.", map[string]string{"issue": wireIdentityPaused})
	}
	h.api.on("GET /v2/identity", paused)
	h.api.on("GET /v2/identities/idn_2", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, api.Identity{ID: "idn_2", Kind: api.IdentityKindComputer, Name: "ada-mbp", Paused: true})
	})
	if code := Run(t.Context(), realHosts(h), []string{"whoami"}); code != exitcode.Success {
		t.Fatalf("whoami: exit %d: %s", code, h.stderr)
	}
	got := h.object()
	identity, _ := got["identity"].(map[string]any)
	if got["email"] != "ada@example.com" || identity["id"] != "idn_2" || identity["paused"] != true {
		t.Fatalf("whoami = %s", h.stdout)
	}
	if c := h.api.callsTo("GET /v2/identities/idn_2"); len(c) != 1 || c[0].Auth != "Bearer "+testKey {
		t.Fatalf("the paused identity was read with %+v", c)
	}
	// A person is told how to turn it on.
	h.terminal()
	if code := Run(t.Context(), realHosts(h), []string{"whoami"}); code != exitcode.Success {
		t.Fatalf("whoami: exit %d: %s", code, h.stderr)
	}
	if out := h.stdout.String(); !strings.Contains(out, "is paused") || !strings.Contains(out, "onecli identities resume idn_2") {
		t.Fatalf("detail = %s", out)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false

	alone := ownerHarness(t)
	alone.key, alone.authKey = "", testAuthKey
	alone.api.on("GET /v2/identity", paused)
	alone.fails(exitcode.CodeForbidden, exitcode.Forbidden, "whoami")
}

// A long wait the server asks for is said, with the seconds, and never
// slept: the command fails at once.
func TestALongRetryAfterFailsAtOnce(t *testing.T) {
	h := ownerHarness(t)
	h.key, h.authKey = "", testAuthKey
	h.api.on("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "300")
		writeV2Error(w, 429, "rate_limited", "Too many requests.")
	})
	e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "whoami")
	if e.Error != "Too many requests." || e.Action != "wait 5 minutes (300 seconds), then try again" {
		t.Fatalf("error = %+v", e)
	}
	if len(h.slept) != 0 || len(h.api.callsTo("GET /v2/identity")) != 1 {
		t.Fatalf("slept %v, calls %d", h.slept, len(h.api.callsTo("GET /v2/identity")))
	}
}
