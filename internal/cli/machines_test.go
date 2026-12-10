package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// A vault's machines are listed by vault. No key is ever in a
// list.
func TestMachinesList(t *testing.T) {
	h := ownerHarness(t)
	h.ok("machines", "list", "--vault", "Team")
	l := h.list()
	if len(l) != 2 || l[0]["id"] != "mch_1" || l[0]["name"] != "ci-runner" || l[0]["kind"] != nil ||
		l[0]["vault_id"] != "vlt_1" || l[0]["owner"] != nil || l[0]["paused"] != false || l[0]["auth_key_count"] != 1.0 {
		t.Fatalf("machines = %v", l)
	}
	if c := h.api.callsTo("GET /v2/vaults/vlt_1/machines"); len(c) != 1 || c[0].Query != "limit=100" {
		t.Fatalf("calls = %+v", c)
	}

	h.terminal().ok("machines", "list", "--vault", "Team")
	for _, want := range []string{"ci-runner", "mch_1", "AUTH KEYS", "LIVE SESSIONS"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Fatalf("table lacks %q:\n%s", want, h.stdout)
		}
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	h.mustNotContain("oc_auth_")

	e := h.fails(exitcode.CodeValidation, exitcode.Error, "machines", "list")
	if !strings.Contains(e.Error, "--vault") {
		t.Fatalf("error = %q", e.Error)
	}
	// The flags of the identities family are gone.
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "list", "--mine")
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "list", "--vault", "Team", "--computers")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "machines", "list", "--vault", "nope")
}

func TestMachinesGet(t *testing.T) {
	h := ownerHarness(t)
	h.ok("machines", "get", "mch_1")
	if got := h.object(); got["name"] != "ci-runner" || got["description"] != "Runs the nightly agents" ||
		got["created_by"].(map[string]any)["person"] != "ada@example.com" {
		t.Fatalf("identity = %v", got)
	}
	h.terminal().ok("machines", "get", "mch_2")
	if out := h.stdout.String(); !strings.Contains(out, "build-box") || !strings.Contains(out, "vlt_1") {
		t.Fatalf("detail = %s", out)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "machines", "get", "mch_none")
	h.fails(exitcode.CodeValidation, exitcode.Error, "machines", "get", "a/b")
}

