package cli

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// Every owner command needs a key, and says how to get one.
func TestOwnerCommandsNeedASignIn(t *testing.T) {
	for _, args := range [][]string{
		{"whoami"},
		{"vaults", "list"},
		{"vaults", "get", "Personal"},
		{"vaults", "create", "--name", "X"},
		{"vaults", "delete", "vlt_2", "--yes"},
		{"vaults", "items", "list", "--vault", "Personal"},
		{"vaults", "items", "add", "--vault", "Personal", "--provider", "openai"},
		{"agents", "list"},
		{"agents", "disconnect", "agt_1", "--yes"},
		{"tokens", "create", "--vault", "Personal"},
		{"tokens", "list", "--vault", "Personal"},
		{"keys", "list"},
		{"keys", "revoke", "key_1", "--yes"},
		{"demo", "start"},
		{"demo", "start", "--dry-run"},
		{"demo", "status"},
		{"demo", "open"},
		{"demo", "open", "--dry-run"},
		{"demo", "run", "--", "true"},
		{"demo", "end"},
		{"demo", "end", "--dry-run"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			h.key = ""
			e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, args...)
			if e.Action != "onecli login" {
				t.Fatalf("action = %q", e.Action)
			}
			if n := len(h.api.allCalls()); n != 0 {
				t.Fatalf("%d calls without a key", n)
			}
		})
	}
}

func TestVaultsList(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "list")
	l := h.list()
	if len(l) != 4 || l[0]["id"] != "vlt_1" || l[0]["item_count"] != float64(2) || l[1]["member_count"] != float64(3) {
		t.Fatalf("vaults = %v", l)
	}

	h.ok("vaults", "ls", "--fields", "id,name")
	if got := strings.TrimSpace(h.stdout.String()); !strings.HasPrefix(got, `[{"id":"vlt_1","name":"Personal"},`) {
		t.Fatalf("fields = %s", got)
	}

	h.terminal().ok("vaults", "list")
	lines := strings.Split(h.stdout.String(), "\n")
	if !strings.HasPrefix(lines[0], "NAME") || !strings.Contains(lines[0], "ITEMS") || !strings.Contains(lines[1], "Personal") {
		t.Fatalf("table = %q", h.stdout)
	}
	if strings.Contains(h.stdout.String(), "{") {
		t.Fatal("the terminal got JSON")
	}
	h.ok("vaults", "list", "--json")
	if len(h.list()) != 4 {
		t.Fatal("--json at a terminal is not JSON")
	}
}

func TestVaultsGetFindsAVaultByIDNameOrSlug(t *testing.T) {
	for _, ref := range []string{"vlt_2", "Production", "production"} {
		h := ownerHarness(t)
		h.ok("vaults", "get", ref)
		if got := h.object(); got["id"] != "vlt_2" {
			t.Fatalf("%s: got %v", ref, got)
		}
	}
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "vaults", "get", "Shared")
	if !strings.Contains(e.Error, "vlt_3") || !strings.Contains(e.Error, "vlt_4") || !strings.Contains(e.Action, "id") {
		t.Fatalf("an ambiguous name must list the ids: %+v", e)
	}
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "get", "Nope")
	// What was typed is not repeated: it may be a secret in the wrong place.
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "get", "sk_live_CANARY_7c1e")
	if strings.Contains(h.stderr.String(), "CANARY") {
		t.Fatalf("the error repeated the reference: %s", h.stderr)
	}
	// A name in another case is offered, never used.
	e = h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "get", "PRODUCTION")
	if !strings.Contains(e.Action, `did you mean "Production"`) {
		t.Fatalf("action = %q", e.Action)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "get", "")
}

func TestVaultsWrites(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "create", "--name", "Staging")
	if got := h.object(); got["id"] != "vlt_new" || got["name"] != "Staging" {
		t.Fatalf("create = %v", got)
	}
	if c := h.api.callsTo("POST /v2/vaults"); len(c) != 1 || c[0].Body["name"] != "Staging" {
		t.Fatalf("calls = %+v", c)
	}

	h.ok("vaults", "rename", "Production", "--name", "Prod")
	if c := h.api.callsTo("PATCH /v2/vaults/vlt_2"); len(c) != 1 || c[0].Body["name"] != "Prod" {
		t.Fatalf("calls = %+v", c)
	}

	h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "create")
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "create", "--name", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "vaults", "create", "--name", "a\x1bb")
}

