package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// Every owner command needs a key, and says how to get one.
func TestOwnerCommandsNeedASignIn(t *testing.T) {
	for _, args := range [][]string{
		{"whoami"},
		{"vaults", "list"},
		{"vaults", "get", "Team"},
		{"vaults", "create", "--name", "X"},
		{"vaults", "delete", "vlt_2", "--yes"},
		{"vaults", "services", "list", "--vault", "Team"},
		{"vaults", "services", "add", "--vault", "Team", "--provider", "openai"},
		{"sessions", "list"},
		{"sessions", "end", "ses_1", "--yes"},
		{"sessions", "create", "--vault", "Team", "--services", "all"},
		{"keys", "list"},
		{"keys", "revoke", "key_1", "--yes"},
		{"mcp", "apps", "list"},
		{"mcp", "apps", "block", "chatgpt", "--yes"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := ownerHarness(t)
			h.key = ""
			e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, args...)
			if e.Action != actionSignIn {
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
	if len(l) != 4 || l[0]["id"] != "vlt_1" || l[0]["service_count"] != float64(2) || l[1]["member_count"] != float64(3) {
		t.Fatalf("vaults = %v", l)
	}

	h.ok("vaults", "list", "--fields", "id,name")
	if got := strings.TrimSpace(h.stdout.String()); !strings.HasPrefix(got, `[{"id":"vlt_1","name":"Team"},`) {
		t.Fatalf("fields = %s", got)
	}

	h.terminal().ok("vaults", "list")
	lines := strings.Split(h.stdout.String(), "\n")
	if !strings.HasPrefix(lines[0], "NAME") || !strings.Contains(lines[0], "SERVICES") || !strings.Contains(lines[1], "Team") {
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

// A vault carries its own MCP address. An older API sends none: then
// there is no key in the JSON and no line for a person.
func TestVaultsShowTheirMcpAddress(t *testing.T) {
	const address = "https://mcp.example.com/mcp/vlt_1"
	h := ownerHarness(t)
	h.ok("vaults", "list")
	l := h.list()
	if _, has := l[1]["mcp_url"]; l[0]["mcp_url"] != address || has {
		t.Fatalf("vaults = %v", l)
	}
	h.ok("vaults", "get", "Team")
	if got := h.object(); got["mcp_url"] != address {
		t.Fatalf("get = %v", got)
	}
	h.terminal().ok("vaults", "get", "Team")
	if out := h.stdout.String(); !strings.Contains(out, "MCP address  "+address) {
		t.Fatalf("detail:\n%s", out)
	}
	h.ok("vaults", "get", "Production")
	if out := h.stdout.String(); strings.Contains(out, "MCP") {
		t.Fatalf("an older API's vault shows an address:\n%s", out)
	}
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

// A vault says whether its reader may change it. Renaming or deleting one
// they can only use is refused by the server, and the CLI says who can.
func TestAVaultYouCanUseAndNotManage(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "list")
	l := h.list()
	if l[0]["can_manage"] != true || l[2]["can_manage"] != false {
		t.Fatalf("can_manage = %v, %v", l[0]["can_manage"], l[2]["can_manage"])
	}
	h.terminal().ok("vaults", "list")
	if !strings.Contains(h.stdout.String(), "YOU MANAGE") {
		t.Fatalf("no column:\n%s", h.stdout)
	}
	h = ownerHarness(t)
	h.ok("vaults", "get", "vlt_3")
	if h.object()["can_manage"] != false {
		t.Fatalf("get = %s", h.stdout)
	}
	refuse := bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "You cannot change this vault.")
	})
	for _, id := range []string{"vlt_1", "vlt_3"} {
		h.api.on("PATCH /v2/vaults/"+id, refuse)
		h.api.on("DELETE /v2/vaults/"+id, refuse)
	}
	for _, args := range [][]string{{"vaults", "rename", "vlt_3", "--name", "Mine"}, {"vaults", "delete", "vlt_3", "--yes"}} {
		e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, args...)
		if e.Error != "You cannot change this vault." || !strings.Contains(e.Action, "a person who manages it") {
			t.Fatalf("%v: error %q, action %q", args, e.Error, e.Action)
		}
	}
	// A vault they manage, refused for another reason: no such advice.
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "vaults", "rename", "vlt_1", "--name", "Mine"); strings.Contains(e.Action, "manages") {
		t.Fatalf("action %q", e.Action)
	}
}

func TestVaultsDeleteSaysWhatGoes(t *testing.T) {
	h := ownerHarness(t).terminal()
	h.in = "n\n"
	h.run("vaults", "delete", "Team")
	if !strings.Contains(h.stderr.String(), `Delete vault "Team" with its 2 services, and end its 1 agent session?`) {
		t.Fatalf("question = %s", h.stderr)
	}
	// The server's refusal reaches the person.
	h.api.on("DELETE /v2/vaults/vlt_1", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "Only a person who manages this vault can delete it.")
	})
	h.in = "y\n"
	h.run("vaults", "delete", "Team")
	if !strings.Contains(h.stderr.String(), "✗ Only a person who manages this vault can delete it.") {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

// ---- login, logout ----
