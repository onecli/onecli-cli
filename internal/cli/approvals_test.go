package cli

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// testApprovalID is the id of a kept call, as the API makes one.
const testApprovalID = "0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44"

// approvalRoute is the route of one approval of the fake API.
const approvalRoute = "/v2/agent-sessions/me/approvals/" + testApprovalID

// approvalHarness is a harness of an agent that holds a session's token.
func approvalHarness(t *testing.T) *harness {
	t.Helper()
	sessionHome(t)
	t.Setenv(sessionenv.TokenVar, testToken)
	return newHarness(t)
}

// approvalIn is the API's answer for the test's call in this state.
func approvalIn(state string, answer map[string]any) map[string]any {
	return map[string]any{
		"id": testApprovalID, "state": state, "method": "POST", "host": "api.example.com", "path": "/v1/refunds",
		"createdAt": "2026-12-17T14:28:05Z", "expiresAt": "2026-12-17T14:43:05Z",
		"approveUrl": testApproveLink, "answer": answer,
	}
}

// textAnswer is a kept answer with this status and text body.
func textAnswer(status int, body string) map[string]any {
	return map[string]any{"status": status, "headers": map[string]string{"content-type": "application/json"},
		"body": body, "bodyEncoding": "utf8", "bodyKept": true}
}

// approvalAnswers makes the fake API answer the reads of the test's call
// with these, in order, the last one again for every read after.
func approvalAnswers(h *harness, answers ...func(w http.ResponseWriter)) {
	var mu sync.Mutex
	asked := 0
	h.api.on("GET "+approvalRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		answer := answers[min(asked, len(answers)-1)]
		asked++
		mu.Unlock()
		answer(w)
	}))
}

// inState answers with the test's call in this state.
func inState(state string, answer map[string]any) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { writeJSON(w, 200, approvalIn(state, answer)) }
}

// refusedWith answers with an error of this status.
func refusedWith(status int, code string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { writeV2Error(w, status, code, "No.") }
}

// waitingRows makes the fake API list these calls as waiting.
func waitingRows(h *harness, rows ...map[string]any) {
	h.api.on("GET /v2/agent-sessions/me/approvals", session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": rows, "nextCursor": nil, "approveUrl": testApproveLink})
	}))
}

var (
	keptRow = map[string]any{"id": testApprovalID, "method": "POST", "host": "api.example.com", "path": "/v1/refunds",
		"createdAt": "2026-12-17T14:28:05Z", "expiresAt": "2026-12-17T14:43:05Z", "kept": true, "state": "waiting"}
	// keptCommandRow is keptRow for a call made by a command run with
	// onecli exec: its person can approve the whole command.
	keptCommandRow = map[string]any{"id": testApprovalID, "method": "POST", "host": "api.example.com", "path": "/v1/refunds",
		"createdAt": "2026-12-17T14:28:05Z", "expiresAt": "2026-12-17T14:43:05Z", "kept": true, "hasCommand": true, "state": "waiting"}
	heldRow = map[string]any{"id": "apr_2", "method": "GET", "host": "db.example.com", "path": "/",
		"createdAt": nil, "expiresAt": nil, "kept": false, "commandOnly": false, "state": "waiting"}
	// commandOnlyRow is a call OneCLI could not keep: only its command can
	// be approved.
	commandOnlyRow = map[string]any{"id": "apr_3", "method": "POST", "host": "api.example.com", "path": "/v1/upload",
		"createdAt": "2026-12-17T14:28:05Z", "expiresAt": "2026-12-17T14:43:05Z", "kept": true, "commandOnly": true, "state": "waiting"}
)

