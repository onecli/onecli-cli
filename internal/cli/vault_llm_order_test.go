package cli

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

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

// restsAnswer serves the vault's rests: svc_2 rests until until.
func restsAnswer(h *harness, until string) {
	h.api.on("GET /v2/vaults/vlt_1/llm-key-rests", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []map[string]any{
			{"serviceId": "svc_2", "provider": "anthropic", "until": until, "reason": "plan_limit_reached"}}})
	})
}

func TestLlmOrderListShowsRests(t *testing.T) {
	h := llmOrderHarness(t)
	until := time.Now().Add(time.Minute).UTC().Truncate(time.Second)
	restsAnswer(h, until.Format(time.RFC3339))
	h.ok("vaults", "llm-order", "list", "--vault", "Team")
	l := decodeAs[[]map[string]any](t, h.stdout.Bytes())
	svcs := l[0]["services"].([]any)
	rest, ok := svcs[0].(map[string]any)["rest"].(map[string]any)
	if !ok || rest["until"] != until.Format(time.RFC3339) || rest["reason"] != "plan_limit_reached" {
		t.Fatalf("rest = %+v", svcs[0])
	}
	if r, ok := svcs[1].(map[string]any)["rest"]; !ok || r != nil {
		t.Fatalf("a key not resting has rest %v (present %v), want null", r, ok)
	}
	h.terminal().ok("vaults", "llm-order", "list", "--vault", "Team")
	want := restNote(llmRestOut{Until: until.Format(time.RFC3339)}, time.Now())
	if out := h.stdout.String(); !strings.Contains(out, want+" (usage limit reached)") {
		t.Fatalf("missing %q in:\n%s", want, out)
	}
}

func TestRestNoteReadsLocalTime(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)
	reason := "no_credit"
	today := now.Add(6*time.Hour + 40*time.Minute)
	if got := restNote(llmRestOut{Until: today.UTC().Format(time.RFC3339), Reason: &reason}, now); got != "resting until 15:40 (out of credit)" {
		t.Fatalf("today = %q", got)
	}
	later := now.Add(48 * time.Hour)
	if got := restNote(llmRestOut{Until: later.UTC().Format(time.RFC3339)}, now); got != "resting until Wed 23 Dec 09:00" {
		t.Fatalf("another day = %q", got)
	}
}

func TestLlmOrderListWarnsWhenRestsFail(t *testing.T) {
	h := llmOrderHarness(t)
	h.api.on("GET /v2/vaults/vlt_1/llm-key-rests", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "The gateway cannot be reached.")
	})
	h.ok("vaults", "llm-order", "list", "--vault", "Team")
	if l := decodeAs[[]llmOrderOut](t, h.stdout.Bytes()); len(l) != 1 || len(l[0].Services) != 2 || l[0].Services[0].Rest != nil {
		t.Fatalf("list = %+v", l)
	}
	if !strings.Contains(h.stderr.String(), "could not read which keys are resting") {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

func wakeHarness(t *testing.T) *harness {
	t.Helper()
	h := llmOrderHarness(t)
	for _, id := range []string{"svc_1", "svc_2"} {
		h.api.on("DELETE /v2/vaults/vlt_1/llm-key-rests/"+id, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(204)
		})
	}
	return h
}

func TestLlmOrderWakeByNameOrID(t *testing.T) {
	for _, ref := range []string{"Stripe", "svc_2"} {
		h := wakeHarness(t)
		h.ok("vaults", "llm-order", "wake", "--vault", "Team", ref)
		if c := h.api.callsTo("DELETE /v2/vaults/vlt_1/llm-key-rests/svc_2"); len(c) != 1 {
			t.Fatalf("%s: wake = %+v", ref, c)
		}
		if got := decodeAs[llmWakeOut](t, h.stdout.Bytes()); got != (llmWakeOut{ID: "svc_2", Name: "Stripe", Woken: true}) {
			t.Fatalf("answer = %+v", got)
		}
	}
	h := wakeHarness(t).terminal()
	h.ok("vaults", "llm-order", "wake", "--vault", "Team", "GitHub")
	if !strings.Contains(h.stdout.String(), "Woke GitHub. It is back in the order for the next call.") {
		t.Fatalf("text = %s", h.stdout)
	}
}