// A command that cannot be undone asks, refuses without a person, and
// never runs on a dry run.
func TestDestructiveCommandsAskFirst(t *testing.T) {
	cases := []struct {
		args  []string
		route string
		// asks is what the question names: what is about to be lost.
		asks string
	}{
		{[]string{"vaults", "delete", "Production"}, "DELETE /v2/vaults/vlt_2", `Delete vault "Production" with its 1 item`},
		{[]string{"vaults", "items", "delete", "itm_2"}, "DELETE /v2/items/itm_2", `Delete "Stripe" (itm_2)? Agents can no longer use it.`},
		{[]string{"agents", "disconnect", "agt_1"}, "DELETE /v2/agents/agt_1", `Disconnect "laptop" (agt_1)? Its credential stops working at once.`},
		{[]string{"keys", "revoke", "key_1"}, "DELETE /v2/keys/key_1", `Revoke "CLI" (key_1)? Every call made with it fails from now on.`},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			deletes := func(h *harness) int { return len(h.api.callsTo(tc.route)) }

			// No one to ask: refused, with the flag that allows it.
			h := ownerHarness(t)
			e := h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, tc.args...)
			if !strings.Contains(e.Action, "--yes") || deletes(h) != 0 {
				t.Fatalf("no person: %+v, %d deletes", e, deletes(h))
			}

			// A person says no.
			h.terminal().in = "n\n"
			if code := h.run(tc.args...); code != exitcode.Error || !strings.Contains(h.stderr.String(), "cancelled") || deletes(h) != 0 {
				t.Fatalf("no: exit %d, %d deletes, stderr %s", code, deletes(h), h.stderr)
			}
			if !strings.Contains(h.stderr.String(), "? ") || !strings.Contains(h.stderr.String(), "[y/N]") {
				t.Fatalf("no question asked: %s", h.stderr)
			}
			if !strings.Contains(h.stderr.String(), tc.asks) {
				t.Fatalf("the question does not name it: %s", h.stderr)
			}

			// --json means a program reads the answer: never ask.
			h.in = "y\n"
			h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, append(tc.args, "--json")...)

			// An agent at a terminal is not a person.
			t.Setenv("CLAUDECODE", "1")
			if msg := h.failsText(exitcode.Error, tc.args...); !strings.Contains(msg, "no one here to confirm") {
				t.Fatalf("agent: %q", msg)
			}
			t.Setenv("CLAUDECODE", "")

			// Dry run: nothing deleted, even with --yes.
			h.ok(append(tc.args, "--dry-run", "--yes")...)
			if deletes(h) != 0 {
				t.Fatal("the dry run deleted")
			}

			// A person says yes.
			h.in = "y\n"
			h.ok(tc.args...)
			if deletes(h) != 1 {
				t.Fatalf("yes: %d deletes", deletes(h))
			}

			// --yes needs no person.
			h2 := ownerHarness(t)
			h2.ok(append(tc.args, "--yes")...)
			if deletes(h2) != 1 || h2.object()["deleted"] != true {
				t.Fatalf("--yes: %d deletes, %s", deletes(h2), h2.stdout)
			}
		})
	}
}

// When the name cannot be read, the question still says what goes, by id.
func TestConfirmNamesByIDWhenTheNameIsUnreadable(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.in = "n\n"
	if code := h.run("vaults", "items", "delete", "itm_gone"); code != exitcode.Error {
		t.Fatalf("exit %d", code)
	}
	want := "Delete item itm_gone? Agents can no longer use it."
	if !strings.Contains(h.stderr.String(), want) {
		t.Fatalf("want %q in: %s", want, h.stderr)
	}
}