// `onecli approvals` and `onecli approvals list` print the same: each
// call that waits, with the page where its person answers.
func TestApprovalsListsWhatWaits(t *testing.T) {
	for _, args := range [][]string{{"approvals"}, {"approvals", "list"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := approvalHarness(t)
			waitingRows(h, keptRow, heldRow, commandOnlyRow)
			h.ok(args...)
			list := h.list()
			if len(list) != 3 {
				t.Fatalf("list = %v", list)
			}
			want := map[string]any{"id": testApprovalID, "state": "waiting", "kept": true, "command_only": false, "has_command": false, "method": "POST",
				"host": "api.example.com", "path": "/v1/refunds", "created_at": "2026-12-17T14:28:05Z",
				"expires_at": "2026-12-17T14:43:05Z", "approve_url": testApproveLink}
			if !maps.Equal(list[0], want) {
				t.Fatalf("row = %v\nwant %v", list[0], want)
			}
			// A held call has no times, and is not kept.
			if list[1]["id"] != "apr_2" || list[1]["kept"] != false || list[1]["expires_at"] != "" {
				t.Fatalf("held row = %v", list[1])
			}
			// A call that could not be kept says so, where it says kept.
			if list[2]["id"] != "apr_3" || list[2]["kept"] != true || list[2]["command_only"] != true {
				t.Fatalf("command-only row = %v", list[2])
			}
			h.mustNotContain(testToken)
			// A call that came from a command says so, in JSON only.
			waitingRows(h, keptCommandRow)
			h.ok(args...)
			if list := h.list(); len(list) != 1 || list[0]["has_command"] != true {
				t.Fatalf("list = %v", list)
			}
		})
	}
}

// With nothing waiting the list is empty, and a link of a bad shape is
// never shown.
func TestApprovalsListEdges(t *testing.T) {
	h := approvalHarness(t)
	h.ok("approvals")
	if got := strings.TrimSpace(h.stdout.String()); got != "[]" {
		t.Fatalf("stdout %q", got)
	}
	h.api.on("GET /v2/agent-sessions/me/approvals", session(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"data": []any{keptRow}, "approveUrl": "https://app.example.com/approve/$(id)"})
	}))
	h.ok("approvals")
	if _, shown := h.list()[0]["approve_url"]; shown {
		t.Fatalf("a link of a bad shape was shown: %s", h.stdout)
	}
}

// At a terminal the list is a table, with the page and the next command.
func TestApprovalsTable(t *testing.T) {
	h := approvalHarness(t).terminal()
	waitingRows(h, keptRow)
	h.ok("approvals")
	for _, want := range []string{"ID", "KEPT", "COMMAND ONLY", testApprovalID, "POST", "api.example.com", "/v1/refunds",
		"Your person approves or denies at:\n  " + testApproveLink + "\n", "onecli approvals wait <id>"} {
		if !strings.Contains(h.stdout.String(), want) {
			t.Errorf("the table lacks %q:\n%s", want, h.stdout)
		}
	}
	waitingRows(h)
	h.ok("approvals")
	if got := h.stdout.String(); got != "No call of this session waits for approval.\n" {
		t.Fatalf("stdout %q", got)
	}
}

