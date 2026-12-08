package cli

import (
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

func TestServicesReadNeverShowAValue(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "services", "list", "--vault", "Team")
	l := h.list()
	if len(l) != 2 || l[0]["permissions"].(map[string]any)["allow"] != float64(3) {
		t.Fatalf("services = %v", l)
	}
	for _, it := range l {
		if _, has := it["value"]; has {
			t.Fatal("a service has a value field")
		}
	}
	h.ok("vaults", "services", "get", "svc_2")
	if got := h.object(); got["sent_as"] != "Authorization: Bearer ••••••••" || got["added_by"] != "Ada" {
		t.Fatalf("service = %v", got)
	}
	h.terminal().ok("vaults", "services", "get", "svc_2")
	if !strings.Contains(h.stdout.String(), "Sent as") || !strings.Contains(h.stdout.String(), "••••") {
		t.Fatalf("detail = %s", h.stdout)
	}
}

// The canary is a value that may appear in the request body that adds it,
// and nowhere else: not in any output, any other call, or any file.
const canary = "sk_live_CANARY_7f3a9e"

func TestServicesAddKeepsTheValueSecret(t *testing.T) {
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
			h.ok(append([]string{"vaults", "services", "add", "--vault", "Team"}, tc.args...)...)
			h.mustNotContain(canary)
			adds := h.api.callsTo("POST /v2/vaults/vlt_1/services")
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
				if c.Path != "/v2/vaults/vlt_1/services" && (strings.Contains(c.Raw, canary) || strings.Contains(c.Query, canary)) {
					t.Fatalf("the value reached %s %s", c.Method, c.Path)
				}
			}
		})
	}
}

func TestServicesAddRefusals(t *testing.T) {
	base := []string{"vaults", "services", "add", "--vault", "Team"}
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

func TestServicesAddDryRunNeverReadsTheValue(t *testing.T) {
	h := ownerHarness(t)
	h.in = canary
	h.ok("vaults", "services", "add", "--vault", "Team", "--name", "S", "--host", "h.com", "--dry-run")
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

func TestServicesRenameAndMove(t *testing.T) {
	h := ownerHarness(t)
	h.ok("vaults", "services", "rename", "svc_2", "--name", "Stripe live")
	if c := h.api.callsTo("PATCH /v2/services/svc_2"); len(c) != 1 || c[0].Body["name"] != "Stripe live" || c[0].Body["vaultId"] != nil {
		t.Fatalf("rename = %+v", c)
	}
	h.ok("vaults", "services", "move", "svc_2", "--vault", "Production")
	c := h.api.callsTo("PATCH /v2/services/svc_2")
	if len(c) != 2 || c[1].Body["vaultId"] != "vlt_2" || c[1].Body["name"] != nil {
		t.Fatalf("move = %+v", c)
	}
	h.ok("vaults", "services", "move", "svc_2", "--vault", "Production", "--dry-run")
	if len(h.api.callsTo("PATCH /v2/services/svc_2")) != 2 {
		t.Fatal("the dry run moved the service")
	}
}