func TestVaultsDeleteSaysWhatGoes(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.in = "n\n"
	h.run("vaults", "delete", "Personal")
	if !strings.Contains(h.stderr.String(), `Delete vault "Personal" with its 2 items, and disconnect its 1 agent?`) {
		t.Fatalf("question = %s", h.stderr)
	}
	// The server's refusal reaches the person.
	h.in = "y\n"
	h.run("vaults", "delete", "Personal")
	if !strings.Contains(h.stderr.String(), "✗ Your personal vault cannot be deleted.") {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

func TestItemsReadNeverShowAValue(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "items", "list", "--vault", "Personal")
	l := h.list()
	if len(l) != 2 || l[0]["permissions"].(map[string]any)["allow"] != float64(3) {
		t.Fatalf("items = %v", l)
	}
	for _, it := range l {
		if _, has := it["value"]; has {
			t.Fatal("an item has a value field")
		}
	}
	h.ok("vaults", "items", "get", "itm_2")
	if got := h.object(); got["sent_as"] != "Authorization: Bearer ••••••••" || got["added_by"] != "Ada" {
		t.Fatalf("item = %v", got)
	}
	h.terminal().ok("vaults", "items", "get", "itm_2")
	if !strings.Contains(h.stdout.String(), "Sent as") || !strings.Contains(h.stdout.String(), "••••") {
		t.Fatalf("detail = %s", h.stdout)
	}
}

// The canary is a value that may appear in the request body that adds it,
// and nowhere else: not in any output, any other call, or any file.
const canary = "sk_live_CANARY_7f3a9e"

func TestItemsAddKeepsTheValueSecret(t *testing.T) {
	cases := []struct {
		name  string
		setup func(h *harness)
		args  []string
		want  map[string]any
	}{
		{name: "an API key from standard input", setup: func(h *harness) { h.in = canary + "\n" },
			args: []string{"--name", "Stripe", "--host", "api.stripe.com", "--path", "/v1/*"},
			want: map[string]any{"kind": "api_key", "name": "Stripe", "hostPattern": "api.stripe.com", "pathPattern": "/v1/*", "value": canary,
				"injectionConfig": map[string]any{"headerName": "Authorization", "valueFormat": "Bearer {value}"}}},
		{name: "an API key in its own header", setup: func(h *harness) { h.in = canary },
			args: []string{"--name", "Resend", "--host", "api.resend.com", "--header", "X-Api-Key"},
			want: map[string]any{"kind": "api_key", "value": canary, "injectionConfig": map[string]any{"headerName": "X-Api-Key"}}},
		{name: "an API key as a URL parameter", setup: func(h *harness) { h.in = canary },
			args: []string{"--name", "Maps", "--host", "maps.googleapis.com", "--param", "key"},
			want: map[string]any{"kind": "api_key", "value": canary, "injectionConfig": map[string]any{"paramName": "key"}}},
		{name: "an API key in the URL path", setup: func(h *harness) { h.in = canary },
			args: []string{"--name", "Bot", "--host", "api.telegram.org", "--path-template", "/bot{value}"},
			want: map[string]any{"kind": "api_key", "value": canary, "injectionConfig": map[string]any{"pathTemplate": "/bot{value}"}}},
		{name: "an LLM key at a hidden prompt", setup: func(h *harness) { h.terminal().secret = canary },
			args: []string{"--provider", "anthropic"},
			want: map[string]any{"kind": "llm_key", "provider": "anthropic", "value": canary}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			tc.setup(h)
			h.ok(append([]string{"vaults", "items", "add", "--vault", "Personal"}, tc.args...)...)
			h.mustNotContain(canary)
			adds := h.api.callsTo("POST /v2/vaults/vlt_1/items")
			if len(adds) != 1 {
				t.Fatalf("adds = %+v", adds)
			}
			for k, v := range tc.want {
				if !reflect.DeepEqual(adds[0].Body[k], v) {
					t.Fatalf("body[%s] = %v, want %v", k, adds[0].Body[k], v)
				}
			}
			if tc.args[0] == "--provider" && adds[0].Body["injectionConfig"] != nil {
				t.Fatalf("an LLM key was sent an injection: %v", adds[0].Body)
			}
			for _, c := range h.api.allCalls() {
				if c.Path != "/v2/vaults/vlt_1/items" && (strings.Contains(c.Raw, canary) || strings.Contains(c.Query, canary)) {
					t.Fatalf("the value reached %s %s", c.Method, c.Path)
				}
			}
		})
	}
}

