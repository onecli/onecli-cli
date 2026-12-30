package cli

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// Links as the gateway sends them: the app or the host to add, and the
// session that asked. Their & must reach the person as it is.
const (
	testAddLink     = "https://app.example.com/v/vlt_1?add=gmail&session=ses_1"
	testAnotherLink = "https://app.example.com/v/vlt_1?add=gmail&another=1&session=ses_1"
	testAddHostLink = "https://app.example.com/v/vlt_1?add=api.example.org&session=ses_1"
)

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
		{name: "a host with no app", service: "api.example.org", answer: sessionapi.Check{Decision: "no_service", Reason: "None.",
			URL: new(testAddHostLink)},
			text: "Nothing was sent. Only your person can add api.example.org.\n" +
				"Send them this line, and nothing else: Tap to add api.example.org: " + testAddHostLink + "\n" +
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

// checkAnswers makes a session's harness whose check route answers body, as the
// server writes it: a key left out is one an older server does not send.
func checkAnswers(t *testing.T, body string) *harness {
	t.Helper()
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	h := newHarness(t)
	h.api.on(routeCheck, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	return h
}

// The accounts in the answers below, as the server writes them.
const (
	workGmail     = `{"id":"svc_work","name":"sam@acme.com","state":"working"}`
	personalGmail = `{"id":"svc_home","name":"sam@example.org","state":"needs_reconnecting"}`
)

// Ready names the account it is about, and says how to add another and
// how to pick one of several. A server that names none gets the one line
// it always got.
func TestRequestReadyNamesTheAccounts(t *testing.T) {
	const head = `{"decision":"allowed","reason":"ok","url":null,"app":{"id":"gmail","name":"Gmail"}`
	const another = `,"anotherUrl":"` + testAnotherLink + `"}`
	const hint = "\nFor a different account: onecli request gmail --another"
	for _, tt := range []struct {
		name, body, text string
		accounts         int // -1: null, the server does not say
	}{
		{name: "one", body: head + `,"accounts":[` + workGmail + `]` + another, accounts: 1,
			text: "Gmail is ready: sam@acme.com." + hint},
		{name: "two", body: head + `,"accounts":[` + workGmail + `,` + personalGmail + `]` + another, accounts: 2,
			text: "Gmail is ready, with 2 accounts:\n" +
				"  sam@acme.com, id svc_work\n" +
				"  sam@example.org (needs reconnecting), id svc_home\n" +
				"Name the one to use: onecli exec --service-id <id> -- <command>" + hint},
		{name: "no link to add one", body: head + `,"accounts":[` + workGmail + `],"anotherUrl":null}`, accounts: 1,
			text: "Gmail is ready: sam@acme.com."},
		{name: "none listed", body: head + `,"accounts":[],"anotherUrl":null}`, accounts: 0, text: "Gmail is ready."},
		{name: "an older server", body: head + `}`, accounts: -1, text: "Gmail is ready."},
		{name: "server text is cleaned", accounts: 1,
			body: head + `,"accounts":[{"id":"svc_1","name":"sam\u001b[2J\n@acme.com","state":"working"}]` + another,
			text: "Gmail is ready: sam [2J @acme.com." + hint},
		{name: "an account with no name goes by its id", accounts: 1,
			body: head + `,"accounts":[{"id":"svc_1","name":"","state":"working"}]` + another,
			text: "Gmail is ready: svc_1." + hint},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := checkAnswers(t, tt.body)
			h.ok("request", "gmail")
			res := h.object()
			if res["ready"] != true || res["line"] != nil || res["message"] != tt.text {
				t.Fatalf("result = %v", res)
			}
			list, known := res["accounts"].([]any)
			if known != (tt.accounts >= 0) || len(list) != max(tt.accounts, 0) {
				t.Fatalf("accounts = %v", res["accounts"])
			}
			h.terminal().ok("request", "gmail")
			if !strings.HasSuffix(h.stdout.String(), "✓ "+tt.text+"\n") {
				t.Fatalf("text = %q, want %q", h.stdout, tt.text)
			}
		})
	}
}

