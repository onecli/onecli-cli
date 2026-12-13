package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// A paired password manager is given by its id, its name or its provider,
// and only when named: the body's sourceIds, never part of "all".
func TestSessionsCreateGivesTheSourcesNamed(t *testing.T) {
	cases := []struct {
		name, sources string
		want          string
	}{
		{"none named, none sent", "", "null"},
		{"by id", "src_1", `["src_1"]`},
		{"by name and by provider, each once", "Team passwords,bitwarden,src_1", `["src_1"]`},
		{"by provider", "bitwarden", `["src_1"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			args := []string{"sessions", "create", "--vault", "Team", "--services", "all"}
			if tc.sources != "" {
				args = append(args, "--sources", tc.sources)
			}
			h.ok(args...)
			calls := h.api.callsTo("POST /v2/agent-sessions")
			if len(calls) != 1 || calls[0].Body["services"] != "all" {
				t.Fatalf("calls = %+v", calls)
			}
			if got := string(mustJSON(t, calls[0].Body["sourceIds"])); got != tc.want {
				t.Fatalf("sourceIds = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSourcesThatNameNoneOrTwoAreRefused(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "sessions", "create", "--vault", "Team", "--services", "all", "--sources", "keepass")
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "create", "--vault", "Production", "--services", "all", "--sources", "bitwarden")
	if !strings.Contains(e.Error, "src_3") || !strings.Contains(e.Error, "src_4") {
		t.Fatalf("the two that match are not listed: %+v", e)
	}
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes after a refusal", n)
	}
}

// connect takes the same flag when it starts a session with a sign-in.
func TestConnectVaultGivesTheSourcesNamed(t *testing.T) {
	h := ownerHarness(t)
	h.ok("connect", "--vault", "Team", "--sources", "bitwarden", "--no-profile")
	calls := h.api.callsTo("POST /v2/agent-sessions")
	if len(calls) != 1 || string(mustJSON(t, calls[0].Body["sourceIds"])) != `["src_1"]` {
		t.Fatalf("calls = %+v", calls)
	}
	h = ownerHarness(t)
	h.key = ""
	h.fails(exitcode.CodeValidation, exitcode.Error, "connect", "--sources", "bitwarden")
}

// A run's own session gets the sources, says so in its first lines, and
// its forwarder starts the next session with the same ones.
func TestRunGivesItsSessionTheSourcesNamed(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	h.api.on("GET /v2/vaults/vlt_1/sources", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		page(w, fixSources["vlt_1"])
	}))
	c := &runOptions{f: h.factory(), Sources: []string{"bitwarden"}, Args: []string{"claude"}}
	src, err := c.runSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := string(mustJSON(t, s.started[0]["sourceIds"])); got != `["src_1"]` {
		t.Fatalf("sourceIds = %s", got)
	}
	if s.started[0]["services"] != "all" {
		t.Fatalf("a source alone must not narrow the services: %v", s.started[0])
	}
	if len(src.sourceRows) != 1 || sourceLabel(src.sourceRows[0]) != "Team passwords" {
		t.Fatalf("rows = %+v", src.sourceRows)
	}
}

// sessions services add and remove take a password manager too: services
// first, then sources, and a word that names one of each is refused.
func TestSessionsAddAndRemoveASource(t *testing.T) {
	for _, verb := range []string{"add", "remove"} {
		method := map[string]string{"add": "PUT", "remove": "DELETE"}[verb]
		h := ownerHarness(t)
		h.ok("sessions", "services", verb, "ses_1", "bitwarden")
		got := h.object()
		if got["service_id"] != "src_1" || got["source"] != true {
			t.Fatalf("%s: %v", verb, got)
		}
		if n := len(h.api.callsTo(method + " /v2/agent-sessions/ses_1/services/src_1")); n != 1 {
			t.Fatalf("%s: %d calls", verb, n)
		}
		h = ownerHarness(t)
		h.ok("sessions", "services", verb, "ses_1", "github")
		if got := h.object(); got["service_id"] != "svc_1" || got["source"] != false {
			t.Fatalf("%s: %v", verb, got)
		}
	}
}

func TestAWordThatNamesAServiceAndASourceIsRefused(t *testing.T) {
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "services", "add", "ses_2", "Gmail work")
	if !strings.Contains(e.Error, "svc_3") || !strings.Contains(e.Error, "src_3") || !strings.Contains(e.Action, "id") {
		t.Fatalf("both ids must be shown: %+v", e)
	}
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes after a refusal", n)
	}
}

// vaults get lists the password managers, with the id a flag takes.
func TestVaultsGetListsItsSources(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "get", "Team")
	got := h.object()
	if string(mustJSON(t, got["sources"])) != `[{"id":"src_1","name":"Team passwords","provider":"bitwarden","sessions_can_list":true,"status":"paired"},{"id":"src_2","name":null,"provider":"onepassword","sessions_can_list":false,"status":"paired"}]` {
		t.Fatalf("sources = %s", mustJSON(t, got["sources"]))
	}
	h = ownerHarness(t)
	h.ok("vaults", "get", "vlt_3")
	if got := h.object(); string(mustJSON(t, got["sources"])) != `[]` {
		t.Fatalf("a vault with none must say []: %v", got)
	}
}

// The API lists a session's password managers among its services, with
// the kind source. A person reads them apart, and the JSON keeps them as
// the API gave them.
func TestASessionsSourcesAreShownApartFromItsServices(t *testing.T) {
	row := sessionOut{Services: []sessionServiceOut{
		{ID: "svc_1", Kind: "app", Name: "GitHub", App: new("github")},
		{ID: "src_1", Kind: "source", Name: "Team passwords", App: new("bitwarden")},
	}}
	want := "Services\n  GitHub (svc_1, app)\n\nPassword managers\n  Team passwords (src_1, bitwarden)\n"
	if got := sessionServicesFooter(row, output.Style{}); got != want {
		t.Fatalf("footer =\n%s\nwant\n%s", got, want)
	}
	// With a password manager alone, it still can use no service.
	row.Services = row.Services[1:]
	got := sessionServicesFooter(row, output.Style{})
	if !strings.Contains(got, "It can use no service") || !strings.Contains(got, "Password managers\n  Team passwords") {
		t.Fatalf("footer =\n%s", got)
	}

	h := ownerHarness(t)
	h.api.on("GET /v2/agent-sessions/ses_1", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		s := fixSessions[0]
		s.Services = append([]api.SessionService{}, s.Services...)
		s.Services = append(s.Services, api.SessionService{ID: "src_1", Kind: "source", Name: "Team passwords", App: new("bitwarden")})
		writeJSON(w, 200, s)
	}))
	h.ok("sessions", "get", "ses_1")
	if got := string(mustJSON(t, h.object()["services"])); !strings.Contains(got, `{"app":"bitwarden","id":"src_1","kind":"source","name":"Team passwords"}`) {
		t.Fatalf("services = %s", got)
	}
}

// The run's forwarder is handed the password managers with the other
// choices, and a session it starts in place of the run's gets them too.
func TestTheRunsForwarderKeepsTheSources(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	h.api.on("GET /v2/vaults/vlt_1/sources", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		page(w, fixSources["vlt_1"])
	}))
	c := &runOptions{f: h.factory(), Sources: []string{"bitwarden"}, Args: []string{"claude"}}
	src, err := c.runSource(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// What the helper is handed, through the pipe's JSON.
	data, err := json.Marshal(sessionForwarderSettings(src, sess, "pw", "SECRET"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := readForwarderSettings(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	fwd, _, _, err := sessionForwarder(h.factory(), settings)
	if err != nil {
		t.Fatal(err)
	}
	// The run's session is over: the forwarder starts the next one.
	fwd.cur.ExpiresAt = time.Now().Add(-time.Minute)
	if _, err := fwd.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s.count() != 2 {
		t.Fatalf("%d sessions started, want the run's and the one after it", s.count())
	}
	if got := string(mustJSON(t, s.started[1]["sourceIds"])); got != `["src_1"]` {
		t.Fatalf("the session started again has sourceIds %s: it lost its password manager", got)
	}
}

// A run says which password managers its session was given, after the
// vault, on stderr.
func TestRunSaysThePasswordManagersOfItsSession(t *testing.T) {
	h := ownerHarness(t)
	c := &runOptions{f: h.factory()}
	c.sayRunSession(&sessionSource{sourceRows: fixSources["vlt_1"][:1]}, sessionstore.Session{VaultName: "Team"})
	if got, want := h.stderr.String(), "Using vault Team\nWith the password manager Team passwords (src_1)\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

// --sources picks what a NEW session gets: over a session held here it is
// refused, as --services is, before any call.
func TestRunSourcesOverAHeldSessionIsRefused(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "run", "--sources", "bitwarden", "--", "sh")
	if !strings.Contains(e.Error, "--sources") {
		t.Fatalf("error = %+v", e)
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls before the refusal", n)
	}
}

// A dry run of run names the password managers as they were typed.
func TestRunDryRunShowsTheSources(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.api.on("GET /v2/vaults/vlt_2/sources", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		page(w, fixSources["vlt_2"])
	}))
	payload := runDryRun(t, h, "--vault", "Production", "--sources", "Gmail work,src_4", "sh")
	if got := string(mustJSON(t, payload["sources"])); got != `["Gmail work","src_4"]` {
		t.Fatalf("sources = %s", got)
	}
	// One the vault lacks stops even a dry run.
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "run", "--dry-run", "--vault", "Production", "--sources", "keepass", "--", "sh")
	if _, has := runDryRun(t, h, "--vault", "Production", "sh")["sources"]; has {
		t.Fatal("a dry run with no --sources names sources")
	}
	if s.count() != 0 {
		t.Fatal("a dry run started a session")
	}
}

// sessions create and connect --vault say which password managers the
// session got, from the API's answer.
func TestStartingASessionSaysItsPasswordManagers(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "create", "--vault", "Team", "--services", "github", "--sources", "bitwarden")
	got := h.object()
	if s := string(mustJSON(t, got["services"])); !strings.Contains(s, `"id":"src_1","kind":"source"`) || got["service_count"] != 2.0 {
		t.Fatalf("created = %v", got)
	}
	out := startedSessionOut{sessionOut: sessionOut{Name: "x", ID: "ses_new", VaultID: "vlt_1", ServiceCount: 1, Services: []sessionServiceOut{
		{ID: "svc_1", Kind: "app", Name: "GitHub"}, {ID: "src_1", Kind: "source", Name: "Team passwords", App: new("bitwarden")}}}}
	if line := sourcesLine(sessionSources(out.Services)); line != "It can read from 1 password manager: Team passwords (src_1)" {
		t.Fatalf("line = %q", line)
	}
	if sourcesLine(nil) != "" {
		t.Fatal("a session with no password manager says one")
	}

	h = ownerHarness(t)
	h.ok("connect", "--vault", "Team", "--sources", "bitwarden", "--no-profile")
	if s := string(mustJSON(t, h.object()["sources"])); s != `[{"app":"bitwarden","id":"src_1","kind":"source","name":"Team passwords"}]` {
		t.Fatalf("connect's sources = %s", s)
	}
	h = ownerHarness(t)
	h.ok("connect", "--vault", "Team", "--no-profile")
	if _, has := h.object()["sources"]; has {
		t.Fatal("a connect with no password manager names sources")
	}
}

// A person at a terminal reads the password managers a new session got,
// in what sessions create and connect --vault print.
func TestAPersonReadsThePasswordManagersOfANewSession(t *testing.T) {
	const line = "It can read from 1 password manager: Team passwords (src_1)\n"
	h := ownerHarness(t).terminal()
	h.ok("sessions", "create", "--vault", "Team", "--services", "github", "--sources", "bitwarden")
	if got := h.stdout.String(); !strings.Contains(got, line) {
		t.Fatalf("sessions create printed:\n%s", got)
	}
	h = ownerHarness(t).terminal()
	h.ok("connect", "--vault", "Team", "--sources", "bitwarden", "--no-profile")
	if got := h.stdout.String(); !strings.Contains(got, line) {
		t.Fatalf("connect printed:\n%s", got)
	}
	// With none given, neither says a word of one.
	for _, args := range [][]string{
		{"sessions", "create", "--vault", "Team", "--services", "github"},
		{"connect", "--vault", "Team", "--no-profile"},
	} {
		h = ownerHarness(t).terminal()
		h.ok(args...)
		if got := h.stdout.String(); strings.Contains(got, "password manager") {
			t.Fatalf("%v printed:\n%s", args, got)
		}
	}
}

// XD-24: a session can list only a password manager whose
// sessionsCanList is true. A word that names one it cannot list, by its
// id or its provider, is refused before any write on every command that
// takes --sources, with the reason and what is true instead.
func TestASourceNoSessionCanListIsRefused(t *testing.T) {
	const why = "onepassword cannot be listed for an agent session. A key that points at onepassword works for every agent session that has the key"
	for _, ref := range []string{"onepassword", "src_2"} {
		for name, args := range map[string][]string{
			"sessions create": {"sessions", "create", "--vault", "Team", "--services", "all", "--sources", ref},
			"with another":    {"sessions", "create", "--vault", "Team", "--services", "all", "--sources", "bitwarden," + ref},
			"connect --vault": {"connect", "--vault", "Team", "--sources", ref, "--no-profile"},
			"run":             {"run", "--vault", "Team", "--sources", ref, "--", "true"},
			"run --dry-run":   {"run", "--vault", "Team", "--sources", ref, "--dry-run", "--", "true"},
			"services add":    {"sessions", "services", "add", "ses_1", ref},
		} {
			t.Run(name+" "+ref, func(t *testing.T) {
				sessionHome(t)
				h := ownerHarness(t)
				e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
				if e.Error != why {
					t.Fatalf("error = %q", e.Error)
				}
				if n := len(h.api.writes()); n != 0 {
					t.Fatalf("%d writes after a refusal", n)
				}
			})
		}
	}
}

// A session made before that rule may still list one: it is taken away
// like any other, and the session shows it.
func TestASourceNoSessionCanListIsStillTakenAwayAndShown(t *testing.T) {
	h := ownerHarness(t)
	h.ok("sessions", "services", "remove", "ses_1", "onepassword")
	if got := h.object(); got["service_id"] != "src_2" || got["source"] != true {
		t.Fatalf("services remove: %v", got)
	}
	if n := len(h.api.callsTo("DELETE /v2/agent-sessions/ses_1/services/src_2")); n != 1 {
		t.Fatalf("%d calls", n)
	}
	got := sessionServicesFooter(sessionOut{Services: []sessionServiceOut{{ID: "src_2", Kind: sessionSourceKind, Name: "onepassword", App: new("onepassword")}}}, output.Style{})
	if !strings.Contains(got, "Password managers\n  onepassword (src_2, onepassword)\n") {
		t.Fatalf("an older session's 1Password is not shown: %q", got)
	}
}

// vaults get says, for a person, which password managers --sources takes.
func TestVaultsGetSaysWhichSourcesASessionCanList(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.ok("vaults", "get", "Team")
	got := h.stdout.String()
	for _, want := range []string{
		"  Team passwords (src_1, bitwarden, paired, for the agent sessions given it)\n",
		"  onepassword (src_2, onepassword, paired, for every agent session that has a key that points at it)\n",
		"An agent session reads from one only when it is given it: --sources <id>.\n",
		"One that works for every agent session cannot be listed with --sources.\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
}

// CR-34: an API that does not say whether a session can list a source
// (main's does not) leaves it unknown. Then the CLI claims nothing and
// refuses nothing of its own: the source is passed on and the server's
// answer is the truth, and vaults get says nothing of who it works for.
func TestASourceTheAPISaysNothingOfIsPassedOn(t *testing.T) {
	silent := func(t *testing.T) *harness {
		sessionHome(t)
		h := ownerHarness(t)
		h.api.on("GET /v2/vaults/vlt_1/sources", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"nextCursor": nil, "data": []map[string]any{
				{"id": "src_1", "provider": "bitwarden", "name": "Team passwords", "status": "paired", "lastConnectedAt": nil, "createdAt": "2026-11-08T10:00:00Z"},
				{"id": "src_2", "provider": "onepassword", "name": nil, "status": "paired", "lastConnectedAt": nil, "createdAt": "2026-11-09T10:00:00Z"},
			}})
		})
		return h
	}
	const claimA, claimB = "cannot be listed", "works for every agent session"
	for name, args := range map[string][]string{
		"sessions create": {"sessions", "create", "--vault", "Team", "--services", "all", "--sources", "REF"},
		"connect --vault": {"connect", "--vault", "Team", "--sources", "REF", "--no-profile"},
		"services add":    {"sessions", "services", "add", "ses_1", "REF"},
	} {
		t.Run(name, func(t *testing.T) {
			with := func(ref string) []string {
				out := slices.Clone(args)
				out[slices.Index(out, "REF")] = ref
				return out
			}
			h := silent(t)
			h.ok(with("bitwarden")...)
			if n := len(h.api.writes()); n != 1 {
				t.Fatalf("bitwarden: %d writes, want the one that passes it on", n)
			}
			// The stand-in's server refuses the 1Password: its answer is
			// what the person reads, not a sentence of the CLI's.
			h = silent(t)
			if code := h.run(with("onepassword")...); code == 0 {
				t.Fatal("the server's refusal was not passed on")
			}
			if n := len(h.api.writes()); n != 1 {
				t.Fatalf("onepassword: %d writes, want it passed on to the server", n)
			}
			if got := h.stderr.String() + h.stdout.String(); !strings.Contains(got, notListableByAPI) || strings.Contains(got, claimA) || strings.Contains(got, claimB) {
				t.Fatalf("the CLI made a claim of its own: %s", got)
			}
		})
	}
	t.Run("run", func(t *testing.T) {
		h := silent(t)
		h.ok("run", "--vault", "Team", "--sources", "bitwarden", "--dry-run", "--", "true")
		if got := h.stdout.String(); !strings.Contains(got, `"sources":["bitwarden"]`) {
			t.Fatalf("the dry run does not pass the source on: %s", got)
		}
		h = silent(t)
		h.ok("run", "--vault", "Team", "--sources", "onepassword", "--dry-run", "--", "true")
		if got := h.stdout.String() + h.stderr.String(); !strings.Contains(got, `"sources":["onepassword"]`) || strings.Contains(got, claimA) || strings.Contains(got, claimB) {
			t.Fatalf("the dry run refused or made a claim: %s", got)
		}
	})
	t.Run("vaults get", func(t *testing.T) {
		h := silent(t)
		h.ok("vaults", "get", "Team")
		if s := string(mustJSON(t, h.object()["sources"])); s != `[{"id":"src_1","name":"Team passwords","provider":"bitwarden","sessions_can_list":null,"status":"paired"},{"id":"src_2","name":null,"provider":"onepassword","sessions_can_list":null,"status":"paired"}]` {
			t.Fatalf("sources = %s", s)
		}
		h = silent(t).terminal()
		h.ok("vaults", "get", "Team")
		got := h.stdout.String()
		for _, never := range []string{"for the agent sessions given it", "for every agent session", "cannot be listed", "only when it is given it"} {
			if strings.Contains(got, never) {
				t.Fatalf("a claim nothing supports, %q, in:\n%s", never, got)
			}
		}
		if !strings.Contains(got, "  Team passwords (src_1, bitwarden, paired)\n") || !strings.Contains(got, "  onepassword (src_2, onepassword, paired)\n") {
			t.Fatalf("the rows:\n%s", got)
		}
	})
}

// The API's count of a session is of its services and its password
// managers together. With the list at hand the two are counted apart,
// each by its name, so a session with only a password manager never
// reads as having a service. With the count alone it is the API's number.
func TestASessionsServicesAndPasswordManagersAreCountedApart(t *testing.T) {
	svc := sessionServiceOut{ID: "svc_1", Kind: "app", Name: "GitHub"}
	key := sessionServiceOut{ID: "svc_2", Kind: "api_key", Name: "Stripe"}
	src := sessionServiceOut{ID: "src_1", Kind: sessionSourceKind, Name: "Team passwords"}
	for want, s := range map[string]sessionOut{
		"1 service and 1 password manager":  {ServiceCount: 2, Services: []sessionServiceOut{svc, src}},
		"no service and 1 password manager": {ServiceCount: 1, Services: []sessionServiceOut{src}},
		"2 services":                        {ServiceCount: 2, Services: []sessionServiceOut{svc, key}},
		"1 service":                         {ServiceCount: 1, Services: []sessionServiceOut{svc}},
		"no service":                        {},
		"3 services":                        {ServiceCount: 3},
	} {
		if got := sessionCanUse(s); got != want {
			t.Errorf("%+v reads %q, want %q", s.Services, got, want)
		}
	}
	// What a person reads after sessions create, from the stand-in that
	// counts as the API does.
	h := ownerHarness(t).terminal()
	h.ok("sessions", "create", "--vault", "Team", "--services", "github", "--sources", "bitwarden")
	if got := h.stdout.String(); !strings.Contains(got, ", 1 service and 1 password manager, until ") || strings.Contains(got, "2 services") {
		t.Fatalf("sessions create printed:\n%s", got)
	}
}
