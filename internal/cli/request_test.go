package cli

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// testAddLink is a link as the gateway sends it: the app to add, and the
// session that asked. Its & must reach the person as it is.
const testAddLink = "https://app.example.com/v/vlt_1?add=gmail&session=ses_1"

// request asks the session about one app and answers ready, or the three
// lines with the link the gateway gave. Either way it succeeds: the line
// is the answer. The app's name comes from the answer, else what was
// asked.
func TestRequest(t *testing.T) {
	gmail := &sessionapi.App{ID: "gmail", Name: "Gmail"}
	cases := []struct {
		name, service string
		answer        sessionapi.Check
		ready         bool
		text          string
	}{
		{name: "ready", service: "gmail", answer: sessionapi.Check{Decision: "allowed", Reason: "ok", App: gmail},
			ready: true, text: "Gmail is ready.\n"},
		{name: "held for approval is ready", service: "gmail", answer: sessionapi.Check{Decision: "needs_approval", Reason: "held", App: gmail},
			ready: true, text: "Gmail is ready.\n"},
		{name: "missing", service: "gmail", answer: sessionapi.Check{Decision: "no_service", Reason: "The vault has no Gmail.",
			App: gmail, URL: new(testAddLink)},
			text: "Nothing was sent. Only your person can add Gmail.\n" +
				"Send them this line, and nothing else: Tap to add Gmail: " + testAddLink + "\n" +
				"Then stop. Run this again when they say it's done.\n"},
		{name: "a host with no app", service: "api.stripe.com", answer: sessionapi.Check{Decision: "no_service", Reason: "None.",
			URL: new(testAddLink), Code: new("not_in_session")},
			text: "Nothing was sent. Only your person can add api.stripe.com.\n" +
				"Send them this line, and nothing else: Tap to add api.stripe.com: " + testAddLink + "\n" +
				"Then stop. Run this again when they say it's done.\n"},
		{name: "no link", service: "github", answer: sessionapi.Check{Decision: "blocked", Reason: "A rule blocks it."},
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
			if (res["line"] == nil) != (tc.answer.URL == nil) {
				t.Fatalf("line = %v with url %v", res["line"], tc.answer.URL)
			}
			// The bytes, not the decoded value: an agent may copy the link
			// out of the JSON as it stands.
			if tc.answer.URL != nil && !strings.Contains(h.stdout.String(), *tc.answer.URL) {
				t.Fatalf("the JSON changes the link: %s", h.stdout)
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
			if tc.answer.URL != nil && !strings.Contains(h.stdout.String(), *tc.answer.URL) {
				t.Fatalf("--fields changes the link: %s", h.stdout)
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

// A token handed to this place is the session that answers, even with an
// unclaimed sign-up stored here: the sign-up is another account, and is
// neither read nor changed.
func TestRequestWithAHandedTokenLeavesTheSignupAlone(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	t.Setenv(sessionenv.TokenVar, testToken)
	h.api.on(routeCheck, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, sessionapi.Check{Decision: "allowed", Reason: "ok", App: &sessionapi.App{ID: "gmail", Name: "Gmail"}})
	})
	h.ok("request", "gmail")
	if res := h.object(); res["ready"] != true || res["signup"] != nil {
		t.Fatalf("result = %v", res)
	}
	if len(h.api.callsTo(routeCheck)) != 1 || len(h.api.callsTo("PATCH /v2/signups/me")) != 0 || len(h.api.callsTo("GET /v2/signups/me")) != 0 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

// Before the claim, an app the catalogue lacks is refused with the
// closest names, and gets no line: the server did not add it. What the
// sign-up asks for is what the server took.
func TestRequestBeforeTheClaimRefusesAnUnknownApp(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "github")
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "request", "githb")
	if !strings.Contains(e.Error, "githb is not in the catalogue") || !strings.Contains(e.Error, "Closest: github") {
		t.Fatalf("error %q", e.Error)
	}
	if strings.Contains(h.stdout.String(), testClaimURL) {
		t.Fatalf("a line was given for an app nobody added: %s", h.stdout)
	}
	h.ok("request", "gmail")
	if asked := toStrings(h.object()["signup"].(map[string]any)["asked"]); strings.Join(asked, ",") != "github,gmail" {
		t.Fatalf("asked = %v", asked)
	}
}

// Reading what the sign-up asks for and sending the longer list happen
// under one lock, so two requests at once cannot drop each other's app.
func TestRequestBeforeTheClaimHoldsTheLockWhileItChanges(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof")
	held := false
	s.onRead = func(int) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		release, err := signupStore(t).LockSignupChange(ctx)
		if err == nil {
			release()
		}
		held = err != nil
	}
	h.ok("request", "gmail")
	if !held {
		t.Fatal("the sign-up was read without the lock held")
	}
}

// --dry-run sends no change: before the claim it shows the list it would
// send, and with a session it sends nothing at all.
func TestRequestDryRun(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "github")
	h.ok("request", "gmail", "--dry-run")
	if !strings.Contains(h.stdout.String(), `"services":["github","gmail"]`) {
		t.Fatalf("dry run = %s", h.stdout)
	}
	if n := len(h.api.callsTo("PATCH /v2/signups/me")); n != 0 {
		t.Fatalf("a dry run sent %d changes", n)
	}
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("request", "gmail", "--dry-run")
	if n := len(h.api.callsTo(routeCheck)); n != 0 {
		t.Fatalf("a dry run asked the gateway %d times", n)
	}
}
