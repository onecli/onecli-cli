package cli

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

func TestServicesWalksEveryPage(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("services")
	list := h.list()
	if len(list) != 2 || list[0]["id"] != "svc_1" || list[0]["app"] != "github" || list[1]["id"] != "svc_2" {
		t.Fatalf("services = %v", list)
	}
	// Every key is snake_case, like every command's.
	want := []string{"allows", "app", "example", "hosts", "id", "kind", "name", "needs_approval", "state"}
	if got := slices.Sorted(maps.Keys(list[0])); !slices.Equal(got, want) {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	if list[0]["needs_approval"] != false || list[1]["needs_approval"] != true {
		t.Fatalf("needs_approval = %v, %v", list[0]["needs_approval"], list[1]["needs_approval"])
	}
	calls := h.api.callsTo("GET /v2/agent-sessions/me/services")
	if len(calls) != 2 || !strings.Contains(calls[1].Query, "cursor=c2") {
		t.Fatalf("calls = %+v", calls)
	}
}

// The table shows each id: it is what exec --service-id takes.
func TestServicesTableShowsEachID(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t).terminal()
	h.ok("services")
	out := h.stdout.String()
	for _, want := range []string{"GitHub", "svc_1", "svc_2", "api.github.com"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the table lacks %q:\n%s", want, out)
		}
	}
}

func TestServicesStopsAnEndlessCursor(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.api.on("GET /v2/agent-sessions/me/services", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": "again"})
	})
	if h.run("services") == 0 {
		t.Fatal("an endless list did not stop")
	}
}

// Two accounts of one app are two rows of the same app: each row has the
// account's name next to the id that picks it.
func TestServicesTellsTwoAccountsOfOneAppApart(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	gmail := func(id, name string) map[string]any {
		return map[string]any{"id": id, "kind": "app", "name": name, "app": "gmail", "hosts": []string{"gmail.googleapis.com"},
			"allows": []string{"read"}, "needsApproval": false, "state": "working", "example": nil}
	}
	h.api.on("GET /v2/agent-sessions/me/services", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []any{gmail("svc_work", "sam@acme.com"), gmail("svc_home", "sam@example.org")}, "nextCursor": nil})
	})
	h.ok("services")
	list := h.list()
	if len(list) != 2 || list[0]["name"] != "sam@acme.com" || list[0]["id"] != "svc_work" || list[0]["app"] != "gmail" ||
		list[1]["name"] != "sam@example.org" || list[1]["id"] != "svc_home" || list[1]["app"] != "gmail" {
		t.Fatalf("services = %v", list)
	}
	h.terminal().ok("services")
	for _, want := range [][]string{{"sam@acme.com", "svc_work", "gmail"}, {"sam@example.org", "svc_home", "gmail"}} {
		found := false
		for line := range strings.Lines(h.stdout.String()) {
			cells := strings.Fields(line)
			found = found || (len(cells) > 3 && cells[0] == want[0] && cells[1] == want[1] && cells[3] == want[2])
		}
		if !found {
			t.Fatalf("no row %v:\n%s", want, h.stdout)
		}
	}
}
