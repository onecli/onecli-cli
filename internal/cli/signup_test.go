package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

const (
	// signupKeyCanary is the device key the first sign-up of a test is
	// handed, and signupKeyNext the second's: canaries, to assert a key
	// is stored and sent, and shown nowhere.
	signupKeyCanary = "oc_device_signupone_CANARY321"
	signupKeyNext   = "oc_device_signuptwo_CANARY654"
	// signupKeyMachine is the key a sign-up claimed as a machine is
	// handed in place of its device key.
	signupKeyMachine = "oc_auth_signupmch_CANARY987"
	// signupKeyDevice is the key a sign-up claimed as a device is handed
	// in place of its machine's auth key.
	signupKeyDevice = "oc_device_signupdev_CANARY246"
	// testClaimURL is the claim link of every sign-up the fake makes.
	testClaimURL = "https://app.example.com/claim#oc_claim_LINK123"
	testCode     = "KTRM-DQWX"
)

// fakeSignups is the sign-up side of the fake API: the account of the one
// machine under test, the vault its key reaches and the agent sessions it
// starts.
type fakeSignups struct {
	mu sync.Mutex
	// account is the sign-up as the server has it, nil when the server
	// knows nothing of the key: it answers 401.
	account *api.Signup
	// key is the device key the live account was handed.
	key string
	// made counts the sign-ups made, and started the sessions started.
	made, started int
	// vaultServices are the services of the key's vault, sessionServices
	// the ones its session lists, and added the ids a command gave it.
	// sessionCreatedAt is when the session says it started.
	vaultServices    []api.Service
	sessionServices  []api.SessionService
	sessionCreatedAt string
	added            []string
	// rateLimited makes a sign-up answer 429.
	rateLimited bool
	// onSignup, when set, runs while a sign-up is being made.
	onSignup func()
	// onRead, when set, runs before each read of the sign-up, with the
	// number of the read (from 1).
	onRead func(n int)
	reads  int
}

// change changes the account under the lock.
func (s *fakeSignups) change(fn func(a *api.Signup)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.account)
}

// claim makes the account a person's: another organization, another
// vault, another device, the same key.
func (s *fakeSignups) claim() {
	s.change(claimed)
}

func claimed(a *api.Signup) {
	a.Status, a.ExpiresAt, a.Email = api.SignupClaimed, nil, nil
	a.ClaimedAt, a.ClaimedBy, a.Manages = new("2026-12-16T09:00:00Z"), new("a***@example.com"), true
	a.OrganizationID, a.VaultID, a.Identity = "org_p", "vlt_p", api.SignupIdentity{ID: "dev_p", Kind: api.IdentityDevice, Name: "agent-box"}
	a.ClaimedAs = new(api.IdentityDevice)
}

// claimAsMachine claims the account as the other kind than the agent
// said: a machine on the person's vault. The key held is to be replaced.
func (s *fakeSignups) claimAsMachine() {
	s.change(func(a *api.Signup) {
		claimed(a)
		a.Manages, a.ClaimedAs, a.ReplaceKey = false, new(api.IdentityMachine), true
		a.Identity = api.SignupIdentity{ID: "mch_p", Kind: api.IdentityMachine, Name: "agent-box"}
	})
}

// claimAsDevice claims a machine's account as one of the person's
// devices: the auth key held is to be replaced by a device key.
func (s *fakeSignups) claimAsDevice() {
	s.change(func(a *api.Signup) {
		claimed(a)
		a.ReplaceKey = true
	})
}

// end deletes the account as the server does at its end.
func (s *fakeSignups) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.account = nil
}

