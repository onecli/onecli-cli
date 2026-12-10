package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

func TestSessionsListAndGet(t *testing.T) {
	h := ownerHarness(t)
	// Live sessions unless --status says otherwise.
	h.ok("sessions", "list")
	l := h.list()
	if len(l) != 2 || l[0]["id"] != "ses_1" || l[0]["vault_name"] != "Team" || l[0]["status"] != "live" ||
		l[0]["service_count"] != 1.0 || l[0]["started_by"].(map[string]any)["key_name"] != "CLI" ||
		l[0]["started_by"].(map[string]any)["by"] != "ada@example.com" {
		t.Fatalf("sessions = %v", l)
	}
	// One an identity started names it, with the computer's person.
	if got := string(mustJSON(t, l[1]["started_by"])); l[1]["id"] != "ses_4" ||
		got != `{"by":"ada-mbp","identity":{"deleted":false,"id":"idn_2","kind":"computer","name":"ada-mbp","paused":false},"key_name":null,"person":"ada@example.com","via":"identity"}` {
		t.Fatalf("started_by = %s", got)
	}
	if q := h.api.callsTo("GET /v2/agent-sessions")[0].Query; !strings.Contains(q, "status=live") || strings.Contains(q, "vault=") {
		t.Fatalf("query = %s", q)
	}
	h.ok("sessions", "list", "--vault", "Production", "--status", "ended")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "ses_2" || l[0]["ended_at"] == nil {
		t.Fatalf("ended = %v", l)
	}
	if q := h.api.callsTo("GET /v2/agent-sessions")[1].Query; !strings.Contains(q, "vault=vlt_2") || !strings.Contains(q, "status=ended") {
		t.Fatalf("query = %s", q)
	}
	h.ok("sessions", "list", "--status", "all")
	if q := h.api.callsTo("GET /v2/agent-sessions")[2].Query; strings.Contains(q, "status") || len(h.list()) != 3 {
		t.Fatalf("all: query %q, %s", q, h.stdout)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "list", "--status", "dead")
	// --service goes to the server as given, beside the other filters.
	h.ok("sessions", "list", "--service", "svc_1", "--vault", "Production")
	calls := h.api.callsTo("GET /v2/agent-sessions")
	if q := calls[len(calls)-1].Query; !strings.Contains(q, "service=svc_1") || !strings.Contains(q, "vault=vlt_2") || !strings.Contains(q, "status=live") {
		t.Fatalf("query = %s", q)
	}
	for _, bad := range []string{"", "a/b", "a b"} {
		h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "list", "--service", bad)
	}

	h.ok("sessions", "get", "ses_1")
	got := h.object()
	services, _ := got["services"].([]any)
	if got["name"] != "laptop" || len(services) != 1 || services[0].(map[string]any)["id"] != "svc_1" {
		t.Fatalf("get = %v", got)
	}
	if _, has := got["token"]; has {
		t.Fatal("a read shows a token")
	}
	h.terminal().ok("sessions", "list", "--status", "all")
	for _, want := range []string{"laptop", "ses_1", "Team", "live", "ended"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Fatalf("the table lacks %q:\n%s", want, h.stdout)
		}
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "get", "../x")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "sessions", "get", "ses_9")
}

// paused is the fourth status: not over, and its token does not work now.
// It is listed with the live ones and printed as it is, and a person
// reading one session gets the sentence that says why.
func TestAPausedSessionIsListedAndSaysWhy(t *testing.T) {
	h := ownerHarness(t)
	paused := map[string]any{"id": "ses_3", "name": "ci bot", "vaultId": "vlt_1", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
		"status": "paused", "createdAt": "2026-11-08T10:00:00Z", "serviceCount": 0,
		"startedBy": map[string]any{"via": "key", "person": "Grace Hopper", "keyName": "CI"}}
	h.api.on("GET /v2/agent-sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("status") != "live" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		writeJSON(w, 200, map[string]any{"data": []any{paused}, "nextCursor": nil})
	})
	h.api.on("GET /v2/agent-sessions/ses_3", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, paused) })

	h.ok("sessions", "list")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "ses_3" || l[0]["status"] != "paused" {
		t.Fatalf("list = %v", l)
	}
	h.ok("sessions", "get", "ses_3")
	if got := h.object(); got["status"] != "paused" {
		t.Fatalf("get = %v", got)
	}
	h.terminal().ok("sessions", "list")
	if !strings.Contains(h.stdout.String(), "paused") {
		t.Fatalf("the table:\n%s", h.stdout)
	}
	h.ok("sessions", "get", "ses_3")
	if want := "Paused: Grace Hopper can no longer use this vault. It works again when they can."; !strings.Contains(h.stdout.String(), want) {
		t.Fatalf("the detail lacks %q:\n%s", want, h.stdout)
	}
}