func TestItemsAddRefusals(t *testing.T) {
	base := []string{"vaults", "items", "add", "--vault", "Personal"}
	cases := []struct {
		name string
		in   string
		args []string
		code string
	}{
		{"the value on the command line", canary, []string{"--name", "S", "--host", "h.com", canary}, exitcode.CodeUsage},
		{"a --value flag", "", []string{"--name", "S", "--host", "h.com", "--value", canary}, exitcode.CodeUsage},
		{"a --value= flag", "", []string{"--name", "S", "--host", "h.com", "--value=" + canary}, exitcode.CodeUsage},
		{"no value", "", []string{"--name", "S", "--host", "h.com"}, exitcode.CodeValidation},
		{"a blank value", " \n", []string{"--name", "S", "--host", "h.com"}, exitcode.CodeValidation},
		{"a value too long", strings.Repeat("x", maxValueBytes+1), []string{"--name", "S", "--host", "h.com"}, exitcode.CodeValidation},
		{"host and provider", canary, []string{"--host", "h.com", "--provider", "openai"}, exitcode.CodeUsage},
		{"neither host nor provider", canary, []string{"--name", "S"}, exitcode.CodeUsage},
		{"an API key with no name", canary, []string{"--host", "h.com"}, exitcode.CodeValidation},
		{"a host with a scheme", canary, []string{"--name", "S", "--host", "https://h.com"}, exitcode.CodeValidation},
		{"an unknown provider", canary, []string{"--provider", "gemini"}, exitcode.CodeValidation},
		{"a header with a space", canary, []string{"--name", "S", "--host", "h.com", "--header", "X Api"}, exitcode.CodeValidation},
		{"an empty header", canary, []string{"--name", "S", "--host", "h.com", "--header", ""}, exitcode.CodeValidation},
		{"a parameter with =", canary, []string{"--name", "S", "--host", "h.com", "--param", "k=v"}, exitcode.CodeValidation},
		{"a template without {value}", canary, []string{"--name", "S", "--host", "h.com", "--path-template", "/bot"}, exitcode.CodeValidation},
		{"a template with {value} twice", canary, []string{"--name", "S", "--host", "h.com", "--path-template", "/{value}/{value}"}, exitcode.CodeValidation},
		{"a template not under /", canary, []string{"--name", "S", "--host", "h.com", "--path-template", "bot{value}"}, exitcode.CodeValidation},
		{"a header and a parameter", canary, []string{"--name", "S", "--host", "h.com", "--header", "X", "--param", "k"}, exitcode.CodeUsage},
		{"a template and a path", canary, []string{"--name", "S", "--host", "h.com", "--path-template", "/b{value}", "--path", "/v1"}, exitcode.CodeUsage},
		{"a header on an LLM key", canary, []string{"--provider", "openai", "--header", "X"}, exitcode.CodeUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.in = tc.in
			h.fails(tc.code, exitcode.Error, append(base, tc.args...)...)
			h.mustNotContain(canary)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes on a refusal", n)
			}
		})
	}
}

func TestItemsAddDryRunNeverReadsTheValue(t *testing.T) {
	h := ownerHarness(t)
	h.in = canary
	h.ok("vaults", "items", "add", "--vault", "Personal", "--name", "S", "--host", "h.com", "--dry-run")
	h.mustNotContain(canary)
	body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
	if body["value"] != "[hidden]" || body["hostPattern"] != "h.com" {
		t.Fatalf("body = %v", body)
	}
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes on a dry run", n)
	}
	// The dry run left standard input unread.
	if rest, _ := io.ReadAll(h.streams.In); string(rest) != canary {
		t.Fatalf("the dry run read standard input: %q left", rest)
	}
}