// signupHarness is a machine with no sign-in, against an API that takes
// agent sign-ups, a gateway that adds the Test key (it answers 200 to a
// call that carries a session's token) and a Test key host that answers
// 401 to a call made directly.
func signupHarness(t *testing.T) (*harness, *fakeSignups) {
	t.Helper()
	sessionHome(t)
	t.Chdir(t.TempDir())
	h := newHarness(t)
	s := &fakeSignups{}

	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != localproxy.BasicAuth(gatewayUser, testRunToken) {
			w.WriteHeader(407)
		}
	}))
	t.Cleanup(direct.Close)
	t.Cleanup(gateway.Close)
	real := proofURL
	proofURL = direct.URL + "/bearer"
	t.Cleanup(func() { proofURL = real })

	h.api.on("POST /v2/signups", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Computer string   `json:"computer"`
			Services []string `json:"services"`
			Email    string   `json:"email"`
			Name     string   `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.rateLimited {
			w.Header().Set("Retry-After", "300")
			writeV2Error(w, 429, "rate_limited", "Too many sign-ups came from this address.")
			return
		}
		if s.onSignup != nil {
			s.onSignup()
		}
		s.made++
		s.key = signupKeyCanary
		if s.made > 1 {
			s.key = signupKeyNext
		}
		s.account = &api.Signup{ID: fmt.Sprintf("sgn_%d", s.made), Status: api.SignupUnclaimed,
			ExpiresAt: new(time.Now().Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339)),
			Computer:  b.Computer, OrganizationID: "org_u", VaultID: "vlt_u", Identity: api.SignupIdentity{ID: "dev_u", Kind: api.IdentityDevice, Name: b.Name}}
		if b.Computer == api.ComputerAgent {
			s.key = strings.Replace(s.key, "oc_device_", "oc_auth_", 1)
			s.account.Identity = api.SignupIdentity{ID: "mch_u", Kind: api.IdentityMachine, Name: b.Name}
		}
		got := api.CreatedSignup{Key: s.key, ClaimURL: testClaimURL, Code: testCode}
		got.UnknownServices, got.Mail = s.ask(b.Services, b.Email)
		got.Signup = *s.account
		// A field this CLI does not know is ignored.
		data, _ := json.Marshal(got)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"claimToken":"oc_claim_NEWER",` + string(data[1:])))
	})

	mux := http.NewServeMux()
	// handle serves a route to the key of the live account only.
	handle := func(pattern string, fn http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			known := s.account != nil && r.Header.Get("Authorization") == "Bearer "+s.key
			s.mu.Unlock()
			if !known {
				writeV2Error(w, 401, "unauthenticated", "Invalid API key or token.")
				return
			}
			fn(w, r)
		})
	}
	handle("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.reads++
		n, onRead := s.reads, s.onRead
		s.mu.Unlock()
		if onRead != nil {
			onRead(n)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, 200, s.account)
	})
	handle("PATCH /v2/signups/me", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Services []string `json:"services"`
			Email    string   `json:"email"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.account.Status == api.SignupClaimed {
			writeV2Error(w, 409, "conflict", "This sign-up was claimed.")
			return
		}
		got := api.ChangedSignup{}
		got.UnknownServices, got.Mail = s.ask(b.Services, b.Email)
		got.Signup = *s.account
		writeJSON(w, 200, got)
	})
	handle("POST /v2/signups/me/key", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.account.ReplaceKey {
			writeV2Error(w, 409, "conflict", "There is no key to replace.")
			return
		}
		s.account.ReplaceKey = false
		s.key = signupKeyMachine
		if *s.account.ClaimedAs == api.IdentityDevice {
			s.key = signupKeyDevice
		}
		writeJSON(w, 201, api.ReplacedSignupKey{Key: s.key})
	})
	handle("DELETE /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) {
		s.end()
		w.WriteHeader(204)
	})
	vault := func() api.Vault {
		s.mu.Lock()
		defer s.mu.Unlock()
		return api.Vault{ID: s.account.VaultID, Name: "Vault " + s.account.VaultID}
	}
	handle("GET /v2/vaults", func(w http.ResponseWriter, _ *http.Request) { page(w, []api.Vault{vault()}) })
	handle("GET /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
		if v := vault(); v.ID == r.PathValue("id") {
			writeJSON(w, 200, v)
			return
		}
		notFound(w)
	})
	handle("GET /v2/vaults/{id}/services", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		page(w, s.vaultServices)
	})
	handle("POST /v2/agent-sessions", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.started++
		n, services := s.started, s.sessionServices
		s.mu.Unlock()
		writeJSON(w, 201, map[string]any{
			"id": fmt.Sprintf("ses_u%d", n), "name": b["name"], "vaultId": b["vaultId"], "status": "live", "token": testRunToken,
			"services":  services,
			"expiresAt": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			"gateway":   map[string]any{"address": gateway.Listener.Addr().String(), "scheme": "http"},
		})
	})
	handle("GET /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, 200, api.AgentSession{ID: r.PathValue("id"), Status: "live", Services: s.sessionServices, CreatedAt: s.sessionCreatedAt})
	})
	handle("PUT /v2/agent-sessions/{id}/services/{sid}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.added = append(s.added, r.PathValue("sid"))
		w.WriteHeader(204)
	})
	handle("GET /v2/identity", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, 200, api.Self{Identity: api.SelfIdentity{ID: s.account.Identity.ID, Kind: api.SelfKindDevice, Name: s.account.Identity.Name},
			Organization: fixOrganization, Key: api.SelfKey{ID: "k_1", Name: "onecli signup", ExpiresAt: new("2027-03-01T08:00:00Z")}})
	})
	// The key only uses: it may not read a person.
	handle("GET /v2/me", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, wireKeyPermission, "This key cannot do this.")
	})
	h.api.setOwner(mux)
	return h, s
}

// appLabels are the catalogue's names of the apps the tests ask for. An
// app missing here gets no label, as from a server older than labels.
var appLabels = map[string]string{"github": "GitHub", "gmail": "Gmail", "linear": "Linear"}

// ask records what a sign-up asks for, as the server does: a name with a
// dot is a host (its own label), "githb" is not in the catalogue, an app's
// label is its name in appLabels, and an address gets a mail. Called with
// s.mu held.
func (s *fakeSignups) ask(services []string, email string) (unknown []api.UnknownService, mail string) {
	unknown = []api.UnknownService{}
	if services != nil {
		s.account.Services = nil
	}
	for _, name := range services {
		if name == "githb" {
			unknown = append(unknown, api.UnknownService{Name: name, Closest: []string{"github"}})
			continue
		}
		kind, label := "app", appLabels[name]
		if strings.Contains(name, ".") {
			kind, label = "host", name
		}
		s.account.Services = append(s.account.Services, api.SignupService{Name: name, Kind: kind, Label: label, State: "asked"})
	}
	if email == "" {
		return unknown, "none"
	}
	s.account.Email = new("a***@example.com")
	return unknown, "sent"
}

// signUp runs `onecli signup` with args on a machine with no sign-in (as
// a person's computer unless args say --computer), and makes the next runs
// hold the key it stored, as a real run reads it.
func signUp(t *testing.T, h *harness, s *fakeSignups, args ...string) {
	t.Helper()
	if !slices.Contains(args, "--computer") {
		args = append([]string{"--computer", api.ComputerPerson}, args...)
	}
	h.ok(append([]string{"signup"}, args...)...)
	h.mustNotContain(signupKeyCanary, signupKeyNext)
	s.mu.Lock()
	h.holdKey(s.key)
	s.mu.Unlock()
}

// holdKey makes the next runs hold key as the stored sign-in does: in the
// device key's place or the auth key's, by its kind.
func (h *harness) holdKey(key string) {
	in := auth.SignInOf(key)
	h.deviceKey, h.authKey = in.DeviceKey, in.AuthKey
}

// signupStore is the credentials folder of the test's home.
func signupStore(t *testing.T) *auth.Store {
	t.Helper()
	store, err := auth.Default()
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// record is the stored record of the test's sign-up.
func record(t *testing.T) auth.Signup {
	t.Helper()
	rec, ok := signupStore(t).ReadSignup()
	if !ok {
		t.Fatal("no sign-up record is stored")
	}
	return rec
}

// changeRecord changes the stored record, as time passing would.
func changeRecord(t *testing.T, fn func(*auth.Signup)) {
	t.Helper()
	if err := signupStore(t).UpdateSignup(record(t).TokenID, fn); err != nil {
		t.Fatal(err)
	}
}

// signupOf is the "signup" object of a status or whoami answer.
func signupOf(t *testing.T, h *harness) map[string]any {
	t.Helper()
	got, ok := h.object()["signup"].(map[string]any)
	if !ok {
		t.Fatalf("the answer has no signup: %s", h.stdout)
	}
	return got
}

// A fresh sign-up: one call with no key, the key stored as a sign-in
// stores it, the record beside it, the proof run with real calls, and
// every field of the answer. The key is in none of it.
func TestSignupMakesAnUnclaimedAccountAndProvesIt(t *testing.T) {
	h, s := signupHarness(t)
	t.Setenv("CLAUDECODE", "1")
	signUp(t, h, s, "--services", "github,api.stripe.com,githb", "--email", "ada@example.com", "--name", "agent-box")
	t.Logf("signup prints: %s", h.stdout)

	posts := h.api.callsTo("POST /v2/signups")
	if len(posts) != 1 || posts[0].Auth != "" || posts[0].Idempotency != "" {
		t.Fatalf("sign-up calls: %+v", posts)
	}
	want := map[string]any{"computer": "person", "name": "agent-box", "kind": "claude", "email": "ada@example.com",
		"services": []any{"github", "api.stripe.com", "githb"}}
	if got, _ := json.Marshal(posts[0].Body); string(got) != string(mustJSON(t, want)) {
		t.Fatalf("sign-up body %s", got)
	}

	got := h.object()
	ends := *s.account.ExpiresAt
	day, _ := time.Parse(time.RFC3339, ends)
	message := "I set up OneCLI so I can use GitHub and api.stripe.com for you without holding your keys. " +
		"Open this link to approve me and connect them. It takes about a minute and works until " + day.Local().Format("2 Jan") + ":\n" +
		testClaimURL + "\nThe page should show the code " + testCode + "."
	for key, want := range map[string]any{
		"status": "unclaimed", "claim_url": testClaimURL, "code": testCode, "expires_at": ends, "mail": "sent",
		"message_for_person": message,
	} {
		if got[key] != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	for key, want := range map[string]string{
		"proof":    `{"direct":401,"through_onecli":200}`,
		"services": `{"asked":["github","api.stripe.com"],"unknown":[{"closest":["github"],"name":"githb"}]}`,
		"next":     `["onecli wait","onecli status"]`,
	} {
		if data, _ := json.Marshal(got[key]); string(data) != want {
			t.Errorf("%s = %s, want %s", key, data, want)
		}
	}
	limits, _ := got["limits"].(map[string]any)
	if hosts, _ := json.Marshal(limits["hosts"]); string(hosts) != `["httpbin.org"]` || !strings.Contains(fmt.Sprint(limits["note"]), "claim_required") {
		t.Errorf("limits = %v", limits)
	}

	// Stored as a sign-in stores them, with the record, for its owner alone.
	in, host, err := signupStore(t).Read()
	if err != nil || in != (auth.SignIn{DeviceKey: signupKeyCanary, DeviceID: "dev_u"}) || host != h.api.srv.URL {
		t.Fatalf("stored sign-in %v at %q, %v", in, host, err)
	}
	rec := record(t)
	if rec.ClaimURL != testClaimURL || rec.Code != testCode || rec.TokenID != "signupone" || rec.VaultID != "vlt_u" || rec.Said != "unclaimed" {
		t.Fatalf("record %#v with link %q", rec, rec.ClaimURL)
	}
	dir, _ := config.CredentialsDir()
	for _, name := range []string{"device-key", "signup.json"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Fatalf("%s: %v, %v", name, info, err)
		}
		if data, _ := os.ReadFile(filepath.Join(dir, name)); name == "signup.json" && strings.Contains(string(data), signupKeyCanary) {
			t.Fatal("the record holds the key")
		}
	}
	// The reminder is on stderr, in full, and names no link.
	if !strings.Contains(h.stderr.String(), "waits for your person to claim it") || strings.Contains(h.stderr.String(), "oc_claim_") {
		t.Fatalf("stderr: %s", h.stderr)
	}
	// The proof's session is the one the next command uses.
	before := s.started
	h.ok("exec", "--", "true")
	if s.started != before || before != 1 {
		t.Fatalf("sessions started: %d, then %d", before, s.started)
	}
}

// At a terminal the same answer reads as text, with the message ready to
// send, and still no key.
func TestSignupAtATerminal(t *testing.T) {
	h, s := signupHarness(t)
	h.terminal()
	signUp(t, h, s, "--services", "github")
	for _, want := range []string{"waits for your person to claim it", testClaimURL, testCode,
		"answered 401 directly and 200 through OneCLI", "Send your person this:", "Next: onecli wait, onecli status"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("the text lacks %q:\n%s", want, h.stdout)
		}
	}
}

// --no-proof makes no call but the sign-up's own, and starts no session.
func TestSignupNoProof(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	if got := h.object(); got["proof"] != nil || got["status"] != "unclaimed" {
		t.Fatalf("answer %s", h.stdout)
	}
	if s.started != 0 || len(h.api.allCalls()) != 1 {
		t.Fatalf("calls: %+v", h.api.allCalls())
	}
	if msg, _ := h.object()["message_for_person"].(string); !strings.HasPrefix(msg, "I set up OneCLI so I can use your apps and keys for you without holding them. Open this link to approve me. ") {
		t.Fatalf("message %q", msg)
	}
}

// A proof that cannot run is a warning: the account is made and shown.
func TestSignupWhoseProofFailsStillAnswers(t *testing.T) {
	h, s := signupHarness(t)
	h.api.on("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	signUp(t, h, s)
	if got := h.object(); got["proof"] != nil || got["claim_url"] != testClaimURL {
		t.Fatalf("answer %s", h.stdout)
	}
	if !strings.Contains(h.stderr.String(), "the proof did not run") {
		t.Fatalf("stderr: %s", h.stderr)
	}
}

// Run again, it shows the account and changes nothing.
func TestSignupAgainShowsTheAccount(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--services", "github")
	writes := len(h.api.writes())
	signUp(t, h, s)
	if s.made != 1 || len(h.api.writes()) != writes {
		t.Fatalf("a second run changed something: %+v", h.api.writes()[writes:])
	}
	got := h.object()
	if got["claim_url"] != testClaimURL || got["status"] != "unclaimed" || got["proof"] != nil {
		t.Fatalf("answer %s", h.stdout)
	}
	if asked, _ := json.Marshal(got["services"]); string(asked) != `{"asked":["github"],"unknown":[]}` {
		t.Fatalf("services %s", asked)
	}
	// What is set when the account is made cannot change later.
	h.fails(exitcode.CodeValidation, exitcode.Error, "signup", "--computer", "person", "--use-only")
	h.ok("signup", "--computer", "person", "--dry-run")
	if len(h.api.writes()) != writes {
		t.Fatal("a refused run or a dry run changed something")
	}
}

// --services and --email change what the unclaimed account asks for.
func TestSignupChangesWhatItAsksFor(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--services", "github")
	h.ok("signup", "--computer", "person", "--services", "linear,githb", "--dry-run")
	if len(h.api.callsTo("PATCH /v2/signups/me")) != 0 {
		t.Fatal("a dry run changed the account")
	}
	signUp(t, h, s, "--services", "linear,githb", "--email", "ada@example.com")
	patches := h.api.callsTo("PATCH /v2/signups/me")
	if len(patches) != 1 || patches[0].Auth != "Bearer "+signupKeyCanary ||
		patches[0].Raw != `{"services":["linear","githb"],"email":"ada@example.com"}` {
		t.Fatalf("changes: %+v", patches)
	}
	got := h.object()
	if asked, _ := json.Marshal(got["services"]); string(asked) != `{"asked":["linear"],"unknown":[{"closest":["github"],"name":"githb"}]}` || got["mail"] != "sent" {
		t.Fatalf("answer %s", h.stdout)
	}
	if s.made != 1 {
		t.Fatal("a change made another account")
	}
}

// --new deletes the unclaimed account with its key, signs up again and
// stores the new key. The sessions of the old one are forgotten.
func TestSignupNewStartsOver(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	h.ok("signup", "--computer", "person", "--new", "--dry-run")
	if s.made != 1 || len(h.api.callsTo("DELETE /v2/signups/me")) != 0 {
		t.Fatal("a dry run deleted the account")
	}
	signUp(t, h, s, "--new", "--services", "github")
	deletes := h.api.callsTo("DELETE /v2/signups/me")
	if s.made != 2 || len(deletes) != 1 || deletes[0].Auth != "Bearer "+signupKeyCanary {
		t.Fatalf("made %d, deletes %+v", s.made, deletes)
	}
	in, _, err := signupStore(t).Read()
	if err != nil || in.DeviceKey != signupKeyNext || record(t).TokenID != "signuptwo" {
		t.Fatalf("stored %v, %v", in, err)
	}
	dir, _ := config.CredentialsDir()
	for _, sess := range sessionstore.NewStore(dir).All() {
		if sess.TokenID == "signupone" {
			t.Fatalf("a session of the deleted account is kept: %v", sess)
		}
	}
}

// On a machine that is signed in another way it says so and makes
// nothing: with a key of the run, and with a stored sign-in for any API.
func TestSignupOnASignedInMachineMakesNothing(t *testing.T) {
	for name, signIn := range map[string]func(t *testing.T, h *harness){
		"an API key":   func(_ *testing.T, h *harness) { h.key = testKey },
		"a device key": func(_ *testing.T, h *harness) { h.deviceKey = testDeviceKey },
		"an auth key":  func(_ *testing.T, h *harness) { h.authKey = testAuthKey },
		"a stored key for another API": func(t *testing.T, _ *harness) {
			if _, _, err := signupStore(t).Replace(auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, "https://onecli.example.com"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, s := signupHarness(t)
			signIn(t, h)
			h.ok("signup", "--computer", "person", "--services", "github")
			if got := h.object(); got["status"] != "signed_in" || !strings.Contains(fmt.Sprint(got["message"]), "Nothing was made") {
				t.Fatalf("answer %s", h.stdout)
			}
			if s.made != 0 || len(h.api.allCalls()) != 0 {
				t.Fatalf("calls: %+v", h.api.allCalls())
			}
			h.mustNotContain(testKey, testDeviceKey, testAuthKey)
		})
	}
}

// A OneCLI older than agent sign-ups answers their route with 404: that
// is said in plain words, with the other way in. Nothing is stored.
func TestSignupWhereNoneAreTaken(t *testing.T) {
	h, s := signupHarness(t)
	h.api.on("POST /v2/signups", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "signup", "--computer", "agent")
	if !strings.Contains(e.Error, "is older than agent sign-ups") || !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("error %+v", e)
	}
	if _, _, err := signupStore(t).Read(); s.made != 0 || err == nil {
		t.Fatalf("made %d, stored: %v", s.made, err)
	}
}

// --computer is required to make an account, one of two, and the refusal
// says what each means. --use-only goes with a person's computer only.
func TestSignupNeedsTheComputer(t *testing.T) {
	for _, args := range [][]string{{}, {"--computer", "mine"}, {"--computer", "agent", "--use-only"}} {
		h, _ := signupHarness(t)
		e := h.fails(exitcode.CodeValidation, exitcode.Error, append([]string{"signup"}, args...)...)
		if len(args) < 3 && (!strings.Contains(e.Error, "--computer agent (this computer is yours, it becomes a machine on one vault)") ||
			!strings.Contains(e.Error, "--computer person (this computer is your person's, it becomes their device)")) {
			t.Fatalf("%v: error %q", args, e.Error)
		}
		if len(h.api.allCalls()) != 0 {
			t.Fatalf("%v made a call", args)
		}
	}
}

// An agent's own computer is handed an auth key: it is stored in the
// auth-key file, never in device-key, and the sign-up's commands use it.
func TestSignupForTheAgentsComputerStoresAnAuthKey(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	if body := h.api.callsTo("POST /v2/signups")[0].Body; body["computer"] != "agent" {
		t.Fatalf("body %v", body)
	}
	in, _, err := signupStore(t).Read()
	if err != nil || in.AuthKey != s.key || in.DeviceKey != "" || in.DeviceID != "" || !strings.HasPrefix(s.key, "oc_auth_") {
		t.Fatalf("stored %v, %v", in, err)
	}
	if rec := record(t); rec.Computer != api.ComputerAgent {
		t.Fatalf("record %+v", rec)
	}
	h.ok("status")
	if got := signupOf(t, h); got["status"] != "unclaimed" {
		t.Fatalf("status %v", got)
	}
}

// Too many sign-ups from one address: the wait the server named, the
// other way in, and no second try.
func TestSignupRateLimited(t *testing.T) {
	h, s := signupHarness(t)
	s.rateLimited = true
	e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "signup", "--computer", "person")
	if e.Error != "Too many sign-ups came from this address." ||
		!strings.HasPrefix(e.Action, "wait 5 minutes (300 seconds), then run 'onecli signup' again") || !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("error %+v", e)
	}
	if n := len(h.api.callsTo("POST /v2/signups")); n != 1 {
		t.Fatalf("%d sign-up calls", n)
	}
}

// Input the server would refuse is never sent.
func TestSignupChecksItsInput(t *testing.T) {
	for _, args := range [][]string{
		{"--email", "ada"},
		{"--services", strings.Repeat("a,", 21)},
		{"--services", strings.Repeat("a", 254)},
		{"--name", strings.Repeat("n", 65)},
		{"--services", ""},
	} {
		h, _ := signupHarness(t)
		h.fails(exitcode.CodeValidation, exitcode.Error, append([]string{"signup", "--computer", "person"}, args...)...)
		if len(h.api.allCalls()) != 0 {
			t.Fatalf("%v made a call", args[0])
		}
	}
	h, s := signupHarness(t)
	h.ok("signup", "--computer", "person", "--dry-run", "--services", "github")
	if s.made != 0 {
		t.Fatal("a dry run signed up")
	}
	payload, _ := json.Marshal(h.object()["payload"].(map[string]any)["request"])
	host, _ := os.Hostname()
	if want := string(mustJSON(t, map[string]any{"method": "POST", "path": "/v2/signups", "body": map[string]any{"computer": "person", "name": host, "services": []string{"github"}}})); string(payload) != want {
		t.Fatalf("dry run %s, want %s", payload, want)
	}
}

// An answer that is not a sign-up safe to store is refused, nothing is
// stored, and the account it made is deleted with the key it gave.
func TestSignupRefusesAnAnswerItCannotStore(t *testing.T) {
	h, s := signupHarness(t)
	h.api.on("POST /v2/signups", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.account, s.key = &api.Signup{ID: "sgn_1", Status: api.SignupUnclaimed}, signupKeyCanary
		s.mu.Unlock()
		writeJSON(w, 201, api.CreatedSignup{Key: signupKeyCanary, ClaimURL: "javascript:alert(1)", Code: testCode})
	})
	if code := h.run("signup", "--computer", "person"); code != exitcode.Error {
		t.Fatalf("exit %d: %s", code, h.stderr)
	}
	h.mustNotContain(signupKeyCanary)
	if _, _, err := signupStore(t).Read(); err == nil || len(h.api.callsTo("DELETE /v2/signups/me")) != 1 {
		t.Fatalf("stored: %v, deletes: %d", err, len(h.api.callsTo("DELETE /v2/signups/me")))
	}
}

// A sign-in another terminal stored while the sign-up was being made is
// left as it is: the account just made is deleted, and nothing of it is
// stored.
func TestSignupKeepsASignInStoredWhileItRan(t *testing.T) {
	h, s := signupHarness(t)
	other := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	s.onSignup = func() {
		if _, _, err := signupStore(t).Replace(other, "https://onecli.example.com"); err != nil {
			t.Error(err)
		}
	}
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "signup", "--computer", "person", "--no-proof")
	if !strings.Contains(e.Error, "another sign-in was stored") || !strings.Contains(e.Action, "onecli whoami") {
		t.Fatalf("error %+v", e)
	}
	h.mustNotContain(signupKeyCanary, testClaimURL)
	in, host, err := signupStore(t).Read()
	if err != nil || in != other || host != "https://onecli.example.com" {
		t.Fatalf("stored %v at %q, %v", in, host, err)
	}
	if _, ok := signupStore(t).ReadSignup(); ok {
		t.Fatal("the record of the deleted account was stored")
	}
	if deletes := h.api.callsTo("DELETE /v2/signups/me"); len(deletes) != 1 || deletes[0].Auth != "Bearer "+signupKeyCanary {
		t.Fatalf("the account nobody holds was not deleted: %+v", deletes)
	}
}

// A run whose environment keys could not be read back is not a machine
// with no sign-in: signup makes nothing, asks the server nothing and
// leaves what is stored, as every other command does.
func TestSignupMakesNothingWhenTheRunLostItsKeys(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	stored, host, _ := signupStore(t).Read()
	rec := record(t)
	// Such a run holds no key, and never reads the stored one.
	h.deviceKey = ""
	t.Cleanup(func() { config.TakeKeysFromEnv(nil, nil) })
	config.TakeKeysFromEnv(nil, errors.New("nothing was handed over"))
	calls := len(h.api.allCalls())
	for _, args := range [][]string{{"signup", "--computer", "person"}, {"signup", "--computer", "person", "--dry-run"}, {"signup", "--computer", "person", "--new", "--services", "github"}} {
		e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, args...)
		if !strings.Contains(e.Error, "could not be read back") || e.Action != "run the command again" {
			t.Fatalf("%v: %+v", args, e)
		}
	}
	if got := len(h.api.allCalls()); got != calls {
		t.Fatalf("the server was asked %d times", got-calls)
	}
	now, nowHost, err := signupStore(t).Read()
	if err != nil || now != stored || nowHost != host || fmt.Sprintf("%#v", record(t)) != fmt.Sprintf("%#v", rec) || record(t).ClaimURL != rec.ClaimURL {
		t.Fatalf("stored %v at %q, %v, record %#v", now, nowHost, err, record(t))
	}
}

// A vault an earlier sign-in saved as the default is not a vault of the new
// account: the sign-up removes it, so the next command finds the
// account's own vault.
func TestSignupRemovesTheVaultAnEarlierSignInSaved(t *testing.T) {
	h, s := signupHarness(t)
	if err := config.SetConfigValue("vault", "Production"); err != nil {
		t.Fatal(err)
	}
	signUp(t, h, s)
	h.ok("exec", "--", "true")
	h.ok("status")
	if got := config.DefaultVault(); got != "" {
		t.Fatalf("the saved vault is still %q", got)
	}
	if starts := h.api.callsTo("POST /v2/agent-sessions"); len(starts) != 1 || starts[0].Body["vaultId"] != "vlt_u" {
		t.Fatalf("sessions started: %+v", starts)
	}
}

// A sign-up kept in a folder of its own is another sign-in than the
// person's. Their default vault stays through the sign-up and through its
// claim, and is not the vault its commands use. The claim says which vault
// to name instead.
func TestSignupInANamedFolderLeavesThePersonsVault(t *testing.T) {
	h, s := signupHarness(t)
	if err := config.SetConfigValue("vault", "Production"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.CredentialsDirVar, filepath.Join(t.TempDir(), "my-app", "onecli"))
	signUp(t, h, s)
	h.ok("exec", "--", "true")
	if starts := h.api.callsTo("POST /v2/agent-sessions"); len(starts) != 1 || starts[0].Body["vaultId"] != "vlt_u" {
		t.Fatalf("sessions started: %+v", starts)
	}
	s.claim()
	h.ok("whoami")
	if !strings.Contains(h.stderr.String(), "set ONECLI_VAULT=vlt_p") {
		t.Errorf("the claim does not say which vault to name: %s", h.stderr)
	}
	if rec := record(t); !rec.Claimed || rec.VaultID != "vlt_p" {
		t.Errorf("record %#v", rec)
	}
	h.ok("whoami")
	if strings.Contains(h.stderr.String(), "set ONECLI_VAULT") {
		t.Errorf("the vault to name is said again: %s", h.stderr)
	}
	t.Setenv(config.CredentialsDirVar, "")
	if got := config.DefaultVault(); got != "Production" {
		t.Fatalf("the person's default vault is now %q", got)
	}
}

// The saved vault goes in the step that stores the sign-up, before the
// sessions of the account before are ended. One a command saves while
// those are ended is not this sign-up's to remove.
func TestSignupKeepsAVaultSavedAfterItWasStored(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	const end = "DELETE /v2/agent-sessions/ses_u1"
	h.api.on(end, func(w http.ResponseWriter, _ *http.Request) {
		if err := config.SetConfigValue("vault", "Staging"); err != nil {
			t.Error(err)
		}
		w.WriteHeader(204)
	})
	signUp(t, h, s, "--new")
	if got := config.DefaultVault(); len(h.api.callsTo(end)) != 1 || got != "Staging" {
		t.Fatalf("the old account's session was ended %d times, and the vault saved meanwhile is %q", len(h.api.callsTo(end)), got)
	}
}

// wait returns on each change since the agent was last told: the link
// opened, the claim, a service connected. With none in time it prints
// the same state and still succeeds.
func TestWaitReturnsOnEachChange(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--services", "github,linear", "--no-proof")
	changes := func() string {
		data, _ := json.Marshal(h.object()["changes"])
		return string(data)
	}

	// Opened before wait started: news at once.
	s.change(func(a *api.Signup) { a.OpenedAt = new("2026-12-16T08:00:00Z") })
	h.ok("wait")
	if changes() != `["opened"]` || h.object()["status"] != "opened" || len(h.slept) != 0 {
		t.Fatalf("answer %s after %v", h.stdout, h.slept)
	}
	if !strings.Contains(h.stderr.String(), "opened the claim link") {
		t.Fatalf("stderr: %s", h.stderr)
	}
	// The claim link is for status and signup only.
	h.mustNotContain(testClaimURL, "oc_claim_", testCode, signupKeyCanary)

	// Claimed while it waits: asked every five seconds, then told.
	s.reads, s.onRead = 0, func(n int) {
		if n == 3 {
			s.claim()
		}
	}
	h.ok("wait")
	t.Logf("wait prints: %s", h.stdout)
	if changes() != `["claimed"]` || !slices.Equal(h.slept, []time.Duration{waitEvery, waitEvery}) {
		t.Fatalf("answer %s after %v", h.stdout, h.slept)
	}
	if got := h.object(); got["claimed_by"] != "a***@example.com" || got["manages"] != true || got["vault_id"] != "vlt_p" {
		t.Fatalf("answer %s", h.stdout)
	}

	// A service connected.
	s.onRead, h.slept = nil, nil
	s.change(func(a *api.Signup) { a.Services[0].State = api.SignupServiceConnected })
	h.ok("wait")
	if changes() != `["connected:github"]` || len(h.slept) != 0 {
		t.Fatalf("answer %s after %v", h.stdout, h.slept)
	}

	// Nothing new in time: the state, no change, exit 0. A third pause
	// would end past the 12 seconds, so it is not started.
	h.ok("wait", "--timeout", "12s")
	if changes() != `[]` || !slices.Equal(h.slept, []time.Duration{waitEvery, waitEvery}) || h.object()["status"] != "claimed" {
		t.Fatalf("answer %s after %v", h.stdout, h.slept)
	}

	// Everything asked for is connected: nothing is left to wait for.
	h.slept = nil
	s.change(func(a *api.Signup) { a.Services[1].State = api.SignupServiceConnected })
	h.ok("wait")
	h.ok("wait")
	if changes() != `[]` || len(h.slept) != 0 {
		t.Fatalf("answer %s after %v", h.stdout, h.slept)
	}
}

// The state and the warning that the end is near are two pieces of news:
// a link opened in the last day is told as opened, and the warning is
// told once.
func TestWaitTellsOpenedInTheLastDay(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	changes := func() string {
		h.ok("wait")
		data, _ := json.Marshal(h.object()["changes"])
		return string(data)
	}
	opened := func(a *api.Signup) { a.OpenedAt = new("2026-12-16T08:00:00Z") }

	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(12 * time.Hour) })
	if got := changes(); got != `["ends_soon"]` {
		t.Fatalf("the last day began: %s", got)
	}
	s.change(opened)
	if got := changes(); got != `["opened"]` || h.object()["status"] != "opened" || h.object()["ends_soon"] != true {
		t.Fatalf("the link was opened in the last day: %s", h.stdout)
	}

	// Both between two looks: both are told, the state first.
	signUp(t, h, s, "--new", "--no-proof")
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(12 * time.Hour) })
	s.change(opened)
	if got := changes(); got != `["opened","ends_soon"]` {
		t.Fatalf("opened as the last day began: %s", got)
	}
}

// --timeout is the longest wait takes: an answer is waited for only as
// long as time is left, a pause that would use up what is left is not
// started, and the wait ends when the run is interrupted.
func TestWaitEndsAtItsTimeout(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	// The server answers the first asks of a wait, then as then says.
	const hang = 5 * time.Second
	var asked atomic.Int32
	serve := func(answers int32, then func(w http.ResponseWriter, r *http.Request)) {
		asked.Store(0)
		h.slept = nil
		h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, r *http.Request) {
			if asked.Add(1) > answers {
				then(w, r)
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			writeJSON(w, 200, s.account)
		})
	}
	silent := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(hang):
		}
	}
	fiveMinutes := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "300")
		writeV2Error(w, 429, "rate_limited", "Too many requests.")
	}

	// A server that never answers: the wait fails at its timeout, long
	// before the client's own.
	serve(0, silent)
	start := time.Now()
	if code := h.run("wait", "--timeout", "300ms"); code != exitcode.Error || !strings.Contains(h.stderr.String(), "did not answer in time") {
		t.Fatalf("exit %d, stderr: %s", code, h.stderr)
	}
	if took := time.Since(start); took >= hang/2 {
		t.Fatalf("wait --timeout 300ms took %s", took)
	}

	// It answered once, then went silent: the second ask has the second
	// that is left after the pause, and the first answer is the wait's.
	serve(1, silent)
	start = time.Now()
	h.ok("wait", "--timeout", "6s")
	if took := time.Since(start); took >= hang/2 || !slices.Equal(h.slept, []time.Duration{waitEvery}) ||
		h.object()["status"] != "unclaimed" || len(h.object()["changes"].([]any)) != 0 {
		t.Fatalf("wait --timeout 6s took %s after %v: %s", took, h.slept, h.stdout)
	}

	// A server that asks for five minutes is not waited for past the
	// timeout: the answer before it stands, and with none it is the error.
	serve(1, fiveMinutes)
	h.ok("wait", "--timeout", "20s")
	if !slices.Equal(h.slept, []time.Duration{waitEvery}) || h.object()["status"] != "unclaimed" {
		t.Fatalf("wait --timeout 20s slept %v: %s", h.slept, h.stdout)
	}
	serve(0, fiveMinutes)
	if e := h.fails(exitcode.CodeRateLimited, exitcode.Error, "wait", "--timeout", "10s"); len(h.slept) != 0 {
		t.Fatalf("slept %v before %+v", h.slept, e)
	}

	// An interrupt ends the pause it is in.
	serve(math.MaxInt32, silent)
	ctx, cancel := context.WithCancel(t.Context())
	f, pausing, never := h.factory(), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(never) })
	f.Sleep = func(time.Duration) {
		close(pausing)
		<-never
	}
	done := make(chan int)
	go func() { done <- Run(ctx, f, []string{"wait"}) }()
	<-pausing
	cancel()
	select {
	case code := <-done:
		if code != exitcode.Interrupted {
			t.Fatalf("exit %d, want %d", code, exitcode.Interrupted)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait went on pausing after the interrupt")
	}
}

// What the sessions take on at the end of a wait has the time that is
// left, and no more.
func TestWaitEndsAtItsTimeoutWhenAVaultIsSlow(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.ok("exec", "--", "true")
	const hang = 5 * time.Second
	h.api.on("GET /v2/vaults/vlt_p/services", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(hang):
		}
	})
	start := time.Now()
	h.ok("wait", "--timeout", "300ms")
	if took := time.Since(start); took >= hang/2 || h.object()["status"] != "claimed" {
		t.Fatalf("wait --timeout 300ms took %s: %s", took, h.stdout)
	}
}

func TestWaitRefusals(t *testing.T) {
	h, _ := signupHarness(t)
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "wait")
	if !strings.Contains(e.Action, "onecli signup") {
		t.Fatalf("action %q", e.Action)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "wait", "--timeout", "0s")
}

// signup --wait hands the message over on stderr, waits for the first
// change and prints one answer.
func TestSignupWait(t *testing.T) {
	h, s := signupHarness(t)
	s.onRead = func(n int) {
		if n == 2 {
			s.change(func(a *api.Signup) { a.OpenedAt = new("2026-12-16T08:00:00Z") })
		}
	}
	signUp(t, h, s, "--wait", "--no-proof")
	if got := h.object(); got["status"] != "opened" || got["claim_url"] != testClaimURL {
		t.Fatalf("answer %s", h.stdout)
	}
	if !slices.Equal(h.slept, []time.Duration{waitEvery}) || !strings.Contains(h.stderr.String(), "The page should show the code "+testCode) {
		t.Fatalf("slept %v, stderr: %s", h.slept, h.stderr)
	}
}

// status and whoami show the sign-up in each state, and carry it in
// their JSON. Only status shows the claim link.
func TestStatusAndWhoamiShowTheSignup(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--services", "github,linear")

	h.ok("status")
	t.Logf("status prints: %s", h.stdout)
	got := signupOf(t, h)
	if got["status"] != "unclaimed" || got["claim_url"] != testClaimURL || got["code"] != testCode || got["ends_soon"] != false ||
		got["vault_id"] != "vlt_u" || !strings.Contains(fmt.Sprint(got["reminder"]), "waits for your person") {
		t.Fatalf("status %s", h.stdout)
	}
	if h.object()["token_source"] != signInTokenSource || !strings.Contains(h.stderr.String(), "waits for your person to claim it") {
		t.Fatalf("status %s, stderr %s", h.stdout, h.stderr)
	}
	h.ok("whoami")
	if got := signupOf(t, h); got["status"] != "unclaimed" || got["claim_url"] != nil {
		t.Fatalf("whoami %s", h.stdout)
	}
	h.mustNotContain(testClaimURL, "oc_claim_", testCode, signupKeyCanary)
	if !strings.Contains(h.stderr.String(), "waits for your person to claim it") {
		t.Fatalf("whoami stderr: %s", h.stderr)
	}

	// Opened, and a day left.
	s.change(func(a *api.Signup) { a.OpenedAt = new("2026-12-16T08:00:00Z") })
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(2 * time.Hour) })
	h.ok("status")
	if got := signupOf(t, h); got["status"] != "opened" || got["ends_soon"] != true ||
		!strings.Contains(h.stderr.String(), "opened the claim link") || !strings.Contains(h.stderr.String(), "ends in less than a day") {
		t.Fatalf("status %s, stderr %s", h.stdout, h.stderr)
	}

	// A state of a newer server is shown as it is.
	s.change(func(a *api.Signup) { a.Status = "on_hold" })
	h.ok("whoami")
	if got := signupOf(t, h); got["status"] != "on_hold" || !strings.Contains(h.stderr.String(), "this OneCLI account is on_hold") {
		t.Fatalf("whoami %s, stderr %s", h.stdout, h.stderr)
	}

	// Claimed, with one of the two services connected.
	s.change(func(a *api.Signup) {
		claimed(a)
		a.Services[0].State = api.SignupServiceConnected
	})
	h.ok("status")
	got = signupOf(t, h)
	services, _ := json.Marshal(got["services"])
	if got["status"] != "claimed" || got["claimed_by"] != "a***@example.com" || got["manages"] != true || got["vault_id"] != "vlt_p" ||
		got["claim_url"] != nil || got["expires_at"] != nil || got["reminder"] != nil ||
		string(services) != `[{"kind":"app","label":"GitHub","name":"github","state":"connected"},{"kind":"app","label":"Linear","name":"linear","state":"asked"}]` {
		t.Fatalf("status %s", h.stdout)
	}
	h.terminal()
	h.ok("status")
	for _, want := range []string{"claimed by a***@example.com", "manages and starts agent sessions", "github: connected", "linear: waiting for your person"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("the text lacks %q:\n%s", want, h.stdout)
		}
	}
	h.mustNotContain(signupKeyCanary)
}

// Past its end with a key the server no longer knows, the account ended:
// the CLI says so from its own record, with the way to start again.
func TestAnAccountNobodyClaimedIsSaidToHaveEnded(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	s.end()
	// Before its end a dead key is only a dead key.
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "whoami")
	if strings.Contains(e.Error, "ended") {
		t.Fatalf("error %+v", e)
	}
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(-time.Minute) })
	const again = "onecli signup --computer person"
	var printed string
	for _, command := range []string{"status", "whoami"} {
		e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, command)
		if !strings.Contains(e.Error, "nobody claimed this OneCLI account") || e.Action != "run '"+again+"' to start again" {
			t.Fatalf("%s: %+v", command, e)
		}
		printed = strings.TrimSuffix(strings.TrimPrefix(e.Action, "run '"), "' to start again")
	}
	if !strings.Contains(h.stderr.String(), "so it ended. Run '"+again+"' to start again") {
		t.Fatalf("stderr: %s", h.stderr)
	}
	// And the command as printed starts again, over the dead sign-in.
	h.ok(strings.Fields(printed)[1:]...)
	if in, _, _ := signupStore(t).Read(); s.made != 2 || in.DeviceKey != signupKeyNext {
		t.Fatalf("made %d, stored %v", s.made, in)
	}
	h.holdKey(signupKeyNext)

	// A server that takes no sign-ups any more says so to every key. The
	// key is dead all the same, so the account is still said to have ended.
	s.end()
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(-time.Minute) })
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	if e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "status"); !strings.Contains(e.Error, "nobody claimed this OneCLI account") {
		t.Fatalf("status: %+v", e)
	}
}

// An account that ended does not hide a session held here: status shows
// the session whose token this place holds, as it does on any machine,
// and still says that the account ended.
func TestAnEndedAccountDoesNotBlockAHeldSession(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	s.end()
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(-time.Minute) })
	t.Setenv("ONECLI_AGENT_TOKEN", testToken)
	h.ok("status")
	if got := h.object(); got["connected"] != true || got["token_source"] != "ONECLI_AGENT_TOKEN" || got["signup"] != nil {
		t.Fatalf("answer %s", h.stdout)
	}
	if !strings.Contains(h.stderr.String(), "so it ended. Run 'onecli signup --computer person' to start again") {
		t.Fatalf("stderr: %s", h.stderr)
	}
	// Asked for the sign-in's own session, the ended account is the answer.
	h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "status", "--vault", "vlt_u")
}

// A machine that ran nothing for so long that the server kept only the
// device of its claim still holds a key that works. It is not told the
// account ended: it takes over the device, drops the vault that is gone,
// and is signed in like any other.
func TestAClaimTheServerForgotIsStillLearned(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	changeRecord(t, func(r *auth.Signup) { r.ExpiresAt = time.Now().Add(-30 * 24 * time.Hour) })

	h.ok("exec", "--", "true")
	if strings.Contains(h.stderr.String(), "ended") {
		t.Fatalf("a key that works was said to have ended: %s", h.stderr)
	}
	if _, ok := signupStore(t).ReadSignup(); ok {
		t.Fatal("the record is kept")
	}
	if in, _, err := signupStore(t).Read(); err != nil || in.DeviceID != "dev_p" || in.DeviceKey != signupKeyCanary {
		t.Fatalf("stored %v, %v", in, err)
	}
	dir, _ := config.CredentialsDir()
	if all := sessionstore.NewStore(dir).All(); len(all) != 1 || all[0].VaultID != "vlt_p" {
		t.Fatalf("sessions %v", all)
	}

	// The key works, so signup makes nothing over it.
	h.ok("signup", "--computer", "person")
	if got := h.object(); got["status"] != "signed_in" || s.made != 1 {
		t.Fatalf("made %d, answer %s", s.made, h.stdout)
	}
}

// The command that finds the account claimed takes over what the claim
// changed: the device, the vault, and the session of the vault that is
// gone. It says so once.
func TestTheClaimIsLearnedOnce(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	dir, _ := config.CredentialsDir()
	sessions := sessionstore.NewStore(dir)
	implicit := func() (sessionstore.Session, bool) {
		return sessions.VaultOf(h.api.srv.URL, "signupone", sessionstore.Implicit)
	}
	if sess, ok := implicit(); !ok || sess.VaultID != "vlt_u" {
		t.Fatalf("no shared session on the unclaimed vault: %v", sess)
	}

	s.claim()
	h.ok("exec", "--", "true")
	if n := strings.Count(h.stderr.String(), "a***@example.com claimed this OneCLI account. This machine now manages it and starts agent sessions, on vault vlt_p"); n != 1 {
		t.Fatalf("the claim was said %d times: %s", n, h.stderr)
	}
	if in, _, err := signupStore(t).Read(); err != nil || in.DeviceID != "dev_p" || in.DeviceKey != signupKeyCanary {
		t.Fatalf("stored %v, %v", in, err)
	}
	if config.DefaultVault() != "vlt_p" {
		t.Fatalf("default vault %q", config.DefaultVault())
	}
	if _, ok := implicit(); ok {
		t.Fatal("the unclaimed vault is still remembered as the vault to use")
	}
	all := sessions.All()
	if len(all) != 1 || all[0].VaultID != "vlt_p" || s.started != 2 {
		t.Fatalf("sessions %v, started %d", all, s.started)
	}
	if rec := record(t); !rec.Claimed || rec.VaultID != "vlt_p" || rec.Said != "claimed" {
		t.Fatalf("record %#v", rec)
	}

	// Told once: the next commands say nothing and ask nothing.
	reads := len(h.api.callsTo("GET /v2/signups/me"))
	h.ok("exec", "--", "true")
	if strings.Contains(h.stderr.String(), "claimed") || len(h.api.callsTo("GET /v2/signups/me")) != reads {
		t.Fatalf("stderr: %s", h.stderr)
	}
	h.ok("status")
	if strings.Contains(h.stderr.String(), "claimed this OneCLI account") {
		t.Fatalf("status said the claim again: %s", h.stderr)
	}

	// Once the server keeps only the device, the record goes.
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	h.ok("whoami")
	if _, ok := signupStore(t).ReadSignup(); ok || h.object()["signup"] != nil {
		t.Fatalf("the record is kept: %s", h.stdout)
	}
}

// A claim learned while another terminal signed in leaves that sign-in as
// it is: its key, its device, and the vault saved for it. The vault of
// the claim belongs to this sign-up, and is saved only while this
// sign-up is the one stored.
func TestAClaimLearnedLateLeavesANewerSignInAlone(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	store := signupStore(t)
	other := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	// The other terminal signs in and picks its vault while the answer
	// that tells of the claim is on its way.
	s.onRead = func(int) {
		if _, _, err := store.Replace(other, "https://onecli.example.com"); err != nil {
			t.Error(err)
		}
		if err := config.SetConfigValue("vault", "Staging"); err != nil {
			t.Error(err)
		}
	}
	h.ok("whoami")
	if got := config.DefaultVault(); got != "Staging" {
		t.Fatalf("the vault saved for the newer sign-in is now %q", got)
	}
	if in, host, err := store.Read(); err != nil || in != other || host != "https://onecli.example.com" {
		t.Fatalf("stored %v at %q, %v", in, host, err)
	}
}

// A command that learns late that the server keeps only the device
// forgets its own record, never the record of a sign-up another terminal
// made since: that one holds the claim link of an account nobody claimed
// yet.
func TestARecordForgottenLateLeavesANewerSignUpItsOwn(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.ok("whoami")
	store := signupStore(t)
	newer := auth.Signup{API: h.api.srv.URL, TokenID: sessionstore.TokenID(signupKeyNext), ClaimURL: testClaimURL, Code: testCode,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour), VaultID: "vlt_n"}
	// The other terminal signs up while the answer that the server keeps
	// only the device is on its way.
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) {
		was, _, err := store.Read()
		if err == nil {
			err = store.StoreSignup(was, auth.SignIn{DeviceKey: signupKeyNext, DeviceID: "dev_n"}, h.api.srv.URL, newer, func() {})
		}
		if err != nil {
			t.Error(err)
		}
		notFound(w)
	})
	h.ok("whoami")
	if rec, ok := store.ReadSignup(); !ok || rec.TokenID != newer.TokenID || rec.ClaimURL != testClaimURL {
		t.Fatalf("the record of the newer sign-up is %v, %v", rec, ok)
	}
}

// Before the claim connect and run are refused, with the command that
// works, and start nothing. A token handed over is not the sign-up's.
func TestConnectAndRunWaitForTheClaim(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	for _, args := range [][]string{{"connect"}, {"connect", "--dry-run"}, {"run", "--", "true"}, {"run", "--dry-run", "--", "true"}} {
		e := h.fails(exitcode.CodeClaimRequired, exitcode.Forbidden, args...)
		if !strings.Contains(e.Action, "onecli exec -- <command>") || !strings.Contains(e.Action, "onecli status") {
			t.Fatalf("%v: %+v", args, e)
		}
	}
	if s.started != 0 || len(h.execed) != 0 {
		t.Fatalf("started %d sessions, ran %v", s.started, h.execed)
	}
	h.in = testToken + "\n"
	h.ok("connect", "--token", "-", "--dry-run")

	s.claim()
	h.ok("connect", "--dry-run")
	h.ok("run", "--dry-run", "--", "true")
}

// The reminder on a command that is not about the sign-up: said when the
// state changed, then at most every half hour, on stderr, with no link.
func TestTheReminderIsSaidEveryHalfHourAndOnEachChange(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	const line = "onecli: this OneCLI account waits for your person to claim it."
	run := func() string {
		t.Helper()
		h.ok("exec", "--", "true")
		if strings.Contains(h.stdout.String(), "onecli:") || strings.Contains(h.stderr.String(), "oc_claim_") {
			t.Fatalf("stdout %q, stderr %q", h.stdout, h.stderr)
		}
		h.mustNotContain(signupKeyCanary, testCode)
		return h.stderr.String()
	}
	// Told a moment ago by signup: nothing.
	if got := run(); strings.Contains(got, "onecli:") {
		t.Fatalf("said again at once: %s", got)
	}
	changeRecord(t, func(r *auth.Signup) { r.SaidAt = time.Now().Add(-29 * time.Minute) })
	if got := run(); strings.Contains(got, "onecli:") {
		t.Fatalf("said again after 29 minutes: %s", got)
	}
	changeRecord(t, func(r *auth.Signup) { r.SaidAt = time.Now().Add(-31 * time.Minute) })
	if got := run(); strings.Count(got, line) != 1 || !strings.Contains(got, "'onecli status' shows the claim link") {
		t.Fatalf("not said once after 31 minutes: %s", got)
	}
	if got := run(); strings.Contains(got, "onecli:") {
		t.Fatalf("said twice: %s", got)
	}
	// A change is said at once, and once.
	s.change(func(a *api.Signup) { a.OpenedAt = new("2026-12-16T08:00:00Z") })
	if got := run(); strings.Count(got, "your person opened the claim link") != 1 {
		t.Fatalf("the change was not said: %s", got)
	}
	if got := run(); strings.Contains(got, "onecli:") {
		t.Fatalf("the change was said twice: %s", got)
	}
	// A server that does not answer fails no command.
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	run()
	// Commands that never call OneCLI ask nothing.
	reads := len(h.api.callsTo("GET /v2/signups/me"))
	h.ok("version")
	h.ok("config", "get", "api-host")
	if len(h.api.callsTo("GET /v2/signups/me")) != reads {
		t.Fatal("a command that calls nothing asked about the sign-up")
	}
}

// A reminder records when it spoke, never what is connected: only a
// command that shows the services records them as told. The list another
// command stored while a reminder was asking is kept, so the next wait
// does not tell of that service again.
func TestAReminderKeepsTheServicesAnotherCommandReported(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--services", "github")
	store, tokenID := signupStore(t), record(t).TokenID
	s.change(func(a *api.Signup) { a.Services[0].State = api.SignupServiceConnected })
	// A reminder is due. While it asks, status in another terminal shows
	// the service and records it.
	changeRecord(t, func(r *auth.Signup) { r.SaidAt = time.Now().Add(-31 * time.Minute) })
	s.onRead = func(int) {
		if err := store.UpdateSignup(tokenID, func(r *auth.Signup) { r.Connected = []string{"github"} }); err != nil {
			t.Error(err)
		}
	}
	h.ok("exec", "--", "true")
	if !strings.Contains(h.stderr.String(), "onecli: this OneCLI account waits") {
		t.Fatalf("the reminder was not said: %s", h.stderr)
	}
	if got := record(t).Connected; !slices.Equal(got, []string{"github"}) {
		t.Fatalf("the reminder put the connected services back to %q", got)
	}
}

// holdStoredSessions keeps the stored sessions as a command does while it
// starts one: under their lock, for as long as the server takes. Here
// that is until the returned func is called or the test ends, and never
// longer than atMost.
func holdStoredSessions(t *testing.T, atMost time.Duration) (free func()) {
	t.Helper()
	dir, _ := config.CredentialsDir()
	starting, stop, started := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(started)
		_, _ = sessionstore.NewStore(dir).Get(context.Background(), sessionstore.Key{API: "another", TokenID: "another", Vault: "another"}, sessionstore.Options{},
			func(context.Context, sessionstore.Session) (sessionstore.Session, error) {
				close(starting)
				select {
				case <-stop:
				case <-time.After(atMost):
				}
				return sessionstore.Session{}, errors.New("stopped")
			})
	}()
	<-starting
	free = sync.OnceFunc(func() { close(stop); <-started })
	t.Cleanup(free)
	return free
}

// Another command that is starting a session holds the stored sessions
// for as long as its server takes. A wait keeps its timeout through
// that, when it finds the claim and when its sessions take on what their
// vaults gained, and a command that checks a vault is held for the few
// seconds of a check at most. What could not be stored is stored by the
// next command.
func TestTheStoredSessionsHeldByAnotherCommandHoldNoneForLong(t *testing.T) {
	const hang = 5 * time.Second
	quick := func(t *testing.T, h *harness, args ...string) {
		t.Helper()
		start := time.Now()
		h.ok(args...)
		if took := time.Since(start); took >= hang/2 {
			t.Fatalf("%v took %s while another command held the stored sessions", args, took)
		}
	}

	t.Run("a wait that finds the claim", func(t *testing.T) {
		h, s := signupHarness(t)
		signUp(t, h, s)
		h.ok("exec", "--", "true")
		s.claim()
		free := holdStoredSessions(t, hang)
		quick(t, h, "wait", "--timeout", "300ms")
		if h.object()["status"] != "claimed" || !strings.Contains(h.stderr.String(), "the next command tries again") || record(t).Claimed {
			t.Fatalf("stdout: %s\nstderr: %s\nrecorded as claimed: %v", h.stdout, h.stderr, record(t).Claimed)
		}
		free()
		h.ok("status")
		if !record(t).Claimed {
			t.Fatal("the next command did not store the claim")
		}
	})

	t.Run("a wait whose sessions follow their vaults", func(t *testing.T) {
		h, s := signupHarness(t)
		signUp(t, h, s)
		s.claim()
		h.ok("exec", "--", "true")
		holdStoredSessions(t, hang)
		quick(t, h, "wait", "--timeout", "300ms")
		if h.object()["status"] != "claimed" {
			t.Fatalf("stdout: %s", h.stdout)
		}
	})

	t.Run("a command that checks a vault", func(t *testing.T) {
		h, s := signupHarness(t)
		signUp(t, h, s)
		s.claim()
		h.ok("exec", "--", "true")
		agedSession(t, 21*time.Second)
		real := followVaultTimeout
		followVaultTimeout = 100 * time.Millisecond
		t.Cleanup(func() { followVaultTimeout = real })
		holdStoredSessions(t, hang)
		quick(t, h, "exec", "--", "true")
		quick(t, h, "status")
		if got := len(h.api.callsTo("GET /v2/vaults/vlt_p/services")); got != 0 {
			t.Fatalf("the vault was read %d times by a check whose turn never came", got)
		}
	})
}

// agedSession makes the shared session look checked d ago.
func agedSession(t *testing.T, d time.Duration) {
	t.Helper()
	dir, _ := config.CredentialsDir()
	store := sessionstore.NewStore(dir)
	for _, sess := range store.All() {
		err := store.Follow(t.Context(), sess.Key, sess.Token, func(sessionstore.Session) (time.Time, []string) { return time.Now().Add(-d), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The session a sign-in's commands share takes on the services its vault
// gained: checked at most every 20 seconds, and always by status,
// services and wait.
func TestTheSharedSessionFollowsItsVault(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.ok("exec", "--", "true")
	s.mu.Lock()
	s.vaultServices = []api.Service{{ID: "svc_test", VaultID: "vlt_p", Name: "Test key"}, {ID: "svc_gh", VaultID: "vlt_p", Name: "GitHub"}}
	s.sessionServices = []api.SessionService{{ID: "svc_test", Name: "Test key"}}
	s.mu.Unlock()
	const read = "GET /v2/vaults/vlt_p/services"
	added := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(s.added)
	}

	// Started a moment ago: it has what the vault had.
	h.ok("exec", "--", "true")
	agedSession(t, 19*time.Second)
	h.ok("exec", "--", "true")
	h.ok("check", "GET", "https://api.github.com/user")
	if len(h.api.callsTo(read)) != 0 || len(added()) != 0 {
		t.Fatalf("checked within 20 seconds: %v", added())
	}
	// After 20 seconds the next command gives it the service it lacks.
	agedSession(t, 21*time.Second)
	h.ok("exec", "--", "true")
	puts := h.api.callsTo("PUT /v2/agent-sessions/ses_u2/services/svc_gh")
	if len(h.api.callsTo(read)) != 1 || !slices.Equal(added(), []string{"svc_gh"}) || len(puts) != 1 || puts[0].Auth != "Bearer "+signupKeyCanary {
		t.Fatalf("reads %d, added %v", len(h.api.callsTo(read)), added())
	}
	h.ok("exec", "--", "true")
	if len(h.api.callsTo(read)) != 1 {
		t.Fatal("checked again within 20 seconds")
	}
	// status, services and wait always check.
	s.mu.Lock()
	s.sessionServices = append(s.sessionServices, api.SessionService{ID: "svc_gh", Name: "GitHub"})
	s.mu.Unlock()
	for n, command := range []string{"status", "services", "wait"} {
		h.ok(command)
		if got := len(h.api.callsTo(read)); got != n+2 {
			t.Fatalf("%s: %d reads, want %d", command, got, n+2)
		}
	}
	if !slices.Equal(added(), []string{"svc_gh"}) {
		t.Fatalf("a service the session has was added again: %v", added())
	}
}

// A service a person took out of the shared session stays out: the
// session gains only what its vault gained. That holds when the start
// listed the session's services, and when it listed none, which is also
// how a session stored by an older onecli reads: the first check then
// tells a service the vault had at the start from one connected since.
func TestAServiceTakenOutOfTheSharedSessionStaysOut(t *testing.T) {
	const before, started, after = "2026-12-16T09:00:00Z", "2026-12-16T10:00:00Z", "2026-12-16T11:00:00Z"
	test := api.Service{ID: "svc_test", VaultID: "vlt_p", Name: "Test key", CreatedAt: before}
	github := api.Service{ID: "svc_gh", VaultID: "vlt_p", Name: "GitHub", CreatedAt: before}
	linear := api.Service{ID: "svc_lin", VaultID: "vlt_p", Name: "Linear", CreatedAt: after}
	holds := func(services ...api.Service) []api.SessionService {
		return mapRows(services, func(sv api.Service) api.SessionService { return api.SessionService{ID: sv.ID, Name: sv.Name} })
	}
	for _, tc := range []struct {
		name string
		// listed says the start's answer lists the session's services.
		listed bool
	}{
		{name: "the start lists the session's services", listed: true},
		{name: "the start lists none, as for a session an older onecli stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, s := signupHarness(t)
			signUp(t, h, s)
			s.claim()
			set := func(vault []api.Service, session []api.SessionService) {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.vaultServices, s.sessionServices, s.sessionCreatedAt = vault, session, started
			}
			added := func() []string {
				s.mu.Lock()
				defer s.mu.Unlock()
				return slices.Clone(s.added)
			}
			if tc.listed {
				set([]api.Service{test, github}, holds(test, github))
			}
			h.ok("exec", "--", "true")

			// A person takes GitHub out of the session, and connects Linear.
			set([]api.Service{test, github, linear}, holds(test))
			h.ok("status")
			if !slices.Equal(added(), []string{"svc_lin"}) {
				t.Fatalf("the session was given %v, want only the service its vault gained", added())
			}
			// Then they take Linear out too: it stays out, like GitHub.
			h.ok("status")
			h.ok("services")
			if !slices.Equal(added(), []string{"svc_lin"}) {
				t.Fatalf("a service taken out of the session came back: %v", added())
			}
		})
	}
}

// The check that follows a vault is given a few seconds in all, so a slow
// server does not hold a ready command. A service whose add got no answer
// in that time is given at the next check.
func TestFollowingAVaultNeverHoldsACommandForLong(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.ok("exec", "--", "true")
	s.mu.Lock()
	s.vaultServices = []api.Service{{ID: "svc_gh", VaultID: "vlt_p", Name: "GitHub"}}
	s.mu.Unlock()
	real := followVaultTimeout
	followVaultTimeout = 100 * time.Millisecond
	t.Cleanup(func() { followVaultTimeout = real })
	const slow = 3 * time.Second
	var puts atomic.Int32
	h.api.on("PUT /v2/agent-sessions/ses_u2/services/svc_gh", func(w http.ResponseWriter, r *http.Request) {
		if puts.Add(1) == 1 {
			select {
			case <-r.Context().Done():
			case <-time.After(slow):
			}
		}
		w.WriteHeader(204)
	})

	start := time.Now()
	h.ok("status")
	if took := time.Since(start); took >= slow {
		t.Fatalf("status waited %s for a slow server", took)
	}
	h.ok("status")
	h.ok("status")
	if got := puts.Load(); got != 2 {
		t.Fatalf("the service was asked for %d times, want 2: once with no answer, once given", got)
	}
}

// A service the server is slow to add does not use up the time of the
// others: the adds go out together, and each one answered is given. The
// slow one is asked for again at the next check.
func TestASlowAddHoldsNoOtherServiceBack(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	h.ok("exec", "--", "true")
	s.mu.Lock()
	s.vaultServices = []api.Service{{ID: "svc_slow", VaultID: "vlt_p", Name: "Slow"}, {ID: "svc_gh", VaultID: "vlt_p", Name: "GitHub"}}
	s.mu.Unlock()
	real := followVaultTimeout
	followVaultTimeout = 200 * time.Millisecond
	t.Cleanup(func() { followVaultTimeout = real })
	const slow = "PUT /v2/agent-sessions/ses_u2/services/svc_slow"
	h.api.on(slow, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	added := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(s.added)
	}

	h.ok("status")
	if !slices.Equal(added(), []string{"svc_gh"}) {
		t.Fatalf("the session was given %v while another add was slow, want svc_gh", added())
	}
	h.ok("status")
	if got := len(h.api.callsTo(slow)); got != 2 || !slices.Equal(added(), []string{"svc_gh"}) {
		t.Fatalf("the slow service was asked for %d times, want 2, and the session was given %v", got, added())
	}
}

// Commands that check at once take turns, each on what the one before
// stored. One that read the vault before it gained a service records
// nothing over the check that gave the session that service: when a
// person takes it out afterwards, it stays out.
func TestChecksAtOnceNeverGiveBackWhatWasTakenOut(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s)
	s.claim()
	test := api.Service{ID: "svc_test", VaultID: "vlt_p", Name: "Test key"}
	github := api.Service{ID: "svc_gh", VaultID: "vlt_p", Name: "GitHub"}
	s.mu.Lock()
	s.vaultServices = []api.Service{test}
	s.sessionServices = []api.SessionService{{ID: test.ID, Name: test.Name}}
	s.mu.Unlock()
	h.ok("exec", "--", "true")
	dir, _ := config.CredentialsDir()
	store := sessionstore.NewStore(dir)
	stored := func() sessionstore.Session {
		all := store.All()
		i := slices.IndexFunc(all, func(e sessionstore.Session) bool { return e.VaultID == "vlt_p" })
		if i < 0 {
			t.Fatalf("no session of the claimed vault is stored: %v", all)
		}
		return all[i]
	}
	check := func(sess sessionstore.Session) {
		(&sessionSource{f: h.factory(), key: h.deviceKey, api: sess.API, store: store}).followVault(t.Context(), sess, true)
	}
	added := func() []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Clone(s.added)
	}

	// The first check's read of the vault is answered late, with the vault
	// as it was when it asked. The vault gains GitHub meanwhile.
	asked, answer := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	h.api.on("GET /v2/vaults/vlt_p/services", func(w http.ResponseWriter, _ *http.Request) {
		if reads.Add(1) > 1 {
			page(w, []api.Service{test, github})
			return
		}
		close(asked)
		<-answer
		page(w, []api.Service{test})
	})
	sess := stored()
	first, second := make(chan struct{}), make(chan struct{})
	go func() { check(sess); close(first) }()
	<-asked
	go func() { check(sess); close(second) }()
	// With nothing to make it wait its turn, the second check is done
	// before the first one's read is answered.
	select {
	case <-second:
	case <-time.After(300 * time.Millisecond):
	}
	close(answer)
	<-first
	<-second
	if !slices.Equal(added(), []string{"svc_gh"}) {
		t.Fatalf("the session was given %v, want svc_gh once", added())
	}
	// A person takes GitHub out of the session. The next command checks.
	check(stored())
	if !slices.Equal(added(), []string{"svc_gh"}) {
		t.Fatalf("a service taken out of the session came back: %v", added())
	}
}

// A session handed over as a token is never changed, and neither is one
// started for chosen services.
func TestOnlyASharedSessionFollowsItsVault(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv("ONECLI_AGENT_TOKEN", testToken)
	h.ok("status")
	h.ok("services")
	for _, c := range h.api.allCalls() {
		if c.Method == http.MethodPut || strings.HasPrefix(c.Path, "/v2/vaults/") {
			t.Fatalf("a held session was checked against a vault: %s %s", c.Method, c.Path)
		}
	}
	t.Setenv("ONECLI_AGENT_TOKEN", "")
	src, err := h.factory().newSessionSource(testKey, "vlt_1")
	if err != nil {
		t.Fatal(err)
	}
	src.services = []string{"svc_1"}
	src.followVault(t.Context(), sessionstore.Session{SessionID: "ses_4", VaultID: "vlt_1"}, true)
	src.services, src.store = nil, nil
	src.followVault(t.Context(), sessionstore.Session{SessionID: "ses_4", VaultID: "vlt_1"}, true)
	for _, c := range h.api.allCalls() {
		if c.Method == http.MethodPut || strings.HasPrefix(c.Path, "/v2/vaults/") {
			t.Fatalf("a session for chosen services, or a run's own, was checked: %s %s", c.Method, c.Path)
		}
	}
}

// With no account the error names both ways in, and a sign-in nobody
// answers ends by naming the one that needs no person.
func TestTheWaysInNameEachOther(t *testing.T) {
	h, _ := signupHarness(t)
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "vaults", "list")
	if !strings.Contains(e.Action, "'onecli login' (your person is here)") || !strings.Contains(e.Action, "'onecli signup --computer agent' (your own computer)") {
		t.Fatalf("action %q", e.Action)
	}
	e = h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "services")
	if !strings.Contains(e.Action, "onecli login") || !strings.Contains(e.Action, "onecli signup") {
		t.Fatalf("action %q", e.Action)
	}
	h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(cliSession)) })
	for _, status := range []string{"pending", "expired"} {
		h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"status": status})
		})
		e = h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "login", "--no-open", "--timeout", "4s")
		if !strings.Contains(e.Action, "onecli signup") || !strings.Contains(e.Action, "onecli login") {
			t.Fatalf("%s: action %q", status, e.Action)
		}
	}
}

// A person who claims as the other kind leaves the key held to be
// replaced: the next look collects the new key once, stores it in its own
// file, drops the old one, and carries on with the claim. The old key is
// sent no more.
func TestASwitchedClaimReplacesTheKeyByItself(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	old := record(t).TokenID
	s.claimAsMachine()
	h.ok("wait")
	in, _, err := signupStore(t).Read()
	if err != nil || in.AuthKey != signupKeyMachine || in.DeviceKey != "" || in.DeviceID != "" {
		t.Fatalf("stored %v, %v", in, err)
	}
	if rec := record(t); rec.TokenID == old || rec.TokenID != "signupmch" || !rec.Claimed || rec.VaultID != "vlt_p" {
		t.Fatalf("record %+v", rec)
	}
	if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 1 {
		t.Fatalf("%d key replacements", n)
	}
	if !strings.Contains(h.stderr.String(), "a machine on one vault") {
		t.Fatalf("stderr %s", h.stderr)
	}
	h.mustNotContain(signupKeyMachine, signupKeyCanary)
	// The next run holds the new key, and asks for no other.
	h.holdKey(signupKeyMachine)
	h.ok("status")
	if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 1 {
		t.Fatalf("%d key replacements", n)
	}
}

// --new with no --computer is refused before the account this machine
// has is deleted: its key and claim link keep working.
func TestSignupNewWithoutTheComputerKeepsTheAccount(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	h.fails(exitcode.CodeValidation, exitcode.Error, "signup", "--new")
	if n := len(h.api.callsTo("DELETE /v2/signups/me")); n != 0 || s.made != 1 || s.account == nil {
		t.Fatalf("deletes %d, made %d", n, s.made)
	}
}

// Setup run again after the claim passes the --computer it signed up
// with: that changes nothing, so the claimed account is shown. Another
// kind is still refused.
func TestSignupAfterTheClaimTakesTheSameComputer(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	s.claim()
	h.ok("signup", "--computer", "agent")
	if got := h.object(); got["status"] != api.SignupClaimed {
		t.Fatalf("answer %s", h.stdout)
	}
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "signup", "--computer", "person")
}

// The person chose the other kind at the claim: setup run again with the
// kind it signed up with still shows the claimed account, before the key
// is replaced and after.
func TestSignupAfterASwitchedClaimTakesTheFirstComputer(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "person", "--no-proof")
	s.claimAsMachine()
	for range 2 {
		h.ok("signup", "--computer", "person")
		if got := h.object(); got["status"] != api.SignupClaimed {
			t.Fatalf("answer %s", h.stdout)
		}
		// The next run holds what is stored now: the machine's new key.
		in, _, err := signupStore(t).Read()
		if err != nil || in.AuthKey == "" {
			t.Fatalf("stored sign-in %+v, %v", in, err)
		}
		h.holdKey(in.AuthKey)
	}
}

// whoami that finds a switched claim goes on with the new key: the old
// one is not sent after it was replaced.
func TestWhoamiAfterASwitchedClaimUsesTheNewKey(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	s.claimAsMachine()
	h.ok("whoami")
	replaced := false
	for _, c := range h.api.allCalls() {
		if c.Method == http.MethodPost && c.Path == "/v2/signups/me/key" {
			replaced = true
			continue
		}
		if replaced && c.Auth == "Bearer "+signupKeyCanary {
			t.Fatalf("the old key was sent after it was replaced: %s %s", c.Method, c.Path)
		}
	}
	if !replaced || h.object()["identity"] == nil {
		t.Fatalf("answer %s", h.stdout)
	}
}

// A record written before the computer was stored is read by the key it
// goes with: an auth key is the agent's own computer, with no guess.
func TestARecordWithNoComputerGoesByItsKey(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	changeRecord(t, func(r *auth.Signup) { r.Computer = "" })
	h.ok("signup", "--computer", "agent")
	if got := h.object(); got["status"] != api.SignupUnclaimed {
		t.Fatalf("answer %s", h.stdout)
	}
}

// A machine whose person claims it as one of their devices: the auth key
// is replaced by a device key, the device id is stored with it, and the
// command goes on with the new key. The old one is sent no more.
func TestASwitchedClaimReplacesAMachinesKeyByADevicesKey(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	s.claimAsDevice()
	h.ok("wait")
	in, _, err := signupStore(t).Read()
	if err != nil || in.DeviceKey != signupKeyDevice || in.AuthKey != "" || in.DeviceID != "dev_p" {
		t.Fatalf("stored %v, %v", in, err)
	}
	if rec := record(t); rec.TokenID != "signupdev" || !rec.Claimed || rec.VaultID != "vlt_p" {
		t.Fatalf("record %+v", rec)
	}
	if !strings.Contains(h.stderr.String(), "one of their devices") {
		t.Fatalf("stderr %s", h.stderr)
	}
	oldKey := strings.Replace(signupKeyCanary, "oc_device_", "oc_auth_", 1)
	h.mustNotContain(signupKeyDevice, oldKey)
	h.holdKey(signupKeyDevice)
	h.ok("whoami")
	replaced := false
	for _, c := range h.api.allCalls() {
		if c.Method == http.MethodPost && c.Path == "/v2/signups/me/key" {
			replaced = true
			continue
		}
		if replaced && c.Auth == "Bearer "+oldKey {
			t.Fatalf("the old key was sent after it was replaced: %s %s", c.Method, c.Path)
		}
	}
	if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 1 || h.object()["identity"] == nil {
		t.Fatalf("%d key replacements, answer %s", n, h.stdout)
	}
}

// A dry run never collects a replaced key: the server hands it once and
// the key held stops working, so a preview would change the sign-in.
func TestADryRunNeverReplacesTheKey(t *testing.T) {
	for _, args := range [][]string{
		{"signup", "--computer", "person", "--dry-run"},
		{"request", "gmail", "--dry-run"},
	} {
		t.Run(args[0], func(t *testing.T) {
			h, s := signupHarness(t)
			signUp(t, h, s, "--no-proof")
			s.claimAsMachine()
			h.ok(args...)
			if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 0 {
				t.Fatalf("%d key replacements", n)
			}
			if in, _, _ := signupStore(t).Read(); in.DeviceKey != signupKeyCanary || in.AuthKey != "" {
				t.Fatalf("stored %v", in)
			}
			if record(t).Claimed {
				t.Fatal("a dry run stored the claim")
			}
		})
	}
}

// Another command collected the new key while this one read the sign-up
// with the old key: this one takes the key stored, and never sends the
// old one, which works no more, to collect it again.
func TestAKeyAnotherCommandCollectedIsTakenFromTheStore(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--no-proof")
	s.claimAsMachine()
	first := true
	h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+s.key {
			writeV2Error(w, 401, "unauthenticated", "Invalid API key or token.")
			return
		}
		answer := *s.account
		if first {
			// The other command collects and stores the key now.
			first = false
			s.account.ReplaceKey, s.key = false, signupKeyMachine
			store := signupStore(t)
			rec, _ := store.ReadSignup()
			if err := store.ReplaceSignupKey(rec.TokenID, signupKeyCanary, signupKeyMachine, "signupmch"); err != nil {
				t.Error(err)
			}
		}
		writeJSON(w, 200, answer)
	})
	h.ok("wait")
	if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 0 {
		t.Fatalf("%d key replacements", n)
	}
	if in, _, _ := signupStore(t).Read(); in.AuthKey != signupKeyMachine || !record(t).Claimed {
		t.Fatalf("stored %v, record %+v", in, record(t))
	}
}

// Another terminal logged out and signed up again while this command
// read the switched claim: the key stored now is another sign-up's, at
// another API or with another claim link. This command adopts none of
// it: it collects no key, sends the stored key nowhere, and overwrites
// nothing.
func TestAKeyOfAnotherSignupIsNeverTaken(t *testing.T) {
	const otherKey = "oc_auth_othersign_CANARY555"
	for name, change := range map[string]func(*auth.Signup){
		"another API":    func(r *auth.Signup) { r.API = "https://other.example.test" },
		"another record": func(r *auth.Signup) { r.ClaimURL += "-other" },
	} {
		t.Run(name, func(t *testing.T) {
			h, s := signupHarness(t)
			signUp(t, h, s, "--no-proof")
			s.claimAsMachine()
			first := true
			var other auth.Signup
			h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, r *http.Request) {
				s.mu.Lock()
				defer s.mu.Unlock()
				if first {
					first = false
					store := signupStore(t)
					was, _, err := store.Read()
					if err != nil {
						t.Error(err)
					}
					other = record(t)
					other.TokenID = "othersign"
					change(&other)
					if err := store.StoreSignup(was, auth.SignInOf(otherKey), other.API, other, func() {}); err != nil {
						t.Error(err)
					}
				}
				writeJSON(w, 200, *s.account)
			})
			h.fails(exitcode.CodeError, exitcode.Error, "wait")
			if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 0 {
				t.Fatalf("%d key replacements", n)
			}
			for _, c := range h.api.allCalls() {
				if c.Auth == "Bearer "+otherKey {
					t.Fatalf("the other sign-up's key was sent: %s %s", c.Method, c.Path)
				}
			}
			in, _, err := signupStore(t).Read()
			if err != nil || in.AuthKey != otherKey || in.DeviceKey != "" {
				t.Fatalf("stored %v, %v", in, err)
			}
			if got := record(t); got.TokenID != other.TokenID || got.API != other.API || got.ClaimURL != other.ClaimURL || got.Claimed {
				t.Fatalf("record %+v, want %+v", got, other)
			}
			h.mustNotContain(otherKey)
		})
	}
}

// wait holds the old key while another command (status) collects the
// switched claim's new key and stores it: between two asks, or while
// wait's ask is on its way and the server refuses the old key. wait goes
// on with the stored key and never collects one itself.
func TestWaitTakesTheKeyAnotherCommandCollected(t *testing.T) {
	for name, during := range map[string]bool{"between two asks": false, "during an ask": true} {
		t.Run(name, func(t *testing.T) {
			h, s := signupHarness(t)
			signUp(t, h, s, "--no-proof")
			asks := 0
			h.api.on("GET /v2/signups/me", func(w http.ResponseWriter, r *http.Request) {
				s.mu.Lock()
				defer s.mu.Unlock()
				asks++
				if asks == 1 && during || asks == 2 && !during {
					// The other command collects and stores the new key now.
					s.mu.Unlock()
					s.claimAsMachine()
					s.mu.Lock()
					s.account.ReplaceKey, s.key = false, signupKeyMachine
					store := signupStore(t)
					rec, _ := store.ReadSignup()
					if err := store.ReplaceSignupKey(rec.TokenID, signupKeyCanary, signupKeyMachine, "signupmch"); err != nil {
						t.Error(err)
					}
				}
				if r.Header.Get("Authorization") != "Bearer "+s.key {
					writeV2Error(w, 401, "unauthenticated", "Invalid API key or token.")
					return
				}
				writeJSON(w, 200, *s.account)
			})
			h.ok("wait")
			if n := len(h.api.callsTo("POST /v2/signups/me/key")); n != 0 {
				t.Fatalf("%d key replacements", n)
			}
			if got := h.object()["status"]; got != api.SignupClaimed {
				t.Fatalf("answer %s", h.stdout)
			}
			if in, _, _ := signupStore(t).Read(); in.AuthKey != signupKeyMachine || !record(t).Claimed {
				t.Fatalf("stored %v, record %+v", in, record(t))
			}
		})
	}
}