// The server's decision is about the rules, so it allows an app whose every
// account needs reconnecting. A call would be refused: that is not ready.
func TestRequestIsNotReadyWithNoAccountSignedIn(t *testing.T) {
	expired := strings.Replace(workGmail, "working", sessionapi.AccountNeedsReconnecting, 1)
	h := checkAnswers(t, `{"decision":"allowed","reason":"ok","url":null,"app":{"id":"gmail","name":"Gmail"},"accounts":[`+
		expired+`,`+personalGmail+`],"anotherUrl":"`+testAnotherLink+`"}`)
	h.ok("request", "gmail")
	const text = "Nothing was sent. Gmail is not ready: sam@acme.com (needs reconnecting), sam@example.org (needs reconnecting).\n" +
		"There is no link for this: tell your person."
	if res := h.object(); res["ready"] != false || res["line"] != nil || res["message"] != text {
		t.Fatalf("result = %v", res)
	}
}

// --another gives the server's link whatever the decision, and is never
// ready: the other account is not added yet.
func TestRequestAnother(t *testing.T) {
	const line = "Tap to add another Gmail account: " + testAnotherLink
	const text = "Nothing was sent. Only your person can add another Gmail account.\n" +
		"Send them this line, and nothing else: " + line + "\n" +
		"Then stop. When they say it's done, see the new account and its id with: onecli services"
	const tail = `,"app":{"id":"gmail","name":"Gmail"},"anotherUrl":"` + testAnotherLink + `"`
	for _, tt := range []struct {
		name, body, decision string
		accounts             int
	}{
		{name: "ready", decision: "allowed", accounts: 1,
			body: `{"decision":"allowed","reason":"ok","url":null,"accounts":[` + workGmail + `]` + tail + `}`},
		{name: "held for approval", decision: "needs_approval", accounts: 2,
			body: `{"decision":"needs_approval","reason":"held","url":null,"accounts":[` + workGmail + `,` + personalGmail + `]` + tail + `}`},
		{name: "blocked", decision: "blocked", accounts: 1,
			body: `{"decision":"blocked","reason":"A rule blocks it.","url":null,"accounts":[` + workGmail + `]` + tail + `}`},
		{name: "none yet", decision: "no_service", accounts: 0,
			body: `{"decision":"no_service","reason":"None.","url":"` + testAddLink + `","accounts":[]` + tail + `}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := checkAnswers(t, tt.body)
			h.ok("request", "gmail", "--another")
			res := h.object()
			if res["ready"] != false || res["decision"] != tt.decision || res["url"] != testAnotherLink ||
				res["line"] != line || res["message"] != text {
				t.Fatalf("result = %v", res)
			}
			if list, ok := res["accounts"].([]any); !ok || len(list) != tt.accounts {
				t.Fatalf("accounts = %v", res["accounts"])
			}
			if !strings.Contains(h.stdout.String(), testAnotherLink) {
				t.Fatalf("the JSON changes the link: %s", h.stdout)
			}
			// The request to the server is the one it always was.
			if calls := h.api.callsTo(routeCheck); len(calls) != 1 || calls[0].Body["service"] != "gmail" || len(calls[0].Body) != 1 {
				t.Fatalf("calls = %+v", calls)
			}
			h.terminal().ok("request", "gmail", "--another")
			if !strings.HasSuffix(h.stdout.String(), text+"\n") {
				t.Fatalf("text = %q", h.stdout)
			}
		})
	}
}

// An older server sends no link for another account: --another fails and
// says what to do. It prints no link: neither a made-up one nor the one
// for another purpose.
func TestRequestAnotherWithoutALink(t *testing.T) {
	h := checkAnswers(t, `{"decision":"no_service","reason":"None.","url":"`+testAddLink+`","app":{"id":"gmail","name":"Gmail"}}`)
	e := h.fails(exitcode.CodeUnavailable, exitcode.Error, "request", "gmail", "--another")
	if !strings.Contains(e.Error, "gives no link") || !strings.Contains(e.Action, "tell your person") || !strings.Contains(e.Action, "Do not build a link") {
		t.Fatalf("error = %+v", e)
	}
	if h.stdout.Len() != 0 || strings.Contains(h.stderr.String(), "https://") {
		t.Fatalf("a link was printed: %s%s", h.stdout, h.stderr)
	}
}

// A host has no accounts to add: --another refuses one before any call,
// also before the claim and in a dry run.
func TestRequestAnotherRefusesAHost(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "gmail")
	before := len(h.api.allCalls())
	for _, args := range [][]string{{"request", "api.example.org", "--another"}, {"request", "api.example.org", "--another", "--dry-run"}} {
		if e := h.fails(exitcode.CodeValidation, exitcode.Error, args...); !strings.Contains(e.Error, "not a host") {
			t.Fatalf("%v: %+v", args, e)
		}
	}
	if n := len(h.api.allCalls()) - before; n != 0 {
		t.Fatalf("%d calls", n)
	}
}

// Before the claim --another is refused, dry run or not: the sign-up asks
// for apps, not accounts, and is left as it is.
func TestRequestAnotherWaitsForTheClaim(t *testing.T) {
	h, s := signupHarness(t)
	signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "gmail")
	for _, args := range [][]string{{"request", "gmail", "--another"}, {"request", "gmail", "--another", "--dry-run"}} {
		e := h.fails(exitcode.CodeClaimRequired, exitcode.Forbidden, args...)
		if !strings.Contains(e.Error, "claim") || !strings.Contains(e.Action, "onecli status") {
			t.Fatalf("%v: %+v", args, e)
		}
	}
	if len(h.api.callsTo("PATCH /v2/signups/me")) != 0 || len(h.api.callsTo(routeCheck)) != 0 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

// --another --dry-run says what it would ask for, and sends nothing: with
// a session, and when it finds that the sign-up was claimed just now.
func TestRequestAnotherDryRun(t *testing.T) {
	for name, setup := range map[string]func(*testing.T) *harness{
		"a session": func(t *testing.T) *harness { return checkAnswers(t, `{}`) },
		"claimed just now": func(t *testing.T) *harness {
			h, s := signupHarness(t)
			signUp(t, h, s, "--computer", "agent", "--no-proof", "--services", "gmail")
			s.claim()
			return h
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := setup(t)
			h.ok("request", "gmail", "--another", "--dry-run")
			if res := h.object(); res["dry_run"] != true || !strings.Contains(h.stdout.String(), "link to add another gmail account") {
				t.Fatalf("dry run = %s", h.stdout)
			}
			if n := len(h.api.callsTo(routeCheck)); n != 0 {
				t.Fatalf("a dry run asked the gateway %d times", n)
			}
		})
	}
}

// With --vault the next commands name that vault, quoted for a shell:
// without it they would ask another session.
func TestRequestNextCommandsKeepTheVault(t *testing.T) {
	h, _ := sessionHarness(t, []api.Vault{{ID: "vlt_1", Name: "My Vault"}})
	h.api.on(routeCheck, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, sessionapi.Check{Decision: "allowed", App: &sessionapi.App{ID: "gmail", Name: "Gmail"}, AnotherURL: new(testAnotherLink),
			Accounts: []sessionapi.Account{{ID: "svc_work", Name: "sam@acme.com"}, {ID: "svc_home", Name: "sam@example.org"}}})
	})
	for _, tt := range []struct{ args, want []string }{
		{args: []string{"request", "gmail", "--vault", "My Vault"}, want: []string{
			"onecli exec --vault 'My Vault' --service-id <id> -- <command>",
			"onecli request gmail --another --vault 'My Vault'",
		}},
		{args: []string{"request", "gmail", "--another", "--vault", "My Vault"}, want: []string{"onecli services --vault 'My Vault'"}},
	} {
		h.ok(tt.args...)
		message, _ := h.object()["message"].(string)
		for _, want := range tt.want {
			if !strings.Contains(message, want) {
				t.Errorf("%v: message = %q, want %q in it", tt.args, message, want)
			}
		}
	}
}