// An answered call: stdout is the body as the service sent it and nothing
// else, the status is on stderr, and the read asked the API to hold it.
func TestApprovalsWaitPrintsTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer map[string]any
		body   string
		notes  string
	}{
		{"text", textAnswer(201, "{\"id\":\"re_1\"}\n"), "{\"id\":\"re_1\"}\n",
			"onecli: the call was approved and sent. Its answer has status 201\n"},
		{"bytes that are not text", map[string]any{"status": 200, "headers": map[string]string{},
			"body": "AAH/Cg==", "bodyEncoding": "base64", "bodyKept": true}, "\x00\x01\xff\n",
			"onecli: the call was approved and sent. Its answer has status 200\n"},
		{"an empty body", textAnswer(204, ""), "",
			"onecli: the call was approved and sent. Its answer has status 204\n"},
		// OneCLI's own refusal is told as one: nothing says the call was sent.
		{"a refusal of OneCLI's own", map[string]any{"status": 403,
			"headers": map[string]string{"content-type": "application/json", "x-onecli-error": "blocked_by_policy"},
			"body":    `{"error":"blocked_by_policy"}`, "bodyEncoding": "utf8", "bodyKept": true},
			`{"error":"blocked_by_policy"}`,
			"onecli: the call was approved, and OneCLI answered it with its own error, blocked_by_policy, status 403. This is not the service's answer\n"},
		// One kept by its status and its name alone.
		{"a refusal whose body was not kept", map[string]any{"status": 429,
			"headers": map[string]string{"x-onecli-error": "rate_limited", "retry-after": "37"},
			"body":    "", "bodyEncoding": "utf8", "bodyKept": false}, "",
			"onecli: the call was approved, and OneCLI answered it with its own error, rate_limited, status 429. This is not the service's answer\n" +
				"onecli: the answer's body was not kept: it was larger than 1 MiB, or your organization's kept calls were at their size limit. --json gives what was kept\n"},
		// Larger than 1 MiB, or the organization's kept calls were at their
		// size limit: the answer does not say which, so the line names both.
		{"a body that was not kept", map[string]any{"status": 200, "headers": map[string]string{},
			"body": "", "bodyEncoding": "utf8", "bodyKept": false}, "",
			"onecli: the call was approved and sent. Its answer has status 200\n" +
				"onecli: the answer's body was not kept: it was larger than 1 MiB, or your organization's kept calls were at their size limit. --json gives what was kept\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := approvalHarness(t)
			approvalAnswers(h, inState("answered", tc.answer))
			h.ok("approvals", "wait", testApprovalID)
			if got := h.stdout.String(); got != tc.body {
				t.Fatalf("stdout %q, want the body alone: %q", got, tc.body)
			}
			if got := h.stderr.String(); got != tc.notes {
				t.Fatalf("stderr %q\nwant   %q", got, tc.notes)
			}
			calls := h.api.callsTo("GET " + approvalRoute)
			if len(calls) != 1 || calls[0].Query != "wait=30" || calls[0].Auth != "Bearer "+testToken {
				t.Fatalf("calls = %+v", calls)
			}
			h.mustNotContain(testToken)
		})
	}
}

// --json prints the call with its answer as one object, the body as the
// API sent it.
func TestApprovalsWaitJSON(t *testing.T) {
	h := approvalHarness(t)
	approvalAnswers(h, inState("answered", textAnswer(201, `{"id":"re_1"}`)))
	h.ok("approvals", "wait", testApprovalID, "--json")
	got := h.object()
	answer, _ := got["answer"].(map[string]any)
	if got["id"] != testApprovalID || got["state"] != "answered" || got["approve_url"] != testApproveLink ||
		got["expires_at"] != "2026-12-17T14:43:05Z" || answer["status"] != 201.0 || answer["body"] != `{"id":"re_1"}` ||
		answer["body_encoding"] != "utf8" || answer["body_kept"] != true || got["read_again"] != false {
		t.Fatalf("object = %v", got)
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr %q", h.stderr)
	}
}

// readAgain answers with the test's call as a read its service answered:
// the same call sent again gets this answer.
func readAgain(expiresAt string) func(w http.ResponseWriter) {
	call := approvalIn("answered", textAnswer(200, "{\"id\":\"re_1\"}\n"))
	call["method"], call["readAgain"], call["expiresAt"] = "GET", true, expiresAt
	return func(w http.ResponseWriter) { writeJSON(w, 200, call) }
}

