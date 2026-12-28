package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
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
	// One a device started names it, with the device's person.
	if got := string(mustJSON(t, l[1]["started_by"])); l[1]["id"] != "ses_4" ||
		got != `{"by":"ada-mbp","identity":{"deleted":false,"id":"dev_1","kind":"device","name":"ada-mbp","paused":false},"key_name":null,"mcp_app":null,"person":"ada@example.com","via":"identity"}` {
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

// A session a chat app started over MCP names the app, with the person
// who connected it.
func TestASessionAChatAppStartedNamesTheApp(t *testing.T) {
	h := ownerHarness(t)
	session := api.AgentSession{ID: "ses_5", Name: "Claude", VaultID: "vlt_1", Vault: &api.SessionVault{ID: "vlt_1", Name: "Team"},
		Status: "live", CreatedAt: "2026-12-02T08:00:00Z",
		StartedBy: &api.SessionStarter{Via: "mcp", Person: new("ada@example.com"), McpApp: &api.StarterMcpApp{ID: "claude", Name: "Claude"}}}
	h.api.on("GET /v2/agent-sessions", func(w http.ResponseWriter, _ *http.Request) { page(w, []api.AgentSession{session}) })
	h.api.on("GET /v2/agent-sessions/ses_5", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, session) })

	const want = `{"by":"ada@example.com from Claude","identity":null,"key_name":null,"mcp_app":{"id":"claude","name":"Claude"},"person":"ada@example.com","via":"mcp"}`
	h.ok("sessions", "list")
	if got := string(mustJSON(t, h.list()[0]["started_by"])); got != want {
		t.Fatalf("list: started_by = %s", got)
	}
	h.ok("sessions", "get", "ses_5")
	if got := string(mustJSON(t, h.object()["started_by"])); got != want {
		t.Fatalf("get: started_by = %s", got)
	}
	h.terminal().ok("sessions", "list")
	if !strings.Contains(h.stdout.String(), "ada@example.com from Claude") {
		t.Fatalf("the table:\n%s", h.stdout)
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
		"a person":   {&sessionStarterOut{Person: new("Ada")}, "Ada" + lost},
		"no person":  {&sessionStarterOut{Via: "key"}, "the person who started it" + lost},
		"no starter": {nil, "the person who started it" + lost},
		"a paused machine": {&sessionStarterOut{Via: "identity", Identity: &starterIdentityOut{Name: "ci-runner", Kind: "machine", Paused: true}},
			"ci-runner is paused. It works again when it is turned on."},
		"a device whose person lost the vault": {&sessionStarterOut{Via: "identity", Person: new("Ada"), Identity: &starterIdentityOut{Name: "ada-laptop", Kind: "device"}},
			"Ada" + lost},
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
	// A person reads the token once, with lines to paste that never hold it:
	// for a place with no onecli, one that reads it from the terminal into
	// the environment and the setup command, or the CLI's connect.
	t.Run("a person reads it once with what to do next", func(t *testing.T) {
		h := ownerHarness(t).terminal()
		h.ok("sessions", "create", "--vault", "Team", "--services", "all")
		out := h.stdout.String()
		for _, want := range []string{
			"Its token, shown only now:\n  " + sessionCanary + "\n",
			"run this there, then paste the token:\n  export " + sessionenv.APIHostVar + "=" + h.api.srv.URL +
				"; read -r " + sessionenv.TokenVar + " && export " + sessionenv.TokenVar + "\n" +
				"Then run this there once:\n  " + sessionenv.SetupCommand + "\n",
			"\n  " + sessionenv.APIHostVar + "=" + h.api.srv.URL + " onecli connect --token -",
			"Anyone who holds the token can use the session's services until it ends.",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("stdout lacks %q:\n%s", want, out)
			}
		}
		// The token itself, and in no line to paste: a shell's history keeps
		// what is pasted.
		if strings.Count(out, sessionCanary) != 1 || strings.Contains(h.stderr.String(), sessionCanary) {
			t.Fatalf("the token is not printed exactly once:\n%s", out)
		}
	})
	// An API address a shell could read as code (here a command
	// substitution) is said, never put in a line to paste and run.
	t.Run("an API address too odd for a shell gets no line to paste", func(t *testing.T) {
		out := startedSessionText(startedSessionOut{
			sessionOut: sessionOut{ID: "ses_new", Name: "box", VaultID: "vlt_1"},
			Token:      sessionCanary,
			API:        "https://api.example.test/$(id)",
		}, output.Style{})
		if strings.Contains(out, "export ") || strings.Contains(out, "onecli connect") ||
			strings.Contains(out, sessionenv.SetupCommand) {
			t.Fatalf("a line to paste names an odd API:\n%s", out)
		}
		if !strings.Contains(out, `to the API that issued it: "https://api.example.test/$(id)"`) ||
			strings.Count(out, sessionCanary) != 1 {
			t.Fatalf("the token and the API are not said plainly:\n%s", out)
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

func TestNamingServicesNeedsOnlyAUseKey(t *testing.T) {
	useOnly := map[string]bool{
		"GET /v2/vaults": true, "GET /v2/vaults/vlt_1/services": true, "POST /v2/agent-sessions": true,
		"GET /v1/gateway/ca": true,
		// Not the key's call: connect asks the new session, by its own
		// token, which model keys it holds (see giveAgentLogins).
		"GET /v2/agent-sessions/me/services": true,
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
// characters, no control or invisible character. A quote or a backslash is
// fine, and so are the characters just outside each range it refuses.
func TestSessionNameFollowsTheServersRule(t *testing.T) {
	for _, ok := range []string{`Dana's "release" bot`, `a\b`, "ボット", "🚀 bot", strings.Repeat("x", 64),
		"a\u00acb", "a\u00aeb", "a\u200ab", "a\u2010b", "a\u2027b", "a\u202fb", "a\u205fb", "a\u206ab", "a\ufff8b", "a\ufffcb"} {
		if err := checkSessionName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"   ", "a\tb", "a\nb", "a\x7fb", "a\u0085b", strings.Repeat("x", 65),
		"a\u00adb", "a\u061cb", "a\u180eb", "a\u200bb", "a\u200fb", "a\u2028b", "a\u202eb", "a\u2060b", "a\u2069b", "a\ufeffb", "a\ufff9b", "a\ufffbb"} {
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
		{"a session name with a control character", checkSessionName, "a\tb", "invalid name: at most 64 characters, and no control or invisible character"},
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

// With no --vault, sessions create takes the vault the way run, exec and
// connect do: named nearest first, else the only one the key reaches.
// It says which on stderr, and stdout stays one JSON value.
func TestSessionsCreatePicksTheVault(t *testing.T) {
	cases := []struct {
		name string
		// key and authKey are the sign-in. vaults are the ones it reaches,
		// env what ONECLI_VAULT names, project what .onecli.json does and
		// saved what 'onecli vaults use' saved.
		key, authKey        string
		vaults              []api.Vault
		env, project, saved string
		want, line          string
	}{
		{name: "the only vault", key: testKey, vaults: sessionVaults[:1], want: "vlt_1", line: "Using vault Team\n"},
		{name: "a machine's auth key", authKey: testAuthKey, vaults: sessionVaults[:1], want: "vlt_1", line: "Using vault Team\n"},
		{name: "the vault ONECLI_VAULT names", key: testKey, vaults: sessionVaults, env: "production", want: "vlt_2", line: "Using vault Production\n"},
		{name: "the vault .onecli.json names", key: testKey, vaults: sessionVaults, project: "Production", want: "vlt_2", line: "Using vault Production, named by .onecli.json in "},
		{name: "the saved default", key: testKey, vaults: sessionVaults, saved: "Production", want: "vlt_2", line: "Using vault Production\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, s := sessionHarness(t, tc.vaults)
			t.Setenv(vaultEnvVar, tc.env)
			if tc.saved != "" {
				h.ok("vaults", "use", tc.saved)
				h.stdout.Reset()
				h.stderr.Reset()
			}
			h.key, h.authKey = tc.key, tc.authKey
			if tc.project != "" {
				writeFile(t, projectFileName, `{"vault": "`+tc.project+`"}`)
			}
			h.ok("sessions", "create", "--services", "all")
			if res := h.object(); res["vault_id"] != tc.want || res["token"] != testRunToken {
				t.Fatalf("result = %v", res)
			}
			if !strings.Contains(h.stderr.String(), tc.line) || strings.Contains(h.stdout.String(), "Using vault") {
				t.Fatalf("stdout = %q, stderr = %q", h.stdout, h.stderr)
			}
			if s.count() != 1 || s.starters[0] != tc.key+tc.authKey || s.started[0]["vaultId"] != tc.want {
				t.Fatalf("%d sessions started, by %q: %v", s.count(), s.starters, s.started)
			}
		})
	}
}

// Several vaults and none named: nobody at a terminal gets them listed
// and nothing starts, not even a dry run's plan.
func TestSessionsCreateWithSeveralVaultsAndNobodyToPick(t *testing.T) {
	for _, dry := range []bool{false, true} {
		h, s := sessionHarness(t, sessionVaults)
		args := []string{"sessions", "create", "--services", "all"}
		if dry {
			args = append(args, "--dry-run")
		}
		e := h.fails(exitcode.CodeConflict, exitcode.Conflict, args...)
		if !strings.Contains(e.Error, "Team (vlt_1)") || !strings.Contains(e.Error, "Production (vlt_2)") ||
			!strings.Contains(e.Action, "--vault <vault>") {
			t.Fatalf("error %q, action %q", e.Error, e.Action)
		}
		if n := len(h.api.writes()); n != 0 || s.count() != 0 {
			t.Fatalf("%d writes, %d sessions started", n, s.count())
		}
	}
}

// A person at a terminal picks one of several vaults.
func TestSessionsCreateLetsAPersonPickTheVault(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.terminal()
	h.in = "2\n"
	h.ok("sessions", "create", "--services", "all")
	if !strings.Contains(h.stderr.String(), "Pick one for this run") || !strings.Contains(h.stderr.String(), "Using vault Production") {
		t.Fatalf("stderr = %q", h.stderr)
	}
	if s.count() != 1 || s.started[0]["vaultId"] != "vlt_2" {
		t.Fatalf("started = %v", s.started)
	}
}