func TestLlmOrderWakeTakesALongNameAsTheServerCountsIt(t *testing.T) {
	// 128 characters, 256 bytes: a name the server takes.
	name := strings.Repeat("é", 128)
	h := wakeHarness(t)
	h.api.on("GET /v2/vaults/vlt_1/llm-key-order", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string][]api.LlmKeyOrder{"data": {{Provider: "anthropic", Services: []api.LlmKeyOrderService{
			{ID: "svc_2", Name: name, Plan: "subscription", Enabled: true},
			{ID: "svc_1", Name: "GitHub", Plan: "api_key", Enabled: true},
		}}}})
	})
	h.ok("vaults", "llm-order", "wake", "--vault", "Team", name)
	if c := h.api.callsTo("DELETE /v2/vaults/vlt_1/llm-key-rests/svc_2"); len(c) != 1 {
		t.Fatalf("wake = %+v", c)
	}
}

func TestLlmOrderSetShowsRests(t *testing.T) {
	h := llmOrderHarness(t)
	until := time.Now().Add(time.Minute).UTC().Truncate(time.Second).Format(time.RFC3339)
	restsAnswer(h, until)
	h.ok("vaults", "llm-order", "set", "--vault", "Team", "Stripe", "GitHub")
	o := decodeAs[llmOrderOut](t, h.stdout.Bytes())
	if r := o.Services[0].Rest; r == nil || r.Until != until || o.Services[1].Rest != nil {
		t.Fatalf("order = %+v", o)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr = %s", h.stderr)
	}
}

func TestLlmOrderWakeDryRunSendsNothing(t *testing.T) {
	h := wakeHarness(t)
	h.ok("vaults", "llm-order", "wake", "--vault", "Team", "Stripe", "--dry-run")
	if n := len(h.api.writes()); n != 0 {
		t.Fatalf("%d writes on a dry run", n)
	}
	call := decodeAs[struct {
		Payload llmOrderCall `json:"payload"`
	}](t, h.stdout.Bytes()).Payload
	if call.Method != "DELETE" || call.Path != "/v2/vaults/vlt_1/llm-key-rests/svc_2" {
		t.Fatalf("call = %+v", call)
	}
}

func TestLlmOrderWakeRefusals(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		code       string
		exit       int
		twoStripes bool
	}{
		{"no key", nil, exitcode.CodeUsage, exitcode.Error, false},
		{"two keys", []string{"Stripe", "GitHub"}, exitcode.CodeUsage, exitcode.Error, false},
		{"a control character", []string{"Str\x01ipe"}, exitcode.CodeValidation, exitcode.Error, false},
		{"an unknown key", []string{"Nope"}, exitcode.CodeNotFound, exitcode.NotFound, false},
		{"a shared name", []string{"Stripe"}, exitcode.CodeConflict, exitcode.Conflict, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := wakeHarness(t)
			if tc.twoStripes {
				h.api.on("GET /v2/vaults/vlt_1/llm-key-order", func(w http.ResponseWriter, _ *http.Request) {
					o := llmOrderAnswer
					o.Services = []api.LlmKeyOrderService{{ID: "svc_2", Name: "Stripe"}, {ID: "svc_3", Name: "Stripe"}}
					writeJSON(w, 200, map[string][]api.LlmKeyOrder{"data": {o}})
				})
			}
			e := h.fails(tc.code, tc.exit, append([]string{"vaults", "llm-order", "wake", "--vault", "Team"}, tc.args...)...)
			if n := len(h.api.writes()); n != 0 {
				t.Fatalf("%d writes on a refusal", n)
			}
			if strings.Contains(e.Error, "Nope") {
				t.Fatalf("the error repeats the argument: %q", e.Error)
			}
		})
	}
}

func TestLlmOrderWakeNotInOrderIsNotFound(t *testing.T) {
	h := llmOrderHarness(t)
	h.api.on("DELETE /v2/vaults/vlt_1/llm-key-rests/svc_2", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 404, "not_found", "Not an LLM key of this vault.")
	})
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "vaults", "llm-order", "wake", "--vault", "Team", "Stripe")
}