// An answered read that is read again says so in one line after the
// status: until when, in this place's time, and the command that drops
// the answer, for the session the wait reached. --json says it as
// read_again and adds no line. Any other answer adds nothing (see
// TestApprovalsWaitPrintsTheAnswer).
func TestApprovalsWaitSaysAReadIsReadAgain(t *testing.T) {
	const expiresAt = "2026-12-17T14:43:05Z"
	end, err := time.Parse(time.RFC3339, expiresAt)
	if err != nil {
		t.Fatal(err)
	}
	status := "onecli: the call was approved and sent. Its answer has status 200\n"
	t.Run("with a session's token", func(t *testing.T) {
		h := approvalHarness(t)
		approvalAnswers(h, readAgain(expiresAt))
		h.ok("approvals", "wait", testApprovalID)
		want := status + "onecli: the same call sent again gets this answer until " + end.Local().Format("15:04 on Jan 2") +
			". 'onecli approvals cancel " + testApprovalID + "' drops it, so the call is asked for again\n"
		if got := h.stderr.String(); got != want {
			t.Fatalf("stderr %q\nwant   %q", got, want)
		}
		if got := h.stdout.String(); got != "{\"id\":\"re_1\"}\n" {
			t.Fatalf("stdout %q, want the body alone", got)
		}
	})
	t.Run("an end that is not a time is shown as sent", func(t *testing.T) {
		h := approvalHarness(t)
		approvalAnswers(h, readAgain("soon"))
		h.ok("approvals", "wait", testApprovalID)
		if got := h.stderr.String(); !strings.Contains(got, "gets this answer until soon. '") {
			t.Fatalf("stderr %q", got)
		}
	})
	t.Run("--json", func(t *testing.T) {
		h := approvalHarness(t)
		approvalAnswers(h, readAgain(expiresAt))
		h.ok("approvals", "wait", testApprovalID, "--json")
		if got := h.object(); got["read_again"] != true || got["expires_at"] != expiresAt || h.stderr.Len() != 0 {
			t.Fatalf("object = %v, stderr %q", got, h.stderr)
		}
	})
}

// Every other way a wait ends has an exit code and a code of its own, and
// writes nothing to stdout.
func TestApprovalsWaitOutcomes(t *testing.T) {
	for _, tc := range []struct {
		state, code string
		exit        int
	}{
		{"denied", exitcode.CodeApprovalDenied, 10},
		{"expired", exitcode.CodeApprovalExpired, 11},
		{"cancelled", exitcode.CodeApprovalCancelled, 12},
		{"unknown", exitcode.CodeApprovalUnknown, 13},
		{"command_approved", exitcode.CodeApprovalCommandApproved, 15},
		{"a state of a newer API", exitcode.CodeError, 1},
	} {
		t.Run(tc.state, func(t *testing.T) {
			h := approvalHarness(t)
			approvalAnswers(h, inState(tc.state, nil))
			e := h.fails(tc.code, tc.exit, "approvals", "wait", testApprovalID)
			if h.stdout.Len() != 0 || e.Action == "" {
				t.Fatalf("stdout %q, action %q", h.stdout, e.Action)
			}
		})
	}
}

// A call this session does not have is not found, with where to look.
func TestApprovalsWaitNotFound(t *testing.T) {
	h := approvalHarness(t)
	e := h.fails(exitcode.CodeNotFound, exitcode.NotFound, "approvals", "wait", testApprovalID)
	if !strings.Contains(e.Action, "'onecli approvals'") || h.stdout.Len() != 0 {
		t.Fatalf("action %q, stdout %q", e.Action, h.stdout)
	}
	if n := len(h.api.callsTo("GET " + approvalRoute)); n != 1 {
		t.Fatalf("%d reads of a call that is not there", n)
	}
}

// The wait reads until the call has its outcome, says once where the
// person answers, and gets past a read that failed for now.
func TestApprovalsWaitReadsUntilTheOutcome(t *testing.T) {
	h := approvalHarness(t)
	approvalAnswers(h, inState("waiting", nil), refusedWith(503, "unavailable"), refusedWith(429, "rate_limited"),
		inState("sending", nil), inState("answered", textAnswer(200, "done")))
	h.ok("approvals", "wait", testApprovalID)
	if got := h.stdout.String(); got != "done" {
		t.Fatalf("stdout %q", got)
	}
	want := "onecli: waiting for your person to approve or deny at: " + testApproveLink + "\n" +
		"onecli: the call was approved and sent. Its answer has status 200\n"
	if got := h.stderr.String(); got != want {
		t.Fatalf("stderr %q", got)
	}
	if n := len(h.api.callsTo("GET " + approvalRoute)); n != 5 {
		t.Fatalf("%d reads, want 5", n)
	}
	// It paused after each failure, and never without end.
	if len(h.slept) < 2 || !slices.Contains(h.slept, approvalRetryGap) {
		t.Fatalf("slept %v", h.slept)
	}
}

