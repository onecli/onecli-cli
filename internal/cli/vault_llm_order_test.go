package cli

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// llmOrderAnswer is the vault Team's Anthropic key order, as the API
// answers it.
var llmOrderAnswer = map[string]any{"provider": "anthropic", "custom": true, "services": []any{
	map[string]any{"id": "svc_2", "name": "Stripe", "plan": "subscription", "shared": false, "enabled": true},
	map[string]any{"id": "svc_1", "name": "GitHub", "plan": "api_key", "shared": true, "enabled": false},
}}

func llmOrderHarness(t *testing.T) *harness {
	t.Helper()
	h := ownerHarness(t)
	h.api.on("GET /v2/vaults/vlt_1/llm-key-order", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []any{llmOrderAnswer}})
	})
	h.api.on("PUT /v2/vaults/vlt_1/llm-key-order/anthropic", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, llmOrderAnswer)
	})
	h.api.on("DELETE /v2/vaults/vlt_1/llm-key-order/anthropic", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(204)
	})
	return h
}

func TestLlmOrderList(t *testing.T) {
	h := llmOrderHarness(t)
	h.ok("vaults", "llm-order", "list", "--vault", "Team")
	l := h.list()
	if len(l) != 1 || l[0]["provider"] != "anthropic" || l[0]["custom"] != true {
		t.Fatalf("list = %v", l)
	}
	first := l[0]["services"].([]any)[0].(map[string]any)
	if first["id"] != "svc_2" || first["plan"] != "subscription" || first["shared"] != false || first["enabled"] != true {
		t.Fatalf("first = %v", first)
	}
	h.terminal().ok("vaults", "llm-order", "list", "--vault", "Team")
	out := h.stdout.String()
	for _, want := range []string{"Anthropic", "custom order", "1. Stripe  Subscription", "2. GitHub  API key", "shared, off"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestLlmOrderSetResolvesNames(t *testing.T) {
	h := llmOrderHarness(t)
	h.ok("vaults", "llm-order", "set", "--vault", "Team", "Stripe", "svc_1")
	c := h.api.callsTo("PUT /v2/vaults/vlt_1/llm-key-order/anthropic")
	if len(c) != 1 || !reflect.DeepEqual(c[0].Body["serviceIds"], []any{"svc_2", "svc_1"}) {
		t.Fatalf("set = %+v", c)
	}
	if got := h.object(); got["provider"] != "anthropic" {
		t.Fatalf("answer = %v", got)
	}
}

func TestLlmOrderSetDryRunSendsNothing(t *testing.T) {
	h := llmOrderHarness(t)
	h.ok("vaults", "llm-order", "set", "--vault", "Team", "GitHub", "Stripe", "--dry-run")
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes on a dry run", n)
	}
	body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
	if !reflect.DeepEqual(body["serviceIds"], []any{"svc_1", "svc_2"}) {
		t.Fatalf("body = %v", body)
	}
}

func TestLlmOrderSetRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"no service", nil, exitcode.CodeUsage},
		{"a key named twice", []string{"Stripe", "svc_2"}, exitcode.CodeValidation},
		{"an unknown provider", []string{"Stripe", "--provider", "openai"}, exitcode.CodeValidation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := llmOrderHarness(t)
			h.fails(tc.code, exitcode.Error, append([]string{"vaults", "llm-order", "set", "--vault", "Team"}, tc.args...)...)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes on a refusal", n)
			}
		})
	}
}

func TestLlmOrderSetConflictSaysToListAgain(t *testing.T) {
	h := llmOrderHarness(t)
	h.api.on("PUT /v2/vaults/vlt_1/llm-key-order/anthropic", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 409, "conflict", "The vault's keys changed. Reload and try again.")
	})
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "vaults", "llm-order", "set", "--vault", "Team", "Stripe")
	if !strings.Contains(e.Action, "onecli vaults llm-order list") {
		t.Fatalf("action = %q", e.Action)
	}
}

func TestLlmOrderResetAsksFirst(t *testing.T) {
	h := llmOrderHarness(t).terminal()
	h.in = "n\n"
	h.run("vaults", "llm-order", "reset", "--vault", "Team")
	if !strings.Contains(h.stderr.String(), "back in the default order?") {
		t.Fatalf("question = %s", h.stderr)
	}
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes after no", n)
	}

	// Where no one can be asked, it needs --yes.
	h = llmOrderHarness(t)
	h.fails(exitcode.CodeConfirmationRequired, exitcode.Error, "vaults", "llm-order", "reset", "--vault", "Team")
	h.ok("vaults", "llm-order", "reset", "--vault", "Team", "--dry-run")
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes before --yes", n)
	}
	h.ok("vaults", "llm-order", "reset", "--vault", "Team", "--yes")
	if c := h.api.callsTo("DELETE /v2/vaults/vlt_1/llm-key-order/anthropic"); len(c) != 1 {
		t.Fatalf("reset = %+v", c)
	}
	if got := h.object(); got["reset"] != true || got["provider"] != "anthropic" {
		t.Fatalf("answer = %v", got)
	}
}