// create makes the machine, then its first auth key, and prints that key
// once with the API it is good at.
func TestMachinesCreate(t *testing.T) {
	h := ownerHarness(t)
	h.ok("machines", "create", "--vault", "Team", "--name", "deploy", "--description", "Ships", "--for", "30d")
	got := h.object()
	key, _ := got["auth_key"].(map[string]any)
	if got["id"] != "mch_new" || got["name"] != "deploy" || got["vault_id"] != "vlt_1" ||
		key["key"] != authKeyCanary || key["name"] != firstAuthKeyName || key["machine_id"] != "mch_new" ||
		key["expires_at"] != "2026-12-31T10:00:00Z" || key["api"] != h.api.srv.URL ||
		got["auth_key_count"] != 1.0 {
		t.Fatalf("created = %v", got)
	}
	made := h.api.callsTo("POST /v2/vaults/vlt_1/machines")
	if len(made) != 1 || made[0].Body["name"] != "deploy" || made[0].Body["description"] != "Ships" || len(made[0].Body) != 2 {
		t.Fatalf("create = %+v", made)
	}
	// The key's call is the one write that is never sent twice.
	keys := h.api.callsTo("POST /v2/machines/mch_new/auth-keys")
	if len(keys) != 1 || keys[0].Body["name"] != firstAuthKeyName || keys[0].Body["expiresInDays"] != 30.0 || keys[0].Idempotency != "" {
		t.Fatalf("key = %+v", keys)
	}
	if made[0].Idempotency == "" {
		t.Fatal("the identity was made without an Idempotency-Key")
	}

	// A person reads the key once, and how to hand it over with no
	// command line that holds it.
	h.terminal().ok("machines", "create", "--vault", "Team", "--name", "deploy")
	out := h.stdout.String()
	for _, want := range []string{authKeyCanary, "shown only now", "set " + config.AuthKeyVar + " from the secret store", "onecli login --auth-key -", h.api.srv.URL} {
		if !strings.Contains(out, want) {
			t.Fatalf("text lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, authKeyCanary) != 1 || strings.Contains(h.stderr.String(), authKeyCanary) {
		t.Fatalf("the key is printed more than once:\n%s\n%s", out, h.stderr)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
}

func TestMachinesCreateRefusals(t *testing.T) {
	h := ownerHarness(t)
	// A dry run names both calls and makes neither.
	h.ok("machines", "create", "--vault", "Team", "--name", "deploy", "--dry-run")
	if got := h.object(); got["dry_run"] != true || len(got["payload"].(map[string]any)["requests"].([]any)) != 2 {
		t.Fatalf("dry run = %v", got)
	}
	for _, c := range h.api.allCalls() {
		if c.Method != http.MethodGet {
			t.Fatalf("a dry run wrote: %+v", c)
		}
	}
	h.mustNotContain(authKeyCanary)

	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "machines", "create", "--vault", "Team", "--name", "ci-runner")
	if e.Action != machineNameTaken {
		t.Fatalf("action = %q", e.Action)
	}
	if c := h.api.callsTo("POST /v2/machines/mch_new/auth-keys"); len(c) != 0 {
		t.Fatalf("a key was made for an identity that was not: %+v", c)
	}
	for _, args := range [][]string{
		{"--vault", "Team", "--name", ""},
		{"--vault", "Team", "--name", strings.Repeat("n", 65)},
		{"--vault", "Team", "--name", "a\x1bb"},
		{"--vault", "Team", "--name", "x", "--description", strings.Repeat("d", 201)},
		{"--vault", "Team", "--name", "x", "--for", "0d"},
		{"--vault", "Team", "--name", "x", "--for", "366d"},
		{"--vault", "Team", "--name", "x", "--for", "30"},
		{"--vault", "Team", "--name", "x", "--for", "12h"},
		{"--vault", "Team", "--name", "x", "--for", "1.5d"},
	} {
		h.api.forget()
		h.fails(exitcode.CodeValidation, exitcode.Error, append([]string{"machines", "create"}, args...)...)
		if c := h.api.allCalls(); len(c) != 0 {
			t.Fatalf("%q called the API: %+v", args, c)
		}
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "create", "--name", "x")
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "create", "--vault", "Team")
	// No kind can be asked for: a computer is made by onecli login alone.
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "create", "--vault", "Team", "--name", "x", "--kind", "computer")
}

// An identity that was made while its key was not is said, with the way to
// make the key: nobody makes the identity twice.
func TestMachinesCreateSaysAnIdentityWithNoKey(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("POST /v2/machines/mch_new/auth-keys", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "Try again later.")
	})
	e := h.fails(exitcode.CodeUnavailable, exitcode.Error, "machines", "create", "--vault", "Team", "--name", "deploy")
	if !strings.Contains(e.Error, "mch_new") || !strings.Contains(e.Error, "was made") ||
		!strings.Contains(e.Action, "onecli machines keys create mch_new") {
		t.Fatalf("error = %+v", e)
	}
	// The call may have made the key and lost the answer: the name is
	// then taken, so the step lists and revokes before it makes.
	list, revoke, create := strings.Index(e.Action, "onecli machines keys list mch_new"), strings.Index(e.Action, "revoke one named"),
		strings.Index(e.Action, "onecli machines keys create mch_new")
	if list < 0 || revoke < list || create < revoke {
		t.Fatalf("action = %q", e.Action)
	}
	// The key's call was made once: a retry could make a key nobody holds.
	if c := h.api.callsTo("POST /v2/machines/mch_new/auth-keys"); len(c) != 1 {
		t.Fatalf("the key was asked for %d times", len(c))
	}
}

