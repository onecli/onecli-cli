package cli

import (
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