// The session's own answer gives one reason for every starter. A person
// who lists sessions reads the real one from the starter.
func TestPausedWordsSayWhy(t *testing.T) {
	const lost = " can no longer use this vault. It works again when they can."
	for name, tt := range map[string]struct {
		by   *sessionStarterOut
		want string
	}{
		"a person":   {&sessionStarterOut{Person: new("Grace Hopper")}, "Grace Hopper" + lost},
		"no person":  {&sessionStarterOut{Via: "key"}, "the person who started it" + lost},
		"no starter": {nil, "the person who started it" + lost},
		"a paused identity": {&sessionStarterOut{Via: "identity", Person: new("Grace Hopper"), Identity: &starterIdentityOut{Name: "ci-runner", Paused: true}},
			"the identity ci-runner is paused. It works again when the identity is turned on."},
		"a computer whose person lost the vault": {&sessionStarterOut{Via: "identity", Person: new("Grace Hopper"), Identity: &starterIdentityOut{Name: "grace-laptop"}},
			"Grace Hopper" + lost},
	} {
		t.Run(name, func(t *testing.T) {
			if got := pausedWords(tt.by); got != tt.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

// create prints the session's token once, and sends what was picked: the
// services by id, the end in seconds.
func TestSessionsCreatePrintsTheTokenOnce(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want map[string]any
	}{
		{"all services", []string{"--services", "all"}, map[string]any{"services": "all"}},
		{"by app, name and id, each once", []string{"--services", "github,Stripe,svc_1", "--for", "12h", "--name", "Release bot", "--kind", "codex", "--provider", "e2b"},
			map[string]any{"services": []any{"svc_1", "svc_2"}, "expiresIn": 43200.0, "name": "Release bot", "kind": "codex", "provider": "e2b"}},
		{"until ended", []string{"--services", "api.stripe.com", "--no-expiry"}, map[string]any{"services": []any{"svc_2"}, "noExpiry": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.ok(append([]string{"sessions", "create", "--vault", "Team"}, tc.args...)...)
			got := h.object()
			if got["token"] != sessionCanary || got["id"] != "ses_new" || got["gateway"] != "http://gw.example.com:10255" ||
				got["api"] != h.api.srv.URL {
				t.Fatalf("created = %v", got)
			}
			if strings.Count(h.stdout.String(), sessionCanary) != 1 || strings.Contains(h.stderr.String(), sessionCanary) {
				t.Fatal("the token is not printed exactly once, on stdout")
			}
			calls := h.api.callsTo("POST /v2/agent-sessions")
			if len(calls) != 1 || calls[0].Idempotency != "" || calls[0].Body["vaultId"] != "vlt_1" {
				t.Fatalf("calls = %+v", calls)
			}
			for _, k := range []string{"services", "expiresIn", "noExpiry", "name", "kind", "provider"} {
				if got, want := mustJSON(t, calls[0].Body[k]), mustJSON(t, tc.want[k]); string(got) != string(want) {
					t.Errorf("%s = %s, want %s", k, got, want)
				}
			}
		})
	}
	// A person reads the token once with the next steps: the CLI's connect,
	// the variables, and the setup command for a place with no onecli.
	t.Run("a person reads it once with what to do next", func(t *testing.T) {
		h := ownerHarness(t).terminal()
		h.ok("sessions", "create", "--vault", "Team", "--services", "all")
		out := h.stdout.String()
		for _, want := range []string{
			"onecli connect --token -",
			sessionenv.TokenVar + "=<token>",
			"With no onecli there, set both in its environment, then run this there once:",
			sessionenv.SetupCommand,
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("stdout lacks %q:\n%s", want, out)
			}
		}
		if strings.Count(out, sessionCanary) != 1 {
			t.Fatalf("the token is not printed exactly once:\n%s", out)
		}
	})
	t.Run("only the token, for a script", func(t *testing.T) {
		h := ownerHarness(t)
		h.ok("sessions", "create", "--vault", "Team", "--services", "all", "--fields", "token")
		if got := strings.TrimSpace(h.stdout.String()); got != `{"token":"`+sessionCanary+`"}` {
			t.Fatalf("fields = %s", got)
		}
	})
}

func TestSessionsCreateRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
		exit int
	}{
		{"no services", []string{"--vault", "Team"}, exitcode.CodeUsage, exitcode.Error},
		{"no vault", []string{"--services", "all"}, exitcode.CodeUsage, exitcode.Error},
		{"empty services", []string{"--vault", "Team", "--services", ""}, exitcode.CodeValidation, exitcode.Error},
		{"a service the vault lacks", []string{"--vault", "Team", "--services", "gmail"}, exitcode.CodeNotFound, exitcode.NotFound},
		{"a word two services share", []string{"--vault", "Production", "--services", "gmail"}, exitcode.CodeConflict, exitcode.Conflict},
		{"too short", []string{"--vault", "Team", "--services", "all", "--for", "1m"}, exitcode.CodeValidation, exitcode.Error},
		{"too long", []string{"--vault", "Team", "--services", "all", "--for", "91d"}, exitcode.CodeValidation, exitcode.Error},
		{"both ends", []string{"--vault", "Team", "--services", "all", "--for", "1h", "--no-expiry"}, exitcode.CodeUsage, exitcode.Error},
		{"a name too long", []string{"--vault", "Team", "--services", "all", "--name", strings.Repeat("x", 65)}, exitcode.CodeValidation, exitcode.Error},
		{"a vault that is not there", []string{"--vault", "Nope", "--services", "all"}, exitcode.CodeNotFound, exitcode.NotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			e := h.fails(tc.code, tc.exit, append([]string{"sessions", "create"}, tc.args...)...)
			if tc.code == exitcode.CodeConflict && (!strings.Contains(e.Error, "svc_3") || !strings.Contains(e.Error, "svc_4")) {
				t.Fatalf("the services that share the word are not listed: %+v", e)
			}
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes before the refusal", n)
			}
		})
	}
	t.Run("a dry run starts nothing and shows the body", func(t *testing.T) {
		h := ownerHarness(t)
		h.ok("sessions", "create", "--vault", "Team", "--services", "github", "--for", "7d", "--dry-run")
		body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
		if string(mustJSON(t, body["services"])) != `["svc_1"]` || body["expiresIn"] != 604800.0 || body["vaultId"] != "vlt_1" {
			t.Fatalf("dry run = %s", h.stdout)
		}
		if n := len(h.api.writes()); n != 0 {
			t.Fatalf("a dry run made %d writes", n)
		}
	})
}