func TestMachinesUpdatePauseResume(t *testing.T) {
	h := ownerHarness(t)
	h.ok("machines", "update", "mch_1", "--name", "ci-2", "--description", "")
	if got := h.object(); got["name"] != "ci-2" || got["description"] != "" {
		t.Fatalf("updated = %v", got)
	}
	if c := h.api.callsTo("PATCH /v2/machines/mch_1"); len(c) != 1 || c[0].Body["name"] != "ci-2" || c[0].Body["description"] != "" || len(c[0].Body) != 2 {
		t.Fatalf("patch = %+v", c)
	}
	h.api.forget()
	h.ok("machines", "pause", "mch_1")
	if got := h.object(); got["paused"] != true {
		t.Fatalf("paused = %v", got)
	}
	h.ok("machines", "resume", "mch_1")
	if got := h.object(); got["paused"] != false {
		t.Fatalf("resumed = %v", got)
	}
	c := h.api.callsTo("PATCH /v2/machines/mch_1")
	if len(c) != 2 || c[0].Body["paused"] != true || c[1].Body["paused"] != false || len(c[0].Body) != 1 {
		t.Fatalf("patches = %+v", c)
	}
	h.terminal().ok("machines", "pause", "mch_1")
	if !strings.Contains(h.stdout.String(), `Paused machine "ci-runner" (mch_1)`) {
		t.Fatalf("text = %s", h.stdout)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false

	h.api.forget()
	h.ok("machines", "pause", "mch_1", "--dry-run")
	h.ok("machines", "update", "mch_1", "--name", "x", "--dry-run")
	if c := h.api.allCalls(); len(c) != 0 {
		t.Fatalf("a dry run called: %+v", c)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "machines", "update", "mch_1")
	h.fails(exitcode.CodeValidation, exitcode.Error, "machines", "update", "mch_1", "--name", "")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "machines", "resume", "mch_none")
}

func TestMachinesDelete(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "machines", "delete", "mch_1")
	if !strings.Contains(e.Action, "--yes") || len(h.api.callsTo("DELETE /v2/machines/mch_1")) != 0 {
		t.Fatalf("error = %+v", e)
	}
	h.ok("machines", "delete", "mch_1", "--dry-run")
	if len(h.api.callsTo("DELETE /v2/machines/mch_1")) != 0 {
		t.Fatal("a dry run deleted")
	}
	h.ok("machines", "delete", "mch_1", "--yes")
	if got := h.object(); got["id"] != "mch_1" || got["deleted"] != true || len(h.api.callsTo("DELETE /v2/machines/mch_1")) != 1 {
		t.Fatalf("deleted = %v", got)
	}
	// A person is asked by name, and told what goes with it.
	h.terminal().in = "n\n"
	h.run("machines", "delete", "mch_1")
	if q := h.stderr.String(); !strings.Contains(q, `"ci-runner" (mch_1)`) || !strings.Contains(q, "auth keys are revoked") {
		t.Fatalf("question = %q", q)
	}
}

func TestMachineKeys(t *testing.T) {
	h := ownerHarness(t)
	h.ok("machines", "keys", "list", "mch_1")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "akey_1" || l[0]["name"] != "nightly" || l[0]["expires_at"] != "2027-02-18T10:00:00Z" {
		t.Fatalf("keys = %v", l)
	}
	h.mustNotContain("oc_auth_")

	h.ok("machines", "keys", "create", "mch_1", "--name", "2027-q1")
	got := h.object()
	if got["key"] != authKeyCanary || got["id"] != "akey_new" || got["machine_id"] != "mch_1" || got["name"] != "2027-q1" ||
		got["expires_at"] != "2027-03-01T10:00:00Z" || got["api"] != h.api.srv.URL {
		t.Fatalf("created = %v", got)
	}
	if c := h.api.callsTo("POST /v2/machines/mch_1/auth-keys"); len(c) != 1 || c[0].Body["expiresInDays"] != 90.0 || c[0].Idempotency != "" {
		t.Fatalf("call = %+v", c)
	}
	h.ok("machines", "keys", "create", "mch_1", "--name", "x", "--fields", "key")
	if h.stdout.String() != `{"key":"`+authKeyCanary+`"}`+"\n" {
		t.Fatalf("fields = %s", h.stdout)
	}
	h.ok("machines", "keys", "create", "mch_1", "--name", "x", "--dry-run")
	h.mustNotContain(authKeyCanary)

	h.fails(exitcode.CodeValidation, exitcode.Error, "machines", "keys", "create", "mch_1", "--name", "x", "--for", "400d")
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "keys", "create", "mch_1")
	// The key is never an argument.
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "keys", "create", "mch_1", testVaultAuthKey, "--name", "x")
	h.mustNotContain(testVaultAuthKey)
}

