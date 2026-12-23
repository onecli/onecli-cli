package cli

import (
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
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
		writeJSON(w, 200, sessionapi.Check{Decision: "no_service", Reason: "None.", Code: new("not_in_session"),
			App: &sessionapi.App{ID: "gmail", Name: "Gmail"}, URL: new(testAddLink)})
	})
	h.ok("check", "GET", "https://gmail.googleapis.com/gmail/v1/users/me/profile")
	res := h.object()
	if app, _ := res["app"].(map[string]any); res["url"] != testAddLink || app["name"] != "Gmail" {
		t.Fatalf("result = %v", res)
	}
	if out := h.stdout.String(); !strings.Contains(out, testAddLink) {
		t.Fatalf("the JSON changes the link: %s", out)
	}
	h.terminal().ok("check", "GET", "https://gmail.googleapis.com/gmail/v1/users/me/profile")
	if out := h.stdout.String(); !strings.Contains(out, testAddLink) || !strings.Contains(out, "Gmail") {
		t.Fatalf("text:\n%s", out)
	}
}

// The approve link is printed for a held call when the API sends one a
// person can open. Every other key stays as it was.
func TestCheckApproveURL(t *testing.T) {
	held := func(extra map[string]any) map[string]any {
		answer := map[string]any{"decision": "needs_approval", "service": map[string]any{"id": "svc_1"},
			"rule": map[string]any{"id": "rul_1", "name": "Refunds need a person"}, "reason": "Your person must approve it."}
		maps.Copy(answer, extra)
		return answer
	}
	for _, tc := range []struct {
		name   string
		answer map[string]any
		want   string // approve_url, "" when the answer has none
		line   string // the link as the terminal line shows it
		keys   []string
	}{
		{name: "held with a link", answer: held(map[string]any{"approveUrl": testApproveURL}),
			want: testApproveURL, line: testApproveURL, keys: []string{"approve_url", "decision", "reason", "rule", "service"}},
		{name: "held by an older API", answer: held(nil), keys: []string{"decision", "reason", "rule", "service"}},
		{name: "ignore a stray link", keys: []string{"decision", "reason"},
			answer: map[string]any{"decision": "allowed", "reason": "Allowed.", "approveUrl": testApproveURL}},
		{name: "allowed with a null", keys: []string{"decision", "reason", "service"},
			answer: map[string]any{"decision": "allowed", "service": map[string]any{"id": "svc_1"}, "rule": nil,
				"reason": "Your service GitHub serves it.", "approveUrl": nil}},
		{name: "refused with a null keeps the code", keys: []string{"code", "decision", "reason"},
			answer: map[string]any{"decision": "blocked", "reason": "The monthly limit is used up.", "code": "limit_used_up", "approveUrl": nil}},
		{name: "an empty code stays", keys: []string{"code", "decision", "reason"},
			answer: map[string]any{"decision": "blocked", "reason": "A rule forbids it.", "code": ""}},
		{name: "shell substitution", answer: held(map[string]any{"approveUrl": testApproveURL + "`example`"}),
			keys: []string{"decision", "reason", "rule", "service"}},
		{name: "another page", answer: held(map[string]any{"approveUrl": movedApproveURL}),
			want: movedApproveURL, line: movedApproveURL, keys: []string{"approve_url", "decision", "reason", "rule", "service"}},
		{name: "not a web link", answer: held(map[string]any{"approveUrl": "file:///etc/hosts"}),
			keys: []string{"decision", "reason", "rule", "service"}},
		{name: "a character that reorders text",
			answer: held(map[string]any{"approveUrl": "https://app.example.com/approve/vlt_1/\u202eses_1"}),
			keys:   []string{"decision", "reason", "rule", "service"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, tc.answer) }
			t.Run("json", func(t *testing.T) {
				sessionHome(t)
				t.Setenv(sessionenv.TokenVar, testToken)
				h := newHarness(t)
				h.api.on(routeCheck, answer)
				h.ok("check", "POST", "https://api.example.com/v1/refunds")
				res := h.object()
				if got := slices.Sorted(maps.Keys(res)); !slices.Equal(got, tc.keys) {
					t.Fatalf("keys = %v, want %v", got, tc.keys)
				}
				if got, _ := res["approve_url"].(string); got != tc.want {
					t.Fatalf("approve_url = %q, want %q", got, tc.want)
				}
				for _, key := range []string{"decision", "reason", "service", "rule", "code"} {
					if !reflect.DeepEqual(res[key], tc.answer[key]) {
						t.Fatalf("%s = %v, want %v", key, res[key], tc.answer[key])
					}
				}
			})
			t.Run("terminal", func(t *testing.T) {
				sessionHome(t)
				t.Setenv(sessionenv.TokenVar, testToken)
				h := newHarness(t).terminal()
				h.api.on(routeCheck, answer)
				h.ok("check", "POST", "https://api.example.com/v1/refunds")
				out := h.stdout.String()
				if tc.line == "" {
					if strings.Contains(out, "Approve") {
						t.Fatalf("check has an approve line with no link:\n%s", out)
					}
					return
				}
				if !strings.Contains(out, "Approve:  "+tc.line+"\n") {
					t.Fatalf("check has no approve line for %q:\n%s", tc.line, out)
				}
			})
		})
	}
}