func TestSessionsRenameAndExtend(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "rename", "ses_1", "--name", "work laptop")
	if h.object()["name"] != "work laptop" {
		t.Fatalf("rename = %s", h.stdout)
	}
	h.ok("sessions", "extend", "ses_1", "--for", "7d")
	h.ok("sessions", "extend", "ses_1", "--no-expiry")
	if h.object()["expires_at"] != nil {
		t.Fatalf("extend = %s", h.stdout)
	}
	c := h.api.callsTo("PATCH /v2/agent-sessions/ses_1")
	if len(c) != 3 || c[0].Raw != `{"name":"work laptop"}` || c[1].Raw != `{"expiresIn":604800}` || c[2].Raw != `{"noExpiry":true}` {
		t.Fatalf("changes = %+v", c)
	}
	h.ok("sessions", "extend", "ses_1", "--for", "1h", "--dry-run")
	if len(h.api.callsTo("PATCH /v2/agent-sessions/ses_1")) != 3 {
		t.Fatal("the dry run extended the session")
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "sessions", "extend", "ses_1")
	h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "extend", "ses_1", "--for", "soon")
	h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "rename", "ses_1", "--name", "")
	h.fails(exitcode.CodeUsage, exitcode.Error, "sessions", "rename", "ses_1")
	// An ended session never comes back.
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "extend", "ses_2", "--for", "1h")
	if !strings.Contains(e.Action, "onecli sessions create") {
		t.Fatalf("action = %q", e.Action)
	}
}

