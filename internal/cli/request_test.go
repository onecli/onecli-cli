package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const routeAsk = "POST /v2/access-requests"

// accessRequest is an access request as the API answers it.
func accessRequest(status string, more map[string]any) map[string]any {
	r := map[string]any{"id": "req_1", "vaultId": "vlt_1", "sessionId": "ses_1", "sessionName": "linux-ab12", "kind": "service",
		"service": nil, "wanted": nil, "moreSeconds": nil, "reason": nil, "status": status,
		"url": "https://app.example.com/v/vlt_1?request=req_1", "createdAt": "2026-12-01T10:00:00Z",
		"expiresAt": "2026-12-01T10:15:00Z", "decidedAt": nil}
	for k, v := range more {
		r[k] = v
	}
	return r
}

// requestFlow answers the ask with a pending request, then each read with
// the next of states (the last one for good).
func requestFlow(h *harness, more map[string]any, states ...string) {
	h.api.on(routeAsk, session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, accessRequest("pending", more))
	}))
	reads := 0
	h.api.on("GET /v2/access-requests/req_1", session(func(w http.ResponseWriter, _ *http.Request) {
		state := states[min(reads, len(states)-1)]
		reads++
		writeJSON(w, 200, accessRequest(state, more))
	}))
}

// request asks, shows the link on stderr, and waits for the answer.
func TestRequestAsksAndWaitsForTheAnswer(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		more   map[string]any
		body   map[string]any
		states []string
		code   string
		exit   int
		says   string
	}{
		{name: "a service in the vault", args: []string{"request", "svc_2", "--reason", "to read invoices"},
			more:   map[string]any{"service": map[string]any{"id": "svc_2", "kind": "api_key", "name": "Stripe", "app": nil}},
			body:   map[string]any{"service": "svc_2", "reason": "to read invoices"},
			states: []string{"pending", "pending", "allowed"}, says: `this session can now use "Stripe"`},
		{name: "an app the vault lacks", args: []string{"request", "github"},
			more: map[string]any{"wanted": "github"}, body: map[string]any{"service": "github"},
			states: []string{"allowed"}, says: "this session can now use github"},
		{name: "the least more time", args: []string{"request", "--more-time", "1m"},
			more: map[string]any{"kind": "time", "moreSeconds": 60}, body: map[string]any{"moreSeconds": 60.0},
			states: []string{"allowed"}, says: "end date moved forward"},
		{name: "more time", args: []string{"request", "--more-time", "2h"},
			more: map[string]any{"kind": "time", "moreSeconds": 7200}, body: map[string]any{"moreSeconds": 7200.0},
			states: []string{"allowed"}, says: "end date moved forward"},
		{name: "denied", args: []string{"request", "github"}, more: map[string]any{"wanted": "github"},
			body: map[string]any{"service": "github"}, states: []string{"denied"},
			code: exitcode.CodeAccessDenied, exit: exitcode.Forbidden, says: "did not allow github"},
		{name: "nobody answered", args: []string{"request", "github"}, more: map[string]any{"wanted": "github"},
			body: map[string]any{"service": "github"}, states: []string{"pending", "expired"},
			code: exitcode.CodeExpired, exit: exitcode.Error, says: "nobody answered"},
		{name: "still waiting at the timeout", args: []string{"request", "github", "--timeout", "12s"}, more: map[string]any{"wanted": "github"},
			body: map[string]any{"service": "github"}, states: []string{"pending"},
			code: exitcode.CodeExpired, exit: exitcode.Error, says: "has not answered yet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			requestFlow(h, tc.more, tc.states...)
			if tc.code != "" {
				e := h.fails(tc.code, tc.exit, tc.args...)
				if !strings.Contains(e.Error, tc.says) || e.Action == "" {
					t.Fatalf("error = %+v", e)
				}
			} else {
				h.ok(tc.args...)
				res := h.object()
				if res["status"] != "allowed" || res["id"] != "req_1" || !strings.Contains(res["message"].(string), tc.says) {
					t.Fatalf("result = %v", res)
				}
			}
			asks := h.api.callsTo(routeAsk)
			if len(asks) != 1 || string(mustJSON(t, asks[0].Body)) != string(mustJSON(t, tc.body)) {
				t.Fatalf("asked %+v, want the body %v", asks, tc.body)
			}
			// The link is shown while it waits: one JSON line on stderr.
			var waiting requestResult
			first := strings.SplitN(h.stderr.String(), "\n", 2)[0]
			if err := json.Unmarshal([]byte(first), &waiting); err != nil || waiting.Status != "pending" ||
				waiting.URL != "https://app.example.com/v/vlt_1?request=req_1" {
				t.Fatalf("the link is not shown while waiting: %q", h.stderr)
			}
			for _, d := range h.slept {
				if d != requestPollEvery {
					t.Fatalf("slept %v between reads", h.slept)
				}
			}
			h.mustNotContain(testToken)
		})
	}
}