func TestItemsRenameAndMove(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "items", "rename", "itm_2", "--name", "Stripe live")
	if c := h.api.callsTo("PATCH /v2/items/itm_2"); len(c) != 1 || c[0].Body["name"] != "Stripe live" || c[0].Body["vaultId"] != nil {
		t.Fatalf("rename = %+v", c)
	}
	h.ok("vaults", "items", "move", "itm_2", "--vault", "Production")
	c := h.api.callsTo("PATCH /v2/items/itm_2")
	if len(c) != 2 || c[1].Body["vaultId"] != "vlt_2" || c[1].Body["name"] != nil {
		t.Fatalf("move = %+v", c)
	}
	h.ok("vaults", "items", "move", "itm_2", "--vault", "Production", "--dry-run")
	if len(h.api.callsTo("PATCH /v2/items/itm_2")) != 2 {
		t.Fatal("the dry run moved the item")
	}
}

func TestAgentsCommands(t *testing.T) {
	h := ownerHarness(t)
	h.ok("agents", "list", "--vault", "Personal", "--mine")
	l := h.list()
	if len(l) != 1 || l[0]["vault_name"] != "Personal" || l[0]["kind"] != "claude" || l[0]["created_by"].(map[string]any)["key_name"] != "CLI" {
		t.Fatalf("agents = %v", l)
	}
	if q := h.api.callsTo("GET /v2/agents")[0].Query; !strings.Contains(q, "vault=vlt_1") || !strings.Contains(q, "createdBy=me") {
		t.Fatalf("query = %s", q)
	}
	h.ok("agents", "get", "agt_1")
	if h.object()["name"] != "laptop" {
		t.Fatal("get")
	}
	h.ok("agents", "rename", "agt_1", "--name", "work laptop")
	if c := h.api.callsTo("PATCH /v2/agents/agt_1"); len(c) != 1 || c[0].Body["name"] != "work laptop" {
		t.Fatalf("rename = %+v", c)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "agents", "get", "../x")
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "agents", "get", "agt_9")
}

func TestTokensCreatePrintsTheTokenOnce(t *testing.T) {
	h := ownerHarness(t)
	h.ok("tokens", "create", "--vault", "Production", "--name", "bot", "--expires-in", "5m")
	got := h.object()
	if got["connect_token"] != testConnectToken || got["connect_command"] != "onecli connect "+testConnectToken ||
		got["install_command"] != "curl -fsSL "+h.api.srv.URL+"/v1/install/connect | sh -s -- "+testConnectToken {
		t.Fatalf("token = %v", got)
	}
	c := h.api.callsTo("POST /v2/vaults/vlt_2/connect-tokens")
	if len(c) != 1 || c[0].Body["expiresInMinutes"] != float64(5) || c[0].Body["name"] != "bot" {
		t.Fatalf("calls = %+v", c)
	}

	// A person sees it with what to do next.
	h.terminal().ok("tokens", "create", "--vault", "Production")
	if !strings.Contains(h.stdout.String(), "onecli connect "+testConnectToken) {
		t.Fatalf("text = %s", h.stdout)
	}

	// Lists never hold a token's value.
	h.ok("tokens", "list", "--vault", "Production", "--json")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "ctk_1" {
		t.Fatalf("tokens = %v", l)
	}
	h.mustNotContain("oc_connect_")
}

func TestTokensRefusals(t *testing.T) {
	h := ownerHarness(t)
	for _, d := range []string{"0m", "30s", "90s", "61m", "2h"} {
		h.fails(exitcode.CodeValidation, exitcode.Error, "tokens", "create", "--vault", "Production", "--expires-in", d)
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "tokens", "create")
	h.ok("tokens", "create", "--vault", "Production", "--dry-run")
	h.mustNotContain("oc_connect_")
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes", n)
	}
	// A token the server sends that could not be a token is not printed.
	h.api.on("POST /v2/vaults/vlt_2/connect-tokens", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "ctk_x", "vaultId": "vlt_2", "connectToken": "oc_connect_x;rm -rf /", "createdAt": "x", "expiresAt": "y"})
	})
	if h.run("tokens", "create", "--vault", "Production") == 0 || strings.Contains(h.stdout.String(), "rm -rf") {
		t.Fatalf("an unsafe token was printed: %s", h.stdout)
	}
	// Revoke.
	h.ok("tokens", "revoke", "ctk_1", "--vault", "Production")
	if len(h.api.callsTo("DELETE /v2/vaults/vlt_2/connect-tokens/ctk_1")) != 1 {
		t.Fatal("not revoked")
	}
}

