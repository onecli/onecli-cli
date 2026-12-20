package cli

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// llmOrderAnswer is the vault Team's Anthropic key order, as the API
// answers it.
var llmOrderAnswer = api.LlmKeyOrder{Provider: "anthropic", Custom: true, Services: []api.LlmKeyOrderService{
	{ID: "svc_2", Name: "Stripe", Plan: "subscription", Shared: false, Enabled: true},
	{ID: "svc_1", Name: "GitHub", Plan: "api_key", Shared: true, Enabled: false},
}}

// decodeAs decodes JSON into T, failing the test when it does not fit.
func decodeAs[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("not the expected JSON: %v\n%s", err, raw)
	}
	return v
}

func llmOrderHarness(t *testing.T) *harness {
	t.Helper()
	h := ownerHarness(t)
	h.api.on("GET /v2/vaults/vlt_1/llm-key-order", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string][]api.LlmKeyOrder{"data": {llmOrderAnswer}})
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
	l := decodeAs[[]llmOrderOut](t, h.stdout.Bytes())
	if len(l) != 1 || l[0].Provider != "anthropic" || !l[0].Custom || len(l[0].Services) != 2 {
		t.Fatalf("list = %+v", l)
	}
	if first := l[0].Services[0]; first != (llmOrderServiceOut{ID: "svc_2", Name: "Stripe", Plan: "subscription", Enabled: true}) {
		t.Fatalf("first = %+v", first)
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
	if len(c) != 1 || !slices.Equal(decodeAs[api.LlmKeyOrderInput](t, []byte(c[0].Raw)).ServiceIDs, []string{"svc_2", "svc_1"}) {
		t.Fatalf("set = %+v", c)
	}
	if got := decodeAs[llmOrderOut](t, h.stdout.Bytes()); got.Provider != "anthropic" {
		t.Fatalf("answer = %+v", got)
	}
}

func TestLlmOrderSetDryRunSendsNothing(t *testing.T) {
	h := llmOrderHarness(t)
	h.ok("vaults", "llm-order", "set", "--vault", "Team", "GitHub", "Stripe", "--dry-run")
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes on a dry run", n)
	}
	call := decodeAs[struct {
		Payload llmOrderCall `json:"payload"`
	}](t, h.stdout.Bytes()).Payload
	if call.Method != "PUT" || call.Path != "/v2/vaults/vlt_1/llm-key-order/anthropic" ||
		call.Body == nil || !slices.Equal(call.Body.ServiceIDs, []string{"svc_1", "svc_2"}) {
		t.Fatalf("call = %+v", call)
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
	if got := decodeAs[llmOrderResetOut](t, h.stdout.Bytes()); got != (llmOrderResetOut{Provider: "anthropic", Reset: true}) {
		t.Fatalf("answer = %+v", got)
	}
}
