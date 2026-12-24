package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestMcpAppsList(t *testing.T) {
	h := ownerHarness(t)
	h.ok("mcp", "apps", "list")
	if l := h.list(); len(l) != 3 || l[0]["id"] != "chatgpt" || l[0]["allowed"] != true || l[2]["allowed"] != false {
		t.Fatalf("apps = %v", l)
	}
	h.terminal().ok("mcp", "apps", "list")
	lines := strings.Split(h.stdout.String(), "\n")
	if !strings.Contains(lines[0], "MAY CONNECT") || !strings.Contains(lines[1], "ChatGPT") || !strings.HasSuffix(lines[3], "no") {
		t.Fatalf("table = %q", h.stdout)
	}
	// mcp alone, and apps alone, print their help.
	h.ok("mcp")
	if !strings.Contains(h.stdout.String(), "onecli mcp <command>") {
		t.Fatalf("help = %s", h.stdout)
	}
	h.ok("mcp", "apps")
	if !strings.Contains(h.stdout.String(), "onecli mcp apps <command>") {
		t.Fatalf("help = %s", h.stdout)
	}
}

func TestMcpAppsAllow(t *testing.T) {
	const route = "PATCH /v2/org/mcp-apps/other"
	h := ownerHarness(t)
	h.ok("mcp", "apps", "allow", "other", "--dry-run")
	dry := decodeAs[struct {
		Payload mcpAppCall `json:"payload"`
	}](t, h.stdout.Bytes())
	if want := (mcpAppCall{Method: "PATCH", Path: "/v2/org/mcp-apps/other", Body: api.McpAppInput{Allowed: true}}); dry.Payload != want {
		t.Fatalf("dry run = %s", h.stdout)
	}
	if len(h.api.callsTo(route)) != 0 {
		t.Fatal("a dry run called")
	}
	// Nothing ends, so nothing is asked.
	h.ok("mcp", "apps", "allow", "other")
	if got := h.object(); got["id"] != "other" || got["allowed"] != true || got["ended_session_count"] != 0.0 {
		t.Fatalf("allow = %s", h.stdout)
	}
	if c := h.api.callsTo(route); len(c) != 1 || c[0].Body["allowed"] != true || len(c[0].Body) != 1 {
		t.Fatalf("calls = %+v", c)
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "mcp", "apps", "allow", "other", "--yes")
	h.terminal().ok("mcp", "apps", "allow", "other")
	if out := h.stdout.String(); !strings.Contains(out, `Allowed "Other apps" (other) to connect`) || strings.Contains(out, "Ended") {
		t.Fatalf("text = %s", out)
	}
}

// Blocking an app ends the sessions it started: it asks first, and says
// how many ended.
func TestMcpAppsBlock(t *testing.T) {
	const route = "PATCH /v2/org/mcp-apps/chatgpt"
	h := ownerHarness(t)
	e := h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "mcp", "apps", "block", "chatgpt")
	if !strings.Contains(e.Action, "--yes") {
		t.Fatalf("error = %+v", e)
	}
	h.ok("mcp", "apps", "block", "chatgpt", "--dry-run", "--yes")
	dry := decodeAs[struct {
		Description string     `json:"description"`
		Payload     mcpAppCall `json:"payload"`
	}](t, h.stdout.Bytes())
	if dry.Description != `Would stop "ChatGPT" (chatgpt) and end the agent sessions it started` {
		t.Fatalf("dry run = %s", h.stdout)
	}
	if want := (mcpAppCall{Method: "PATCH", Path: "/v2/org/mcp-apps/chatgpt", Body: api.McpAppInput{Allowed: false}}); dry.Payload != want {
		t.Fatalf("dry run = %s", h.stdout)
	}
	h.terminal().in = "n\n"
	if code := h.run("mcp", "apps", "block", "chatgpt"); code != exitcode.Error || !strings.Contains(h.stderr.String(), "cancelled") {
		t.Fatalf("no: exit %d, stderr %s", code, h.stderr)
	}
	if q := h.stderr.String(); !strings.Contains(q, `Block "ChatGPT" (chatgpt)? Every agent session it started in your organization ends at once.`) {
		t.Fatalf("question = %q", q)
	}
	if len(h.api.callsTo(route)) != 0 {
		t.Fatal("blocked without a yes")
	}
	h.in = "y\n"
	h.ok("mcp", "apps", "block", "chatgpt")
	if out := h.stdout.String(); !strings.Contains(out, `Blocked "ChatGPT" (chatgpt)`) || !strings.Contains(out, "Ended 2 agent sessions it had started.") {
		t.Fatalf("text = %s", out)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	h.ok("mcp", "apps", "block", "chatgpt", "--yes")
	if got := h.object(); got["allowed"] != false || got["ended_session_count"] != 2.0 {
		t.Fatalf("block = %s", h.stdout)
	}
	if c := h.api.callsTo(route); len(c) != 2 || c[1].Body["allowed"] != false {
		t.Fatalf("calls = %+v", c)
	}
}

// The apps are the API's own list, so one it does not list is never sent
// a change, and the error names the ones it has without repeating what
// may be a secret.
func TestMcpAppsRefuseAnUnknownApp(t *testing.T) {
	h := ownerHarness(t)
	for _, verb := range []string{"allow", "block"} {
		e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "mcp", "apps", verb, "slack", "--dry-run")
		if e.Error != "no chat app has this id" || e.Action != "use one of: chatgpt, claude, other" {
			t.Fatalf("%s: %+v", verb, e)
		}
		h.fails(exitcode.CodeUsage, exitcode.Error, "mcp", "apps", verb)
	}
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "mcp", "apps", "block", canary, "--yes")
	h.mustNotContain(canary)
	for _, c := range h.api.allCalls() {
		if c.Method != http.MethodGet || c.Path != "/v2/org/mcp-apps" {
			t.Fatalf("called %s %s", c.Method, c.Path)
		}
	}
}

// Only an admin changes a switch. The refusal of a member keeps the
// server's words and says who can.
func TestMcpAppsSayOnlyAnAdminCanChangeOne(t *testing.T) {
	h := ownerHarness(t)
	h.api.on("PATCH /v2/org/mcp-apps/chatgpt", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "Insufficient permissions")
	})
	e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "mcp", "apps", "block", "chatgpt", "--yes")
	if e.Error != "Insufficient permissions" || !strings.Contains(e.Action, "only an admin can change which chat apps may connect") {
		t.Fatalf("error = %+v", e)
	}
	// A device that only starts sessions is told that, not this.
	h.api.on("PATCH /v2/org/mcp-apps/claude", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 403, "forbidden", "No.", map[string]string{"issue": issueIdentityNotAllowed})
	})
	if e := h.fails(exitcode.CodeForbidden, exitcode.Forbidden, "mcp", "apps", "allow", "claude"); e.Action != actionManageAsPerson {
		t.Fatalf("error = %+v", e)
	}
}