func TestKeysShowNoKey(t *testing.T) {
	h := ownerHarness(t)
	h.ok("keys", "list")
	if l := h.list(); len(l) != 1 || l[0]["name"] != "CLI" || l[0]["created_via"] != "cli" {
		t.Fatalf("keys = %v", l)
	}
	h.ok("keys", "get", "key_1")
	h.mustNotContain("oc_key_")
	// No command makes a key: the dashboard does.
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "keys", "create")
	if !strings.Contains(e.Action, "dashboard") && !strings.Contains(e.Action, "keys --help") {
		t.Fatalf("action = %q", e.Action)
	}
	// An older server without /v2/keys says so.
	h.api.on("GET /v2/keys", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	if h.run("keys", "list") == 0 || !strings.Contains(h.stderr.String(), "older than 3.0") {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

func TestWhoami(t *testing.T) {
	h := ownerHarness(t)
	h.ok("whoami")
	got := h.object()
	if got["email"] != "ada@example.com" || got["organization"].(map[string]any)["role"] != "owner" || got["api"] != h.api.srv.URL {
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

// ---- login, logout ----

func storedKeyFile(t *testing.T) string {
	t.Helper()
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".onecli", "credentials", "api-key")
}

func TestLoginWithAKeyFromStdin(t *testing.T) {
	h := ownerHarness(t)
	h.in = testKey + "\n"
	h.ok("login", "--api-key", "-")
	h.mustNotContain(testKey)
	if got := h.object(); got["email"] != "ada@example.com" || got["status"] != "ok" {
		t.Fatalf("login = %v", got)
	}
	st, err := os.Stat(storedKeyFile(t))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", err, st)
	}
	data, _ := os.ReadFile(storedKeyFile(t))
	if string(data) != testKey {
		t.Fatal("the stored key is not the one given")
	}
	if c := h.api.callsTo("GET /v2/me"); len(c) != 1 || c[0].Auth != "Bearer "+testKey {
		t.Fatalf("the key was not checked: %+v", c)
	}

	h.ok("logout")
	if _, err := os.Stat(storedKeyFile(t)); !os.IsNotExist(err) {
		t.Fatal("logout left the key")
	}
	h.ok("logout") // none stored is fine
}

func TestLoginRefusals(t *testing.T) {
	h := ownerHarness(t)
	h.in = "oc_key_wrong\n"
	h.fails(exitcode.CodeError, exitcode.Error, "login", "--api-key", "-")
	h.mustNotContain("oc_key_wrong")
	if _, err := os.Stat(storedKeyFile(t)); !os.IsNotExist(err) {
		t.Fatal("a refused key was stored")
	}
	h.in = "not-a-key\n"
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "-")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", "-", "--no-open")
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--timeout", "0s")
}

// A key on the command line still works, with a warning that never holds it.
func TestLoginWithAKeyOnTheCommandLineWarns(t *testing.T) {
	h := ownerHarness(t)
	h.ok("login", "--api-key", testKey)
	if !strings.Contains(h.stderr.String(), "--api-key -") {
		t.Fatalf("no warning: %s", h.stderr)
	}
	h.mustNotContain(testKey)
}

const cliSession = `{"code":"abcdef0123456789","auth_url":"http://localhost:1/auth/cli?code=abcdef0123456789"}`

func TestLoginInTheBrowser(t *testing.T) {
	cases := []struct {
		name     string
		session  string
		polls    []string
		args     []string
		code     string // the error's code; "" for success
		exit     int
		opened   bool
		openErr  error // what starting the browser answers
		wantNote string
	}{
		{name: "pending then ok", session: cliSession, opened: true, wantNote: "Your browser opens in a moment. Check that the page shows this code:\n\n    abcd-ef01\n\nBrowser did not open? Use this link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{`{"status":"pending"}`, `{"status":"pending"}`, `{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "no open only prints", session: cliSession, args: []string{"--no-open"}, wantNote: "Open the sign-in link below. Check that the page shows this code:\n\n    abcd-ef01\n\nSign-in link:\nhttp://localhost:1/auth/cli?code=abcdef0123456789\n",
			polls: []string{`{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "no browser starts", session: cliSession, openErr: errors.New("no xdg-open"), wantNote: "http://localhost:1/auth/cli?code=abcdef0123456789\nNo browser could be opened here. Open the sign-in link above.\n",
			polls: []string{`{"status":"ok","api_key":"` + testKey + `"}`}},
		{name: "expired", session: cliSession, polls: []string{`{"status":"expired"}`}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "times out", session: cliSession, polls: []string{`{"status":"pending"}`}, args: []string{"--timeout", "1s"}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, opened: true},
		{name: "unknown status", session: cliSession, polls: []string{`{"status":"weird"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a bad key", session: cliSession, polls: []string{`{"status":"ok","api_key":"nope"}`}, code: exitcode.CodeError, exit: exitcode.Error, opened: true},
		{name: "a link that is not http", session: `{"code":"c","auth_url":"file:///etc/passwd"}`, polls: []string{`{"status":"pending"}`}, code: exitcode.CodeError, exit: exitcode.Error},
		{name: "no code", session: `{"code":"","auth_url":"http://x/auth/cli"}`, polls: []string{`{"status":"pending"}`}, code: exitcode.CodeError, exit: exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.openErr = tc.openErr
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					w.WriteHeader(400) // a sign-in starts with no key
					return
				}
				_, _ = w.Write([]byte(tc.session))
			})
			polls := 0
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("code") != "abcdef0123456789" {
					w.WriteHeader(400)
					return
				}
				_, _ = w.Write([]byte(tc.polls[min(polls, len(tc.polls)-1)]))
				polls++
			})
			args := append([]string{"login"}, tc.args...)
			if tc.code != "" {
				h.fails(tc.code, tc.exit, args...)
			} else {
				h.ok(args...)
				if h.object()["email"] != "ada@example.com" {
					t.Fatalf("login = %s", h.stdout)
				}
				data, _ := os.ReadFile(storedKeyFile(t))
				if string(data) != testKey {
					t.Fatal("the key was not stored")
				}
			}
			if (len(h.opened) == 1) != tc.opened {
				t.Fatalf("opened = %v", h.opened)
			}
			if tc.wantNote != "" && !strings.Contains(h.stderr.String(), tc.wantNote) {
				t.Fatalf("stderr %q lacks %q", h.stderr, tc.wantNote)
			}
			h.mustNotContain(testKey)
		})
	}
}