// A call that still waits when the time is over ends the wait with its own
// exit code and the command to run again. Each read asks the API to hold
// it for the time that is left less the time its answer takes to come
// back, never more than the API takes.
func TestApprovalsWaitTimesOut(t *testing.T) {
	h := approvalHarness(t)
	approvalAnswers(h, inState("waiting", nil))
	e := h.fails(exitcode.CodeApprovalPending, exitcode.ApprovalPending, "approvals", "wait", testApprovalID, "--timeout", "8s")
	if e.Error != "the call still has no outcome after 8s: it is waiting" ||
		!strings.Contains(e.Action, "'onecli approvals wait "+testApprovalID+"'") || !strings.Contains(e.Action, testApproveLink) {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	calls := h.api.callsTo("GET " + approvalRoute)
	if len(calls) < 2 || len(calls) > 8 || calls[0].Query != "wait=3" {
		t.Fatalf("calls = %+v", calls)
	}
	if slept := sum(h.slept); slept > 8*time.Second {
		t.Fatalf("slept %v of an 8s wait", h.slept)
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("stdout %q", h.stdout)
	}
}

// A wait shorter than the gap between two reads lasts as long as --timeout
// says: it reads once and waits out the time that is left.
func TestApprovalsWaitLastsUntilTheTimeout(t *testing.T) {
	h := approvalHarness(t)
	approvalAnswers(h, inState("waiting", nil))
	h.fails(exitcode.CodeApprovalPending, exitcode.ApprovalPending, "approvals", "wait", testApprovalID, "--timeout", "500ms")
	if n := len(h.api.callsTo("GET " + approvalRoute)); n != 1 {
		t.Fatalf("%d reads, want 1", n)
	}
	if slept := sum(h.slept); slept <= 0 || slept > 500*time.Millisecond {
		t.Fatalf("slept %v of a 500ms wait", h.slept)
	}
}

// A read the API never answers ends with the wait, not after it.
func TestApprovalsWaitEndsAReadWithTheTimeout(t *testing.T) {
	h := approvalHarness(t)
	h.api.on("GET "+approvalRoute, session(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	started := time.Now()
	h.fails(exitcode.CodeError, exitcode.Error, "approvals", "wait", testApprovalID, "--timeout", "1s")
	if took := time.Since(started); took >= 4*time.Second {
		t.Fatalf("a 1s wait took %v", took)
	}
}

// An API that never answers the read is not "not found": the wait ends
// with that failure once its time is over.
func TestApprovalsWaitEndsWithTheFailure(t *testing.T) {
	h := approvalHarness(t)
	approvalAnswers(h, refusedWith(503, "unavailable"))
	h.fails(exitcode.CodeUnavailable, exitcode.Error, "approvals", "wait", testApprovalID, "--timeout", "12s")
	if n := len(h.api.callsTo("GET " + approvalRoute)); n < 2 {
		t.Fatalf("%d reads: a failure for now was not asked again", n)
	}
}

// What is not an approval's id, or not a time, is refused before any call
// and never repeated.
func TestApprovalsRefuseBadInput(t *testing.T) {
	h := approvalHarness(t)
	for _, args := range [][]string{
		{"approvals", "wait", "../me"},
		{"approvals", "wait", "a b"},
		{"approvals", "wait", canary + "="},
		{"approvals", "wait", strings.Repeat("a", 65)},
		{"approvals", "cancel", "$(id)"},
		{"approvals", "wait", testApprovalID, "--timeout", "0s"},
	} {
		h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		h.mustNotContain(canary)
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "approvals", "wait")
	h.fails(exitcode.CodeUsage, exitcode.Error, "approvals", "cancel")
	h.fails(exitcode.CodeUsage, exitcode.Error, "approvals", "approve", testApprovalID)
	if calls := h.api.allCalls(); len(calls) != 0 {
		t.Fatalf("bad input reached the API: %+v", calls)
	}
}

// Cancelling says so, and cancelling again succeeds the same.
func TestApprovalsCancel(t *testing.T) {
	h := approvalHarness(t)
	h.api.on("DELETE "+approvalRoute, session(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for range 2 {
		h.ok("approvals", "cancel", testApprovalID)
		if got := h.object(); got["id"] != testApprovalID || got["cancelled"] != true || len(got) != 2 {
			t.Fatalf("object = %v", got)
		}
	}
	if calls := h.api.callsTo("DELETE " + approvalRoute); len(calls) != 2 || calls[0].Auth != "Bearer "+testToken || calls[0].Raw != "" {
		t.Fatalf("calls = %+v", calls)
	}
	h.terminal().ok("approvals", "cancel", testApprovalID)
	// The API answers the same for a call that waited and for an answered
	// read whose kept answer it dropped, so the words are true of both.
	if got := h.stdout.String(); got != "✓ Cancelled the call "+testApprovalID+". If it waited, nothing was sent."+
		" If it was a read already answered, its kept answer is dropped: sent again, it is a new call.\n" {
		t.Fatalf("stdout %q", got)
	}
}

// A call that cannot be cancelled any more says how to see what became of
// it, and one that is not there says where the ids are.
func TestApprovalsCancelRefused(t *testing.T) {
	h := approvalHarness(t)
	h.api.on("DELETE "+approvalRoute, session(func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 409, "conflict", "The call is being sent.")
	}))
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "approvals", "cancel", testApprovalID)
	if e.Error != "The call is being sent." || !strings.Contains(e.Action, "'onecli approvals wait "+testApprovalID+"'") {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	h.api.on("DELETE "+approvalRoute, nil)
	e = h.fails(exitcode.CodeNotFound, exitcode.NotFound, "approvals", "cancel", testApprovalID)
	if !strings.Contains(e.Action, "'onecli approvals'") {
		t.Fatalf("action %q", e.Action)
	}
}

// A dry run of a cancel sends nothing.
func TestApprovalsCancelDryRun(t *testing.T) {
	h := approvalHarness(t)
	h.ok("approvals", "cancel", testApprovalID, "--dry-run")
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["method"] != "DELETE" || payload["path"] != approvalRoute {
		t.Fatalf("payload %v", payload)
	}
	if calls := h.api.allCalls(); len(calls) != 0 {
		t.Fatalf("a dry run made calls: %+v", calls)
	}
}

// With no session here the commands say what to do, and call nothing.
func TestApprovalsNeedASession(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	for _, args := range [][]string{{"approvals"}, {"approvals", "wait", testApprovalID}, {"approvals", "cancel", testApprovalID}} {
		if e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, args...); e.Action == "" {
			t.Fatalf("%v: no next step", args)
		}
	}
}

// With a sign-in the commands speak for the session of the vault named,
// and the command to run again names the same vault.
func TestApprovalsWithASignIn(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	waitingRows(h, keptRow)
	h.ok("approvals", "--vault", "team")
	if list := h.list(); len(list) != 1 || list[0]["id"] != testApprovalID {
		t.Fatalf("list = %v", list)
	}
	approvalAnswers(h, inState("sending", nil))
	e := h.fails(exitcode.CodeApprovalPending, exitcode.ApprovalPending,
		"approvals", "wait", testApprovalID, "--vault", "team", "--timeout", "1s")
	if !strings.Contains(e.Action, "'onecli approvals wait "+testApprovalID+" --vault team'") || !strings.HasSuffix(e.Error, "it is sending") {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	for _, call := range h.api.callsTo("GET " + approvalRoute) {
		if call.Auth != "Bearer "+testRunToken || call.Door != doorPerson {
			t.Fatalf("a read went as %q to the %s door", call.Auth, call.Door)
		}
	}
}

// A wait can outlast the time its session had left, and a call that waits
// ends with its session: the wait moves the session's end forward once it
// runs low, and goes on reading with the same token.
func TestApprovalsWaitKeepsTheSessionAlive(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	storedSession(t, h, sessionstore.MinRemaining+400*time.Millisecond)
	approvalAnswers(h, func(w http.ResponseWriter) {
		time.Sleep(600 * time.Millisecond)
		inState("waiting", nil)(w)
	}, inState("waiting", nil))
	h.fails(exitcode.CodeApprovalPending, exitcode.ApprovalPending,
		"approvals", "wait", testApprovalID, "--vault", "team", "--timeout", "3s")
	if n := len(h.api.callsTo("PATCH /v2/agent-sessions/ses_old")); n != 1 {
		t.Fatalf("the session's end was moved forward %d times, want once", n)
	}
	if !extendedWhileWaiting(h) {
		t.Fatal("the session's end was moved when the command opened it, not by the wait")
	}
	reads := h.api.callsTo("GET " + approvalRoute)
	if len(reads) < 2 {
		t.Fatalf("%d reads, want one after the session ran low", len(reads))
	}
	for _, call := range reads {
		if call.Auth != "Bearer "+testRunToken {
			t.Fatalf("a read went as %q", call.Auth)
		}
	}
}

// A session whose end cannot be moved forward still lasts the time it had:
// the wait goes on reading, and says once why it may end early.
func TestApprovalsWaitSaysWhenTheSessionCannotBeExtended(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	// Fresh when the command opens it, and low after the first read.
	storedSession(t, h, sessionstore.MinRemaining+400*time.Millisecond)
	h.api.on("PATCH /v2/agent-sessions/ses_old", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 500, "internal_error", "Try again.")
	})
	approvalAnswers(h, func(w http.ResponseWriter) {
		time.Sleep(600 * time.Millisecond)
		inState("waiting", nil)(w)
	}, inState("waiting", nil), inState("answered", textAnswer(200, "done")))
	h.ok("approvals", "wait", testApprovalID, "--vault", "team", "--timeout", "30s")
	if got := h.stdout.String(); got != "done" {
		t.Fatalf("stdout %q", got)
	}
	const note = "could not move this session's end forward"
	if n := strings.Count(h.stderr.String(), note); n != 1 {
		t.Fatalf("said %d times that the session was not extended, want once: %q", n, h.stderr)
	}
	if n := len(h.api.callsTo("PATCH /v2/agent-sessions/ses_old")); n < 2 {
		t.Fatalf("tried to move the session's end %d times, want once for each read", n)
	}
	if !extendedWhileWaiting(h) {
		t.Fatal("the session's end was tried when the command opened it, not by the wait")
	}
	for _, call := range h.api.callsTo("GET " + approvalRoute) {
		if call.Auth != "Bearer "+testRunToken {
			t.Fatalf("a read went as %q", call.Auth)
		}
	}
}

// extendedWhileWaiting reports whether the first try to move the stored
// session's end came after the wait's first read: the wait asked for it,
// not the command opening a session that was already low.
func extendedWhileWaiting(h *harness) bool {
	h.api.mu.Lock()
	defer h.api.mu.Unlock()
	read := false
	for _, c := range h.api.calls {
		switch c.Method + " " + c.Path {
		case "GET " + approvalRoute:
			read = true
		case "PATCH /v2/agent-sessions/ses_old":
			return read
		}
	}
	return false
}

// Inside an `onecli run` the commands reach the run's session through its
// forwarder, which adds the token.
func TestApprovalsInsideARun(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	// The call that was kept went out through the run's forwarder, which
	// started the session for it. The list only reads with that session.
	if _, err := run.src.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitingRows(h, keptRow)
	h.ok("approvals")
	if list := h.list(); len(list) != 1 || list[0]["id"] != testApprovalID {
		t.Fatalf("list = %v", list)
	}
	approvalAnswers(h, inState("answered", textAnswer(200, "done")))
	h.ok("approvals", "wait", testApprovalID)
	if got := h.stdout.String(); got != "done" {
		t.Fatalf("stdout %q", got)
	}
	if calls := h.api.callsTo("GET " + approvalRoute); len(calls) != 1 || calls[0].Query != "wait=30" ||
		calls[0].Auth != "Bearer "+testRunToken {
		t.Fatalf("calls = %+v", calls)
	}
	h.api.on("DELETE "+approvalRoute, session(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	h.ok("approvals", "cancel", testApprovalID)
	h.mustNotContain(testRunToken)
}

// sum is the pauses of a harness added up.
func sum(pauses []time.Duration) time.Duration {
	var total time.Duration
	for _, d := range pauses {
		total += d
	}
	return total
}
