package cli

import (
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

func TestStatus(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, dir string)
		code   string
		exit   int
		source string
	}{
		{name: "from agent.env", setup: func(t *testing.T, dir string) { writeEnvFile(t, dir) }, source: "agent.env"},
		{name: "from the variable", setup: func(t *testing.T, _ string) { t.Setenv(sessionenv.TokenVar, testToken) }, source: "ONECLI_AGENT_TOKEN"},
		{name: "not connected", setup: func(*testing.T, string) {}, code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
		{name: "session ended", setup: func(t *testing.T, _ string) { t.Setenv(sessionenv.TokenVar, "oc_agent_ended") },
			code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			tc.setup(t, dir)
			h := newHarness(t)
			if tc.code != "" {
				e := h.fails(tc.code, tc.exit, "status")
				if !strings.Contains(e.Action, "onecli signup --computer agent") {
					t.Fatalf("action = %q", e.Action)
				}
				return
			}
			h.ok("status")
			res := h.object()
			if res["session_id"] != "ses_1" || res["vault_name"] != "Team" || res["token_source"] != tc.source ||
				res["gateway"] != "http://gw.example.com:10255" {
				t.Fatalf("status = %v", res)
			}
			h.mustNotContain(testToken)
		})
	}
}

func TestStatusFields(t *testing.T) {
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h := newHarness(t)
	h.ok("status", "--fields", "vault_id,name")
	if got := strings.TrimSpace(h.stdout.String()); got != `{"vault_id":"vlt_1","name":"linux-ab12"}` {
		t.Fatalf("fields = %s", got)
	}
}

// selfAnswer is what GET /v2/agent-sessions/me answers, with extra on top.
func selfAnswer(extra map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		self := map[string]any{
			"id": "ses_1", "name": "linux-ab12", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
			"expiresAt": nil,
			"gateway":   map[string]any{"address": "gw.example.com:10255", "scheme": "http"},
		}
		maps.Copy(self, extra)
		writeJSON(w, 200, self)
	}
}

const (
	testApproveURL  = "https://app.example.com/approve/vlt_1/ses_1"
	localApproveURL = "http://[::1]:10254/approve/vlt_1/ses-1"
	lanApproveURL   = "http://onecli.lan:10254/approve/vlt_1/ses_1"
	// An install set up long ago spells its address its own way.
	spelledApproveURL = "HTTPS://OneCLI.Example.com:443/onecli/approve/vlt_1/ses_1"
	// The page a later API may name instead, with a query.
	movedApproveURL = "https://app.example.com/o/org_1/v/vlt_1/sessions?open=ses_1"
)

// The approve link is printed when the API sends one a person can open,
// and nothing new is printed when it does not: an older API sends none.
// The skill has an agent open the link, so one holding a character a shell
// acts on is not printed either. Which page it names is not checked.
func TestStatusApproveURL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]any
		want  string // approve_url, "" when the answer has none
		row   string // the link as the terminal row shows it
	}{
		{name: "sent", extra: map[string]any{"approveUrl": testApproveURL}, want: testApproveURL, row: testApproveURL},
		{name: "local dashboard", extra: map[string]any{"approveUrl": localApproveURL}, want: localApproveURL, row: localApproveURL},
		{name: "an address spelled its own way", extra: map[string]any{"approveUrl": spelledApproveURL},
			want: spelledApproveURL, row: spelledApproveURL},
		{name: "another page", extra: map[string]any{"approveUrl": movedApproveURL}, want: movedApproveURL, row: movedApproveURL},
		{name: "shell substitution", extra: map[string]any{"approveUrl": testApproveURL + "$(example)"}},
		{name: "a second parameter", extra: map[string]any{"approveUrl": movedApproveURL + "&next=other"}},
		{name: "a percent sign", extra: map[string]any{"approveUrl": testApproveURL + "%PATH%"}},
		{name: "a fragment", extra: map[string]any{"approveUrl": testApproveURL + "#top"}},
		{name: "a space", extra: map[string]any{"approveUrl": testApproveURL + " example"}},
		{name: "user info", extra: map[string]any{"approveUrl": "https://user@app.example.com/approve/vlt_1/ses_1"}},
		{name: "no path", extra: map[string]any{"approveUrl": "https://app.example.com"}},
		{name: "an older API sends none"},
		{name: "empty", extra: map[string]any{"approveUrl": ""}},
		{name: "not a web link", extra: map[string]any{"approveUrl": "javascript:alert(1)"}},
		{name: "http to a self-hosted dashboard", extra: map[string]any{"approveUrl": lanApproveURL}, want: lanApproveURL, row: lanApproveURL},
		{name: "a file", extra: map[string]any{"approveUrl": "file:///etc/passwd"}},
		{name: "no host", extra: map[string]any{"approveUrl": "https:///approve/vlt_1"}},
		{name: "a character that reorders text",
			extra: map[string]any{"approveUrl": "https://app.example.com/approve/vlt_1/\u202eses_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Run("json", func(t *testing.T) {
				sessionHome(t)
				t.Setenv(sessionenv.TokenVar, testToken)
				h := newHarness(t)
				h.api.on("GET /v2/agent-sessions/me", selfAnswer(tc.extra))
				h.ok("status")
				res := h.object()
				got, has := res["approve_url"]
				if has != (tc.want != "") || (has && got != tc.want) {
					t.Fatalf("approve_url = %v (present: %t), want %q", got, has, tc.want)
				}
				if _, ok := res["approveUrl"]; ok {
					t.Fatalf("status printed the API's key: %v", res)
				}
			})
			t.Run("terminal", func(t *testing.T) {
				sessionHome(t)
				t.Setenv(sessionenv.TokenVar, testToken)
				h := newHarness(t).terminal()
				h.api.on("GET /v2/agent-sessions/me", selfAnswer(tc.extra))
				h.ok("status")
				out := h.stdout.String()
				if tc.row == "" {
					if strings.Contains(out, "Approve") {
						t.Fatalf("status has an approve row with no link:\n%s", out)
					}
					return
				}
				if !strings.Contains(out, "Approve at  "+tc.row+"\n") {
					t.Fatalf("status has no approve row for %q:\n%s", tc.row, out)
				}
			})
		})
	}
}

// Against an API that sends no approve link, status reads at a terminal as
// it did before there was one: every row, in its order and its column.
func TestStatusTextWithNoApproveLink(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t).terminal()
	h.api.on("GET /v2/agent-sessions/me", selfAnswer(nil))
	h.ok("status")
	const want = `Session     linux-ab12
Session id  ses_1
Vault       Team
Vault id    vlt_1
Gateway     http://gw.example.com:10255
Ends        -
Token       ONECLI_AGENT_TOKEN
`
	if got := h.stdout.String(); got != want {
		t.Fatalf("status reads:\n%q\nwant:\n%q", got, want)
	}
}