// A taken name says what holds it: a machine's name is one among its
// vault's machines, an auth key's among its machine's.
func TestATakenNameSaysWhatHoldsIt(t *testing.T) {
	h := ownerHarness(t)
	taken := func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 409, "conflict", "The name is taken.", map[string]string{"issue": issueNameTaken})
	}
	h.api.on("PATCH /v2/machines/mch_2", taken)
	h.api.on("POST /v2/machines/mch_1/auth-keys", taken)
	if e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "machines", "update", "mch_2", "--name", "ci-runner"); e.Action != machineNameTaken {
		t.Fatalf("rename action = %q", e.Action)
	}
	if e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "machines", "keys", "create", "mch_1", "--name", "nightly"); e.Action != authKeyNameTaken {
		t.Fatalf("key action = %q", e.Action)
	}
}

func TestMachineKeysRevoke(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "machines", "keys", "revoke", "mch_1", "akey_1")
	h.ok("machines", "keys", "revoke", "mch_1", "akey_1", "--dry-run")
	if c := h.api.callsTo("DELETE /v2/machines/mch_1/auth-keys/akey_1"); len(c) != 0 {
		t.Fatalf("revoked without a yes: %+v", c)
	}
	h.ok("machines", "keys", "revoke", "mch_1", "akey_1", "--yes")
	if got := h.object(); got["id"] != "akey_1" || got["deleted"] != true {
		t.Fatalf("revoked = %v", got)
	}
	h.ok("machines", "keys", "revoke", "mch_1", "akey_1", "--end-sessions", "--yes")
	c := h.api.callsTo("DELETE /v2/machines/mch_1/auth-keys/akey_1")
	if len(c) != 2 || c[0].Query != "" || c[1].Query != "endSessions=true" {
		t.Fatalf("calls = %+v", c)
	}
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "machines", "keys", "revoke", "mch_1", "akey_none", "--yes")
	// The id, never the key.
	h.fails(exitcode.CodeUsage, exitcode.Error, "machines", "keys", "revoke", "mch_1")

	h.terminal().in = "n\n"
	h.run("machines", "keys", "revoke", "mch_1", "akey_1", "--end-sessions")
	if q := h.stderr.String(); !strings.Contains(q, `"nightly" (akey_1)`) || !strings.Contains(q, "sessions it started end") {
		t.Fatalf("question = %q", q)
	}
}

// forget drops the calls recorded so far.
func (f *fakeAPI) forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// An empty list says how its rows are made.
func TestAnEmptyListOfMachinesSaysHowOneIsMade(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.api.on("GET /v2/vaults/vlt_1/machines", func(w http.ResponseWriter, _ *http.Request) { page(w, []api.Machine{}) })
	h.ok("machines", "list", "--vault", "Team")
	if out := h.stdout.String(); !strings.Contains(out, "onecli machines create --vault <vault> --name <name>") {
		t.Errorf("a vault's machines: %s", out)
	}
}

// --for is the flag a session's life is given with. An auth key lasts
// whole days: minutes and hours are refused in words that say so, and a
// bare number is not a length.
func TestAnAuthKeysLifeIsWholeDays(t *testing.T) {
	for in, want := range map[string]int{"": defaultAuthKeyDays, "1d": 1, "30d": 30, "180d": 180, "365d": 365} {
		if got, err := parseKeyLife(in); err != nil || got != want {
			t.Errorf("parseKeyLife(%q) = %d, %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"30m", "12h", "24h", "90s"} {
		_, err := parseKeyLife(in)
		if err == nil || !strings.Contains(err.Error(), "whole days, not minutes or hours") {
			t.Errorf("parseKeyLife(%q): %v", in, err)
		}
	}
	for _, in := range []string{"0d", "366d", "30", "1.5d", "-1d", "d", "never", "1w"} {
		_, err := parseKeyLife(in)
		if err == nil || !strings.Contains(err.Error(), "from 1d to 365d") || strings.Contains(err.Error(), "not minutes or hours") {
			t.Errorf("parseKeyLife(%q): %v", in, err)
		}
	}
	// A session's --for keeps its own limit of 90 days.
	if _, err := parseLife("91d"); err == nil {
		t.Error("a session of 91 days was taken")
	}
}
