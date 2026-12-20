package cli

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const testAddLink = "https://app.example.com/connect/gmail?vault=vlt_1"

// request asks the session about one app and answers ready, or the three
// lines with the link the gateway gave. Either way it succeeds: the line
// is the answer. The app's name comes from the answer, else what was
// asked.
func TestRequest(t *testing.T) {
	cases := []struct {
		name, service string
		answer        map[string]any
		ready         bool
		text          string
	}{
		{name: "ready", service: "gmail", answer: map[string]any{"decision": "allowed", "reason": "ok",
			"app": map[string]any{"id": "gmail", "name": "Gmail"}, "url": nil}, ready: true, text: "Gmail is ready.\n"},
		{name: "held for approval is ready", service: "gmail", answer: map[string]any{"decision": "needs_approval", "reason": "held",
			"app": map[string]any{"id": "gmail", "name": "Gmail"}, "url": nil}, ready: true, text: "Gmail is ready.\n"},
		{name: "missing", service: "gmail", answer: map[string]any{"decision": "no_service", "reason": "The vault has no Gmail.",
			"app": map[string]any{"id": "gmail", "name": "Gmail"}, "url": testAddLink},
			text: "Nothing was sent. Only your person can add Gmail.\n" +
				"Send them this line, and nothing else: Tap to add Gmail: " + testAddLink + "\n" +
				"Then stop. Run this again when they say it's done.\n"},
		{name: "a host with no app", service: "api.stripe.com", answer: map[string]any{"decision": "no_service", "reason": "None.",
			"app": nil, "url": testAddLink, "code": "not_in_session"},
			text: "Nothing was sent. Only your person can add api.stripe.com.\n" +
				"Send them this line, and nothing else: Tap to add api.stripe.com: " + testAddLink + "\n" +
				"Then stop. Run this again when they say it's done.\n"},
		{name: "no link", service: "github", answer: map[string]any{"decision": "blocked", "reason": "A rule blocks it.", "url": nil},
			text: "Nothing was sent. github is not ready: A rule blocks it.\nThere is no link for this: tell your person.\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			h.api.on(routeCheck, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, tc.answer) })
			h.ok("request", tc.service)
			res := h.object()
			if res["ready"] != tc.ready || res["service"] != tc.service || res["message"] != strings.TrimSuffix(tc.text, "\n") {
				t.Fatalf("result = %v", res)
			}
			// No link, no line: null, as the SDKs answer it.
			if (res["line"] == nil) != (tc.answer["url"] == nil) {
				t.Fatalf("line = %v with url %v", res["line"], tc.answer["url"])
			}
			calls := h.api.callsTo(routeCheck)
			if len(calls) != 1 || calls[0].Body["service"] != tc.service || len(calls[0].Body) != 1 {
				t.Fatalf("calls = %+v", calls)
			}
			h.terminal().ok("request", tc.service)
			if !strings.HasSuffix(h.stdout.String(), tc.text) {
				t.Fatalf("text = %q, want %q", h.stdout, tc.text)
			}
			h.inTTY, h.outTTY, h.errTTY = false, false, false
			h.ok("request", tc.service, "--fields", "ready,line")
			if fields := h.object(); len(fields) != 2 {
				t.Fatalf("fields = %v", fields)
			}
		})
	}
}

// A call where an app goes is refused in one line that points to exec,
// and nothing is asked.
func TestRequestACallPointsToExec(t *testing.T) {
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	for _, args := range [][]string{{"GET", "https://gmail.googleapis.com/x"}, {"https://gmail.googleapis.com/x"}} {
		e := h.fails(exitcode.CodeValidation, exitcode.Error, append([]string{"request"}, args...)...)
		if !strings.Contains(e.Error, "onecli exec") {
			t.Fatalf("%v: error %q", args, e.Error)
		}
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "request")
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("%d calls", n)
	}
}

// Before the claim the app is added to what the sign-up asks for,
// keeping what it asked, and the line is the claim link, with the app's
// name the server gives. Asked again, it changes nothing.
func TestRequestBeforeTheClaimAsksTheSignup(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "github")
	h.ok("request", "gmail")
	res := h.object()
	if res["ready"] != false || res["url"] != testClaimURL || res["line"] != "Tap to add Gmail: "+testClaimURL || res["name"] != "Gmail" {
		t.Fatalf("result = %v", res)
	}
	patches := h.api.callsTo("PATCH /v2/signups/me")
	if len(patches) != 1 || len(patches[0].Body) != 1 || strings.Join(toStrings(patches[0].Body["services"]), ",") != "github,gmail" {
		t.Fatalf("patches = %+v", patches)
	}
	if len(h.api.callsTo(routeCheck)) != 0 {
		t.Fatal("asked the gateway before the claim")
	}
	h.ok("request", "github")
	if n := len(h.api.callsTo("PATCH /v2/signups/me")); n != 1 {
		t.Fatalf("%d changes for an app asked already", n)
	}
	h.mustNotContain(signupKeyCanary)
}

// toStrings is a JSON list of strings.
func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, _ := e.(string)
		out = append(out, s)
	}
	return out
}
