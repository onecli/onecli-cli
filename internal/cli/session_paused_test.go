package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// pausedWordsFromServer is what the API says to a paused session's own
// token. The CLI prints it as it is.
const pausedWordsFromServer = "This agent session is paused: Grace Hopper can no longer use this vault. Tell your person. It works again when they can."

func pausedAnswerFor(w http.ResponseWriter, _ *http.Request) {
	writeV2Error(w, 401, sessionPausedCode, pausedWordsFromServer)
}

// A paused session's token is refused with its own code. In the session's
// place that is never "connect again": every command prints the server's
// sentence and stops, nothing is started, and the place keeps its files.
// (exec with a session held here asks the API nothing: its command meets
// the gateway's own refusal.)
func TestAPausedSessionInItsOwnPlaceIsNeverToldToConnect(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		stdin string
		code  string
		exit  int
	}{
		{name: "status", args: []string{"status"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "services", args: []string{"services"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "check", args: []string{"check", "GET", "https://api.github.com/user"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "request", args: []string{"request", "svc_2", "--no-wait"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "disconnect", args: []string{"disconnect"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "connect with another token", args: []string{"connect", "--token", "-"}, stdin: "oc_agent_other_token_0000000000000000\n",
			code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
		{name: "connect by asking", args: []string{"connect"}, code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, dir := sessionHome(t)
			writeEnvFile(t, dir)
			h := newHarness(t)
			h.in = tc.stdin
			for _, route := range []string{"GET /v2/agent-sessions/me", "DELETE /v2/agent-sessions/me", "GET /v2/agent-sessions/me/services",
				routeCheck, routeAsk} {
				h.api.on(route, pausedAnswerFor)
			}
			e := h.fails(tc.code, tc.exit, tc.args...)
			if !strings.Contains(e.Error, pausedWordsFromServer) {
				t.Fatalf("the server's sentence is not shown: %q", e.Error)
			}
			if e.Action != actionPaused && !strings.Contains(e.Action, "was not ended and nothing was removed") {
				t.Fatalf("action %q", e.Action)
			}
			if strings.Contains(e.Action, "connect first") || strings.Contains(e.Action, "asks your person to start") {
				t.Fatalf("a paused session is told to connect: %q", e.Action)
			}
			for _, c := range h.api.allCalls() {
				if c.Method == http.MethodPost && (c.Path == "/v2/agent-sessions" || c.Path == "/v2/agent-session-requests") {
					t.Fatalf("a session was started or asked for: %s %s", c.Method, c.Path)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); err != nil {
				t.Fatal("agent.env is gone though the session is not over")
			}
			h.mustNotContain(testToken)
		})
	}
}

// Inside a signed-in run, a paused answer reaches the agent's command as
// it is, and the run's forwarder starts no other session for it.
func TestAPausedSessionInsideARunStartsNoOther(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	h.ok("status")
	started := run.sessions.count()
	h.api.on("GET /v2/agent-sessions/me", pausedAnswerFor)
	e := h.fails(exitcode.CodeSessionPaused, exitcode.AuthRequired, "status")
	if e.Error != pausedWordsFromServer || e.Action != actionPaused {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	if got := run.sessions.count(); got != started {
		t.Fatalf("%d sessions started for a paused one", got-started)
	}
}

// The same after a proxied call of the agent was refused for the pause:
// the run's forwarder has heard of it by then, and its own commands must
// still say paused, not that the run stopped and to connect.
func TestAPausedSessionInsideARunSaysPausedAfterARefusedCall(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	h.ok("status")
	run.sessions.status = "paused"
	sess, err := run.src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if run.src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(run.src.proxyUser, sess.Token)}) {
		t.Fatal("tried again on a paused session")
	}
	h.api.on("GET /v2/agent-sessions/me", pausedAnswerFor)
	e := h.fails(exitcode.CodeSessionPaused, exitcode.AuthRequired, "status")
	if e.Error != pausedWordsFromServer || e.Action != actionPaused {
		t.Fatalf("error %q, action %q", e.Error, e.Action)
	}
	if got := run.sessions.count(); got != 1 {
		t.Fatalf("%d sessions started", got)
	}
}

// An ended or run-out session's token gets session_over, and that is the
// opposite case: the session never comes back, so the place is told to
// connect again, disconnect clears its files, and connect may replace it.
func TestASessionThatIsOverIsToldToConnectAgain(t *testing.T) {
	over := func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 401, "session_over", "This agent session has ended or run out.")
	}
	t.Run("status says to connect", func(t *testing.T) {
		_, dir := sessionHome(t)
		writeEnvFile(t, dir)
		h := newHarness(t)
		h.api.on("GET /v2/agent-sessions/me", over)
		e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "status")
		if e.Error != "This agent session has ended or run out." || e.Action != actionConnect {
			t.Fatalf("error %q, action %q", e.Error, e.Action)
		}
	})
	t.Run("disconnect clears the place", func(t *testing.T) {
		_, dir := sessionHome(t)
		writeEnvFile(t, dir)
		h := newHarness(t)
		h.api.on("DELETE /v2/agent-sessions/me", over)
		h.ok("disconnect")
		if res := h.object(); res["ended"] != true || res["agent_env_deleted"] != true {
			t.Fatalf("result = %v", res)
		}
		if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
			t.Fatal("agent.env still there")
		}
	})
	t.Run("connect may replace it", func(t *testing.T) {
		_, dir := sessionHome(t)
		writeEnvFile(t, dir)
		h := newHarness(t)
		h.api.on("GET /v2/agent-sessions/me", over)
		h.api.on(routeRequests, func(w http.ResponseWriter, _ *http.Request) { writeV2Error(w, 503, "unavailable", "Later.") })
		// It gets as far as asking: the held session did not stop it.
		h.fails(exitcode.CodeUnavailable, exitcode.Error, "connect")
		if n := len(h.api.callsTo(routeRequests)); n != 1 {
			t.Fatalf("%d requests for a new session", n)
		}
	})
}