func TestSessionsAddAndRemoveAService(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "services", "add", "ses_1", "Stripe")
	if got := h.object(); got["session_id"] != "ses_1" || got["service_id"] != "svc_2" || got["added"] != true {
		t.Fatalf("add = %v", got)
	}
	h.ok("sessions", "services", "remove", "ses_1", "github")
	if got := h.object(); got["service_id"] != "svc_1" || got["removed"] != true {
		t.Fatalf("remove = %v", got)
	}
	if len(h.api.callsTo("PUT /v2/agent-sessions/ses_1/services/svc_2")) != 1 ||
		len(h.api.callsTo("DELETE /v2/agent-sessions/ses_1/services/svc_1")) != 1 {
		t.Fatalf("calls = %+v", h.api.writes())
	}
	h.ok("sessions", "services", "add", "ses_1", "svc_2", "--dry-run")
	if len(h.api.writes()) != 2 {
		t.Fatal("the dry run changed the session")
	}
	// Only a service of the session's own vault.
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "sessions", "services", "add", "ses_1", "svc_3")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "sessions", "services", "add", "ses_9", "github")
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "services", "add", "ses_2", "Gmail work")
	h.fails(exitcode.CodeUsage, exitcode.Error, "sessions", "services", "add", "ses_1")
}

func TestRequestsListAllowAndDeny(t *testing.T) {
	h := ownerHarness(t)
	h.ok("requests", "list")
	l := h.list()
	if len(l) != 3 || l[0]["asks"] != "Stripe" || l[1]["asks"] != "2 hours more" || l[2]["asks"] != "gmail (not in the vault)" {
		t.Fatalf("requests = %v", l)
	}
	h.ok("requests", "list", "--vault", "Production")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "req_3" {
		t.Fatalf("requests = %v", l)
	}
	if q := h.api.callsTo("GET /v2/access-requests")[1].Query; !strings.Contains(q, "vault=vlt_2") {
		t.Fatalf("query = %s", q)
	}
	// Only the waiting ones are asked for: with no status the server
	// lists answered requests too.
	for _, c := range h.api.callsTo("GET /v2/access-requests") {
		if !strings.Contains(c.Query, "status=pending") {
			t.Fatalf("query = %s, want status=pending", c.Query)
		}
	}

	h.ok("requests", "allow", "req_1")
	if got := h.object(); got["status"] != "allowed" || got["decided_at"] == nil {
		t.Fatalf("allow = %v", got)
	}
	h.ok("requests", "deny", "req_2")
	if h.object()["status"] != "denied" {
		t.Fatalf("deny = %s", h.stdout)
	}
	// The service that answers a request for an app the vault lacked.
	h.ok("requests", "allow", "req_3", "--service", "Gmail work")
	if got := h.object(); got["service"].(map[string]any)["id"] != "svc_3" {
		t.Fatalf("allow with a service = %v", got)
	}
	want := map[string]string{"req_1": `{"decision":"allow"}`, "req_2": `{"decision":"deny"}`, "req_3": `{"decision":"allow","serviceId":"svc_3"}`}
	for id, raw := range want {
		c := h.api.callsTo("PATCH /v2/access-requests/" + id)
		if len(c) != 1 || c[0].Raw != raw || c[0].Auth != "Bearer "+testKey {
			t.Fatalf("%s: %+v", id, c)
		}
	}
	h.terminal().ok("requests", "allow", "req_1")
	if !strings.Contains(h.stdout.String(), `✓ Allowed request req_1 of session "laptop": Stripe`) {
		t.Fatalf("stdout = %s", h.stdout)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false

	before := len(h.api.writes())
	h.ok("requests", "allow", "req_1", "--dry-run")
	// A word two services share is never a guess.
	h.fails(exitcode.CodeConflict, exitcode.Conflict, "requests", "allow", "req_3", "--service", "gmail")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "requests", "allow", "req_9")
	h.fails(exitcode.CodeValidation, exitcode.Error, "requests", "deny", "../x")
	// A request is answered once: the second answer is a 409, with what
	// may have happened.
	h.api.on("PATCH /v2/access-requests/req_2", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 409, "conflict", "This request was already answered.")
	})
	if e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "requests", "allow", "req_2"); !strings.Contains(e.Action, "onecli requests list") {
		t.Fatalf("action = %q", e.Action)
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "requests", "deny", "req_1", "--service", "github")
	if n := len(h.api.writes()); n != before+2 { // the req_9 and the second req_2 tries reached the server
		t.Fatalf("%d writes, want %d", n, before+2)
	}
}

