package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const routeCheck = "POST /v2/agent-sessions/me/check"

func TestCheck(t *testing.T) {
	cases := []struct {
		name, method, url string
		handler           http.HandlerFunc
		decision          string
		code              string
		refusal           string
		noCall            bool
	}{
		{name: "allowed", method: "get", url: "https://api.github.com/user", decision: "allowed"},
		{name: "refused by a usage limit keeps the code", method: "GET", url: "https://api.github.com/user",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "blocked", "reason": "The monthly limit is used up.", "code": "limit_used_up"})
			}, decision: "blocked", refusal: "limit_used_up"},
		{name: "a service of the vault this session lacks", method: "GET", url: "https://api.stripe.com/v1/charges",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "no_service", "service": map[string]any{"id": "svc_2"},
					"reason": "The vault has a service for this host, and this session does not include it.", "code": "not_in_session"})
			}, decision: "no_service", refusal: "not_in_session"},
		{name: "in the session with no permission set: nothing to ask for", method: "GET", url: "https://api.resend.com/emails",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "no_service", "service": map[string]any{"id": "svc_3", "kind": "api_key"},
					"reason": "This agent session includes a service for this host, but what agents may do with it is not set. Ask your person to set it. The request would be sent with no credential.",
					"code":   "permission_not_set"})
			}, decision: "no_service", refusal: "permission_not_set"},
		{name: "in the session and set to never: nothing to ask for", method: "GET", url: "https://api.resend.com/emails",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "no_service", "service": map[string]any{"id": "svc_3"},
					"reason": "This agent session includes a service for this host, but this vault is set to never give it to agents. Only your person can change that. The request would be sent with no credential.",
					"code":   "permission_never"})
			}, decision: "no_service", refusal: "permission_never"},
		{name: "nothing in the vault", method: "GET", url: "https://api.example.org/x",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 200, map[string]any{"decision": "no_service", "service": nil, "reason": "The vault has nothing for this host."})
			}, decision: "no_service"},
		{name: "bad method", method: "G E T", url: "https://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "long method", method: strings.Repeat("A", 17), url: "https://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "bad url", method: "GET", url: "ftp://x.com", code: exitcode.CodeValidation, noCall: true},
		{name: "unknown is never allowed", method: "GET", url: "https://x.com",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeJSON(w, 503, map[string]any{"decision": "unknown", "reason": "The gateway did not answer."})
			}, decision: "unknown", code: exitcode.CodeUnavailable},
		{name: "a gateway that refuses the question is the gateway's problem", method: "GET", url: "https://x.com",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				writeV2Error(w, 503, "unknown", "The gateway refused the question.")
			}, decision: "unknown", code: exitcode.CodeUnavailable},
		{name: "throttled", method: "GET", url: "https://x.com",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "7")
				writeV2Error(w, 429, "rate_limited", "Too many checks.")
			}, code: exitcode.CodeRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			if tc.handler != nil {
				h.api.on(routeCheck, tc.handler)
			}
			if tc.code != "" {
				e := h.fails(tc.code, exitcode.Error, "check", tc.method, tc.url)
				if tc.code == exitcode.CodeRateLimited && !strings.Contains(e.Action, "7 seconds") {
					t.Fatalf("action = %q", e.Action)
				}
			} else {
				h.ok("check", tc.method, tc.url)
			}
			if tc.decision != "" {
				res := h.object()
				if res["decision"] != tc.decision {
					t.Fatalf("result = %v", res)
				}
				if got, _ := res["code"].(string); got != tc.refusal {
					t.Fatalf("code = %q, want %q", got, tc.refusal)
				}
				if _, ok := res["next"]; ok {
					t.Fatalf("the answer has a next command: %v", res)
				}
			}
			calls := h.api.callsTo(routeCheck)
			if tc.noCall {
				if len(calls) != 0 {
					t.Fatal("checked a call that failed validation")
				}
				return
			}
			if len(calls) != 1 || calls[0].Body["method"] != strings.ToUpper(tc.method) {
				t.Fatalf("calls = %+v", calls)
			}
		})
	}
}

func TestCheckServiceID(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string // the body's serviceId, "" when it has none
		bad  bool
	}{
		{name: "not given: no serviceId"},
		{name: "given: sent", args: []string{"--service-id", "svc_1"}, want: "svc_1"},
		{name: "a slash", args: []string{"--service-id", "svc/1"}, bad: true},
		{name: "longer than 64", args: []string{"--service-id", strings.Repeat("a", 65)}, bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			args := append([]string{"check", "GET", "https://api.github.com/user"}, tc.args...)
			if tc.bad {
				h.fails(exitcode.CodeValidation, exitcode.Error, args...)
				if len(h.api.callsTo(routeCheck)) != 0 {
					t.Fatal("checked a call that failed validation")
				}
				return
			}
			h.ok(args...)
			calls := h.api.callsTo(routeCheck)
			if len(calls) != 1 {
				t.Fatalf("calls = %+v", calls)
			}
			got, has := calls[0].Body["serviceId"].(string)
			if has != (tc.want != "") || got != tc.want {
				t.Fatalf("body = %v, want serviceId %q", calls[0].Body, tc.want)
			}
		})
	}
}

// check passes on the link a person opens to fix the call, and the app
// it is for, and shows both to a person.
func TestCheckShowsTheLinkAndTheApp(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.api.on(routeCheck, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"decision": "no_service", "reason": "None.", "code": "not_in_session",
			"app": map[string]any{"id": "gmail", "name": "Gmail"}, "url": testAddLink})
	})
	h.ok("check", "GET", "https://gmail.googleapis.com/gmail/v1/users/me/profile")
	res := h.object()
	if app, _ := res["app"].(map[string]any); res["url"] != testAddLink || app["name"] != "Gmail" {
		t.Fatalf("result = %v", res)
	}
	h.terminal().ok("check", "GET", "https://gmail.googleapis.com/gmail/v1/users/me/profile")
	if out := h.stdout.String(); !strings.Contains(out, testAddLink) || !strings.Contains(out, "Gmail") {
		t.Fatalf("text:\n%s", out)
	}
}