// The sign-in says which agent runs it, so the dashboard can name the key
// "Dana's Claude": --kind first, else the one guessed from the environment,
// else nothing at all (an older server, or an unknown agent, still works).
func TestLoginSaysWhichAgentSignsIn(t *testing.T) {
	cases := []struct {
		name string
		env  string
		args []string
		want string
	}{
		{name: "guessed from Claude Code", env: "CLAUDECODE", want: `{"kind":"claude"}`},
		{name: "--kind wins", env: "CLAUDECODE", args: []string{"--kind", "codex"}, want: `{"kind":"codex"}`},
		{name: "unknown sends no body", want: ""},
		{name: "--use-only asks for a use-only key", args: []string{"--use-only"}, want: `{"use_only":true}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.env != "" {
				t.Setenv(tc.env, "1")
			}
			var got string
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				got = strings.TrimSpace(string(body))
				_, _ = w.Write([]byte(`{"code":"abcdef0123456789","auth_url":"http://localhost:1/auth/cli?code=abcdef0123456789"}`))
			})
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"ok","api_key":"` + testKey + `"}`))
			})
			h.ok(append([]string{"login", "--no-open"}, tc.args...)...)
			if got != tc.want {
				t.Fatalf("session body = %q, want %q", got, tc.want)
			}
		})
	}
}