// Reading and answering what waits on a person asks a key for approve.
// The key onecli login stores has none: each command says what to do.
func TestRequestsNeedAKeyThatMayApprove(t *testing.T) {
	refuse := func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "This key cannot answer for a person.")
	}
	for _, args := range [][]string{
		{"requests", "list"},
		{"requests", "allow", "req_1"},
		{"requests", "deny", "req_1"},
		{"requests", "allow", "req_3", "--service", "Gmail work"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("GET /v2/access-requests", refuse)
			h.api.on("GET /v2/access-requests/req_3", refuse)
			h.api.on("PATCH /v2/access-requests/req_1", refuse)
			e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, args...)
			if !strings.Contains(e.Action, "approve permission") || !strings.Contains(e.Action, "dashboard") {
				t.Fatalf("action = %q", e.Action)
			}
		})
	}
}

// A key that can only use vaults (onecli login --use-only) may read a
// vault's services, so naming services by name, app or host needs nothing
// more: no read of one service's page, which asks for manage.
func TestNamingServicesNeedsOnlyAUseKey(t *testing.T) {
	useOnly := map[string]bool{
		"GET /v2/vaults": true, "GET /v2/vaults/vlt_1/services": true, "POST /v2/agent-sessions": true,
		"GET /v1/gateway/ca": true,
	}
	for name, args := range map[string][]string{
		"sessions create": {"sessions", "create", "--vault", "Team", "--services", "github,api.stripe.com"},
		"connect":         {"connect", "--vault", "Team", "--services", "GitHub,Stripe", "--no-profile"},
	} {
		t.Run(name, func(t *testing.T) {
			h := ownerHarness(t)
			h.ok(args...)
			for _, c := range h.api.allCalls() {
				if !useOnly[c.Method+" "+c.Path] {
					t.Errorf("called %s %s, which a use key may not", c.Method, c.Path)
				}
			}
			if c := h.api.callsTo("POST /v2/agent-sessions"); string(mustJSON(t, c[0].Body["services"])) != `["svc_1","svc_2"]` {
				t.Fatalf("services = %v", c[0].Body["services"])
			}
		})
	}
	t.Run("run", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		h.api.on("GET /v2/vaults/vlt_1/services", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
			page(w, fixServices[:2])
		}))
		c := &runOptions{f: h.factory(), Services: []string{"github", "Stripe"}}
		src, err := c.runSource(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := src.Session(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, c := range h.api.allCalls() {
			if !useOnly[c.Method+" "+c.Path] {
				t.Errorf("called %s %s, which a use key may not", c.Method, c.Path)
			}
		}
		if string(mustJSON(t, s.started[0]["services"])) != `["svc_1","svc_2"]` {
			t.Fatalf("services = %v", s.started[0]["services"])
		}
	})
}