// With --no-wait it prints the pending request and its link at once. An
// answer the server already has (the same thing asked twice) is not
// waited for either.
func TestRequestNoWaitAndAnAnswerAlreadyThere(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	requestFlow(h, map[string]any{"wanted": "github"}, "allowed")
	h.ok("request", "github", "--no-wait")
	res := h.object()
	if res["status"] != "pending" || res["service"] != "github" || res["url"] != "https://app.example.com/v/vlt_1?request=req_1" {
		t.Fatalf("result = %v", res)
	}
	if len(h.slept) != 0 || len(h.api.callsTo("GET /v2/access-requests/req_1")) != 0 {
		t.Fatal("--no-wait waited")
	}

	h.api.on(routeAsk, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, accessRequest("allowed", map[string]any{"wanted": "github"}))
	})
	h.ok("request", "github")
	if h.object()["status"] != "allowed" || len(h.slept) != 0 {
		t.Fatalf("an answered request was waited for: %s", h.stdout)
	}
}

func TestRequestShowsAPersonPlainWords(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t).terminal()
	requestFlow(h, map[string]any{"wanted": "github"}, "allowed")
	h.ok("request", "github")
	if !strings.Contains(h.stderr.String(), "https://app.example.com/v/vlt_1?request=req_1") || strings.Contains(h.stderr.String(), `"url"`) {
		t.Fatalf("stderr = %q", h.stderr)
	}
	if !strings.Contains(h.stdout.String(), "✓ Allowed: this session can now use github") {
		t.Fatalf("stdout = %q", h.stdout)
	}
}

func TestRequestRefusals(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code string
		exit int
	}{
		{"nothing asked for", []string{"request"}, exitcode.CodeValidation, exitcode.Error},
		{"a service and more time", []string{"request", "github", "--more-time", "2h"}, exitcode.CodeValidation, exitcode.Error},
		{"not a service word", []string{"request", "git hub"}, exitcode.CodeValidation, exitcode.Error},
		{"a url", []string{"request", "https://api.github.com/user"}, exitcode.CodeValidation, exitcode.Error},
		{"too little time", []string{"request", "--more-time", "59s"}, exitcode.CodeValidation, exitcode.Error},
		{"too much time", []string{"request", "--more-time", "2161h"}, exitcode.CodeValidation, exitcode.Error},
		{"not a length of time", []string{"request", "--more-time", "soon"}, exitcode.CodeValidation, exitcode.Error},
		{"a reason too long", []string{"request", "github", "--reason", strings.Repeat("x", 501)}, exitcode.CodeValidation, exitcode.Error},
		{"two services", []string{"request", "github", "gmail"}, exitcode.CodeUsage, exitcode.Error},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			h.fails(tc.code, tc.exit, tc.args...)
			if n := len(h.api.allCalls()); n != 0 {
				t.Fatalf("%d calls before the refusal", n)
			}
		})
	}
	t.Run("no session here", func(t *testing.T) {
		sessionHome(t)
		newHarness(t).fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "request", "github")
	})
	t.Run("the server refuses", func(t *testing.T) {
		sessionHome(t)
		t.Setenv(sessionenv.TokenVar, testToken)
		h := newHarness(t)
		h.api.on(routeAsk, func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 422, "validation_failed", "This session has no end date: there is nothing to extend.")
		})
		e := h.fails(exitcode.CodeValidation, exitcode.Error, "request", "--more-time", "2h")
		if !strings.Contains(e.Error, "nothing to extend") {
			t.Fatalf("error = %+v", e)
		}
	})
}

func TestRequestDryRunSendsNothing(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.ok("request", "--more-time", "1d", "--dry-run")
	body := h.object()["payload"].(map[string]any)["body"].(map[string]any)
	if body["moreSeconds"] != 86400.0 {
		t.Fatalf("dry run = %s", h.stdout)
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("a dry run made %d calls", n)
	}
}

// A wait can last hours. A lost connection in the middle is not an answer:
// the wait goes on until its own deadline, and says once that it is
// trying again.
func TestRequestWaitRidesOutALostConnection(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	requestFlow(h, map[string]any{"wanted": "github"}, "allowed")
	answer := h.api.handlers["GET /v2/access-requests/req_1"]
	var reads atomic.Int32
	h.api.on("GET /v2/access-requests/req_1", func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) <= 2 {
			// The connection drops with no answer.
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		answer(w, r)
	})
	h.ok("request", "github")
	if res := h.object(); res["status"] != "allowed" {
		t.Fatalf("result = %v", res)
	}
	if n := strings.Count(h.stderr.String(), "trying again"); n != 1 {
		t.Fatalf("said it is trying again %d times: %q", n, h.stderr)
	}
}