// A key is said to be use-only only when the server says so: an older
// server ignores --use-only and makes a key that can manage, and the
// person is warned instead.
func TestLoginUseOnlyTrustsTheServer(t *testing.T) {
	const warning = "Warning: this server does not make use-only keys yet"
	for _, tc := range []struct {
		name    string
		perms   string
		useOnly bool
	}{
		{name: "the server made one", perms: `,"permissions":["use"]`, useOnly: true},
		{name: "an older server", perms: ``},
		{name: "a key that can manage", perms: `,"permissions":["manage"]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.api.on("POST /v1/auth/cli/session", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(cliSession))
			})
			h.api.on("GET /v1/auth/cli/poll", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"ok","api_key":"` + testKey + `"` + tc.perms + `}`))
			})
			h.ok("login", "--no-open", "--use-only")
			if got := h.object()["use_only"] == true; got != tc.useOnly {
				t.Fatalf("use_only = %v, want %v", got, tc.useOnly)
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned == tc.useOnly {
				t.Fatalf("warned = %v for use_only %v\nstderr: %s", warned, tc.useOnly, h.stderr)
			}
		})
	}
}

// A new sign-in revokes the key this terminal held before, with that key,
// once the new one is stored: the server ends it only when onecli login
// made it, so a computer holds one login key. Any refusal leaves it as it
// is; only a failure the person can act on is a warning, and the sign-in
// still works.
func TestLoginRevokesTheKeyItReplaces(t *testing.T) {
	const oldKey = "oc_key_person_OLD456"
	const warning = "could not revoke the key this terminal had before"
	for _, tc := range []struct {
		name    string
		stored  string
		status  int // what DELETE /v2/me/key answers; 0: no such route
		called  bool
		revoked bool
		warned  bool
	}{
		{name: "a login key is revoked", stored: oldKey, status: 204, called: true, revoked: true},
		{name: "another key is left alone", stored: oldKey, status: 409, called: true},
		{name: "a key the server no longer takes", stored: oldKey, status: 401, called: true},
		{name: "a server that cannot do it yet", stored: oldKey, called: true},
		{name: "a server error warns", stored: oldKey, status: 500, called: true, warned: true},
		{name: "the same key again", stored: testKey},
		{name: "nothing stored"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			if tc.stored != "" {
				if err := os.MkdirAll(filepath.Dir(storedKeyFile(t)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(storedKeyFile(t), []byte(tc.stored), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.status != 0 {
				h.api.on("DELETE /v2/me/key", func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(tc.status)
				})
			}
			h.in = testKey + "\n"
			h.ok("login", "--api-key", "-")

			calls := h.api.callsTo("DELETE /v2/me/key")
			if called := len(calls) == 1; called != tc.called || len(calls) > 1 {
				t.Fatalf("revoke calls = %+v, want called %v", calls, tc.called)
			}
			if tc.called && calls[0].Auth != "Bearer "+oldKey {
				t.Fatalf("revoked with %q, not the replaced key", calls[0].Auth)
			}
			if got := h.object()["previous_key_revoked"] == true; got != tc.revoked {
				t.Fatalf("previous_key_revoked = %v, want %v", got, tc.revoked)
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned != tc.warned {
				t.Fatalf("warned = %v, want %v\nstderr: %s", warned, tc.warned, h.stderr)
			}
			if data, _ := os.ReadFile(storedKeyFile(t)); string(data) != testKey {
				t.Fatal("the new key was not stored")
			}
			h.mustNotContain(testKey, oldKey)
		})
	}
}

func TestLoginRefusesAnOddKind(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--kind", "Claude Code!")
}

// --kind names the key a browser sign-in makes. A stored key was made
// elsewhere, so the flag would do nothing: it is refused, as --no-open is.
func TestLoginRefusesKindWithAnAPIKey(t *testing.T) {
	h := ownerHarness(t)
	h.fails(exitcode.CodeValidation, exitcode.Error, "login", "--api-key", testKey, "--kind", "codex")
}

// A dry run shows the kind it would send, guessed or given.
func TestLoginDryRunShowsTheKind(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv("CLAUDECODE", "1")
	h.ok("login", "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["kind"] != "claude" {
		t.Fatalf("dry-run payload = %v, want kind claude", payload)
	}
}