// A service is named by its id, else its exact name, else an app or a
// host only one service has. Never a guess.
func TestPickService(t *testing.T) {
	services := append([]api.Service{}, fixServices...)
	// A service whose name is another's app: the name wins.
	services = append(services, api.Service{ID: "svc_5", Name: "github", Kind: "api_key", Hosts: []string{"ghe.example.com"}})
	for ref, want := range map[string]string{
		"svc_2":           "svc_2",
		"Stripe":          "svc_2",
		"api.stripe.com":  "svc_2",
		"Gmail home":      "svc_4",
		"github":          "svc_5",
		"api.github.com":  "svc_1",
		"ghe.example.com": "svc_5",
	} {
		got, err := pickService(services, ref)
		if err != nil || got.ID != want {
			t.Errorf("%q: got %q, %v; want %s", ref, got.ID, err, want)
		}
	}
	for ref, code := range map[string]string{
		"gmail":                exitcode.CodeConflict,
		"gmail.googleapis.com": exitcode.CodeConflict,
		"stripe":               exitcode.CodeNotFound,
		"svc_9":                exitcode.CodeNotFound,
	} {
		_, err := pickService(services, ref)
		ce, ok := err.(*cliError)
		if !ok || ce.code != code {
			t.Errorf("%q: err = %v, want %s", ref, err, code)
		}
	}
}

// A session's name follows the server's rule and no stricter one: 1 to 64
// characters, no control character. A quote or a backslash is fine.
func TestSessionNameFollowsTheServersRule(t *testing.T) {
	for _, ok := range []string{`Dana's "release" bot`, `a\b`, "ボット", strings.Repeat("x", 64)} {
		if err := checkSessionName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"   ", "a\tb", "a\nb", "a\x7fb", "a\u0085b", strings.Repeat("x", 65)} {
		if err := checkSessionName(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	h := ownerHarness(t)
	h.ok("sessions", "create", "--vault", "Team", "--services", "all", "--name", `Dana's "release" bot`)
	if c := h.api.callsTo("POST /v2/agent-sessions"); c[0].Body["name"] != `Dana's "release" bot` {
		t.Fatalf("name sent = %v", c[0].Body["name"])
	}
}

func TestParseLife(t *testing.T) {
	for in, want := range map[string]int{"5m": 300, "12h": 43200, "7d": 604800, "90d": 7776000, "300s": 300} {
		if d, err := parseLife(in); err != nil || int(d.Seconds()) != want {
			t.Errorf("%q: %v, %v", in, d, err)
		}
	}
	for seconds, want := range map[int]string{7200: "2 hours", 3600: "1 hour", 5400: "90 minutes", 604800: "7 days", 45: "45 seconds"} {
		if got := plainLength(seconds); got != want {
			t.Errorf("plainLength(%d) = %q, want %q", seconds, got, want)
		}
	}
	for _, in := range []string{"", "4m", "91d", "0d", "-1d", "1.5d", "soon", "2160h1s", "7 d"} {
		if _, err := parseLife(in); err == nil {
			t.Errorf("%q taken", in)
		}
	}
}

// Each name check says its own limit: 64 characters for a session's
// name, 255 for a vault's or a service's.
func TestNameChecksSayTheirOwnLimit(t *testing.T) {
	cases := []struct {
		what  string
		check func(string) error
		name  string
		want  string
	}{
		{"a session name with a control character", checkSessionName, "a\tb", "invalid name: at most 64 characters, and no control character"},
		{"a session name too long", checkSessionName, strings.Repeat("a", 65), "invalid name: at most 64 characters"},
		{"a vault or service name with a control character", checkName, "a\tb", "invalid name: use 1 to 255 characters, and no control character"},
		{"a vault or service name too long", checkName, strings.Repeat("a", 256), "invalid name: use 1 to 255 characters"},
		{"an empty vault or service name", checkName, "", "invalid name: use 1 to 255 characters"},
	}
	for _, tc := range cases {
		err := tc.check(tc.name)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: %v, want %q", tc.what, err, tc.want)
		}
	}
}

// --identity keeps the sessions one identity started.
func TestSessionsListByIdentity(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "list", "--identity", "idn_1")
	if c := h.api.callsTo("GET /v2/agent-sessions"); len(c) != 1 || !strings.Contains(c[0].Query, "identity=idn_1") {
		t.Fatalf("calls = %+v", c)
	}
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "sessions", "list", "--identity", "not an id")
	if !strings.Contains(e.Error, "--identity") {
		t.Fatalf("error = %q", e.Error)
	}
}
