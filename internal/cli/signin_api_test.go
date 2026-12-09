package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// personAPI is a stand-in API that knows one person's key and records
// every Authorization it is sent.
type personAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

func newPersonAPI(t *testing.T, key string) *personAPI {
	p := &personAPI{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.seen = append(p.seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		p.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+key {
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/me":
			writeJSON(w, 200, map[string]any{"user": map[string]any{"id": "usr_1", "email": "ada@example.com", "name": "Ada"},
				"organization": map[string]any{"id": "org_1", "name": "Acme"}})
		case "GET /v2/vaults":
			writeJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": nil})
		case "DELETE /v2/me/key":
			w.WriteHeader(204)
		default:
			writeV2Error(w, 404, "not_found", "no route")
		}
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *personAPI) sawKey(key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.seen {
		if strings.Contains(s, key) {
			return true
		}
	}
	return false
}

func (p *personAPI) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.seen)
}

// realHosts makes the harness resolve the API and the key as the binary
// does: from the variable, the config file and the stored sign-in.
func realHosts(h *harness) *Factory {
	f := h.factory()
	real := NewFactory("test")
	f.APIHost, f.SignIn, f.SessionAPI = real.APIHost, real.SignIn, real.SessionAPI
	return f
}

// A sign-in is made at one API, and its key is good only there. login
// stores that API beside the key, so a later command with no API named
// goes back to it, never to the hosted default, and a command with
// another API named does not send the key at all.
func TestAStoredKeyGoesOnlyToTheAPIOfItsSignIn(t *testing.T) {
	sessionHome(t)
	const keyA, keyB = "oc_key_of_api_A111", "oc_key_of_api_B222"
	a, b := newPersonAPI(t, keyA), newPersonAPI(t, keyB)
	run := func(stdin string, args ...string) (int, *harness) {
		h := newHarness(t)
		h.in = stdin
		return Run(t.Context(), realHosts(h), args), h
	}

	// Signed in at A, with A named only by the variable.
	t.Setenv("ONECLI_API_HOST", a.srv.URL)
	if code, h := run(keyA+"\n", "login", "--api-key", "-"); code != 0 {
		t.Fatalf("login: %s", h.stderr)
	}
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, got, _ := store.Read(); got != a.srv.URL {
		t.Fatalf("the sign-in recorded the API %q, want %q", got, a.srv.URL)
	}
	dir, _ := config.CredentialsDir()
	if info, err := os.Stat(filepath.Join(dir, "api-host")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("api-host: %v, %v", info, err)
	}

	// The variable is gone: the command goes to A, the sign-in's API.
	t.Setenv("ONECLI_API_HOST", "")
	before := a.calls()
	if code, h := run("", "vaults", "list"); code != 0 {
		t.Fatalf("vaults list with no API named: %s", h.stderr)
	}
	if a.calls() == before {
		t.Fatal("the sign-in's API was not called")
	}

	// Another API is named: the key is not sent there, and the error says
	// both addresses.
	t.Setenv("ONECLI_API_HOST", b.srv.URL)
	code, h := run("", "vaults", "list")
	if code != exitcode.AuthRequired || !strings.Contains(h.stderr.String(), "your sign-in is for "+a.srv.URL) ||
		!strings.Contains(h.stderr.String(), b.srv.URL) {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	if b.calls() != 0 {
		t.Fatalf("the other API was called: %v", b.seen)
	}

	// Signing in at B replaces the key. The old one is revoked at A, its
	// own API, and never shown to B.
	if code, h := run(keyB+"\n", "login", "--api-key", "-"); code != 0 {
		t.Fatalf("login at B: %s", h.stderr)
	}
	if b.sawKey(keyA) {
		t.Fatalf("the old key was sent to the new sign-in's API: %v", b.seen)
	}
	if a.sawKey(keyB) {
		t.Fatalf("the new key was sent to the old sign-in's API: %v", a.seen)
	}
	a.mu.Lock()
	last := a.seen[len(a.seen)-1]
	a.mu.Unlock()
	if last != "DELETE /v2/me/key Bearer "+keyA {
		t.Fatalf("the old key was not revoked at its own API: last call there was %q", last)
	}
	if _, got, _ := store.Read(); got != b.srv.URL {
		t.Fatalf("after the second sign-in the API recorded is %q", got)
	}

	// Signing out removes the key and the API beside it.
	if code, h := run("", "logout"); code != 0 {
		t.Fatalf("logout: %s", h.stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, "api-host")); !os.IsNotExist(err) {
		t.Fatal("api-host is still there after logout")
	}
}

// A stored sign-in that records its API is where calls go when no API
// is named. A key file an older onecli wrote, with no API beside it,
// leaves the hosted default.
func TestASignInThatRecordsItsAPINamesOne(t *testing.T) {
	sessionHome(t)
	// A run reads the stored sign-in once: each step is a run of its own.
	real := NewFactory("test")
	if got := real.APIHost(); got != hostedAPI {
		t.Fatalf("nothing is stored and nothing is named, yet the API is %q", got)
	}
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(auth.SignIn{APIKey: testKey}, "http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	real = NewFactory("test")
	if real.APIHost() != "http://127.0.0.1:1" {
		t.Fatalf("host %q", real.APIHost())
	}
	// As an older onecli left it: the key, and no API.
	dir, _ := config.CredentialsDir()
	if err := os.Remove(filepath.Join(dir, "api-host")); err != nil {
		t.Fatal(err)
	}
	real = NewFactory("test")
	if got := real.APIHost(); got != hostedAPI {
		t.Fatalf("a key with no API recorded names an API: %q", got)
	}
	// And it is not used: nothing says which API it is for, so it is
	// sent nowhere, and the person is told to sign in again.
	if !real.SignIn().Empty() {
		t.Fatal("a key with no API recorded is still used")
	}
	h := newHarness(t)
	f := realHosts(h)
	code := Run(t.Context(), f, []string{"vaults", "list"})
	if code != exitcode.AuthRequired || !strings.Contains(h.stderr.String(), "made by an older onecli and does not say which API it is for") ||
		!strings.Contains(h.stderr.String(), "onecli login") {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	// ONECLI_API_KEY is not a stored sign-in: it is used as it is.
	t.Setenv(config.APIKeyVar, testKey)
	if real.SignIn().APIKey != testKey {
		t.Fatal("a key in the variable is not used")
	}
}
