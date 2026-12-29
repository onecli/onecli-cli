package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// testRun is the forwarder of one `onecli run` with a sign-in, serving in
// this process as the detached helper does.
type testRun struct {
	handle   string
	proxyURL string
	ln       *net.TCPListener
	sessions *signInSessions
	src      *sessionSource
}

// startTestRun starts a run's forwarder on vault Team for services (nil:
// all), and then takes the sign-in away: what the agent's commands do
// from here, they do without the person's key.
func startTestRun(t *testing.T, services []string) (*harness, *testRun) {
	t.Helper()
	h, s := sessionHarness(t, sessionVaults[:1])
	src, err := h.factory().sessionSourceFor(t.Context(), "team")
	if err != nil {
		t.Fatal(err)
	}
	src.own(services, runSessionName("claude"))
	ln, err := localproxy.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	password, secret := rand.Text(), rand.Text()
	go func() {
		_ = sessionForwarderServer(src, password, secret).Serve(ln)
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	h.key = ""
	return h, &testRun{handle: runHandle(port, secret), proxyURL: localProxyURL(sessionenv.ProxyName{}, password, port), ln: ln, sessions: s, src: src}
}

// inside sets the environment the run gives its agent.
func (r *testRun) inside(t *testing.T) {
	t.Helper()
	t.Setenv(runSessionVar, r.handle)
	for _, kv := range sessionenv.ProxyPairs(r.proxyURL, "localhost,127.0.0.1") {
		t.Setenv(kv[0], kv[1])
	}
}

// call sends one request to the forwarder itself and returns the status
// and the body. host "" means the forwarder's own address.
func (r *testRun) call(t *testing.T, method, path, host string, header map[string]string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+r.ln.Addr().String()+path, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

// The agent a signed-in run starts gets the run's handle and the local
// proxy: never the person's key, from the variable or from the stored
// sign-in, never a session token, and no vault to use the sign-in with.
func TestRunChildEnvHoldsNoKeyAndNoToken(t *testing.T) {
	sessionHome(t)
	t.Setenv(config.APIKeyVar, testKey)
	t.Setenv(sessionenv.TokenVar, testToken)
	t.Setenv(vaultEnvVar, "team")
	t.Setenv(runSessionVar, "http://127.0.0.1:1/"+rand.Text()) // an outer run's
	sess := sessionstore.Session{VaultID: "vlt_1", Token: testRunToken, CAPEM: testPEM}
	handle := runHandle(4242, rand.Text())
	f := NewFactory("test")
	env := f.sessionChildEnv(runForwarderConfig(sess, "http://onecli:pw@127.0.0.1:4242", handle, true), "/tmp/bundle.pem")
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		if name == config.APIKeyVar || name == sessionenv.TokenVar || name == vaultEnvVar ||
			strings.Contains(value, testKey) || strings.Contains(value, testToken) {
			t.Errorf("the agent's environment has %s", name)
		}
	}
	if !slices.Contains(env, runSessionVar+"="+handle) {
		t.Error("the agent's environment lacks this run's handle")
	}
	if !slices.Contains(env, "HTTPS_PROXY=http://onecli:pw@127.0.0.1:4242") {
		t.Error("the agent's proxy is not the run's forwarder")
	}
	// A run with the session held here hands the token on, as it holds
	// it already, and still never the key.
	held := f.childEnv(runForwarderConfig(sess, "http://x", handle, false), "", false)
	if slices.ContainsFunc(held, func(kv string) bool { return strings.HasPrefix(kv, config.APIKeyVar+"=") }) {
		t.Error("the key passed on")
	}
}

// Inside a run, the agent's own commands need the run's handle and
// nothing else: the forwarder makes each call with the session's token.
func TestTheAgentsOwnCommandsInsideARun(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		route string
	}{
		{"status", []string{"status"}, "GET /v2/agent-sessions/me"},
		{"services", []string{"services"}, "GET /v2/agent-sessions/me/services"},
		{"check", []string{"check", "GET", "https://api.github.com/user"}, routeCheck},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, run := startTestRun(t, nil)
			run.inside(t)
			h.ok(tc.args...)
			h.mustNotContain(testToken, testRunToken, testKey)
			calls := h.api.callsTo(tc.route)
			if len(calls) == 0 {
				t.Fatalf("no call to %s", tc.route)
			}
			for _, c := range calls {
				if c.Auth != "Bearer "+testRunToken {
					t.Errorf("%s carried %q, want the run's session token", tc.route, c.Auth)
				}
			}
			if tc.name == "status" && h.object()["token_source"] != "onecli run" {
				t.Errorf("status = %s", h.stdout)
			}
		})
		t.Run(tc.name+" after the run ended", func(t *testing.T) {
			h, run := startTestRun(t, nil)
			run.inside(t)
			_ = run.ln.Close()
			// Signed in again: it must still not fall back to the sign-in.
			h.key = testKey
			started := run.sessions.count()
			e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, tc.args...)
			if e.Error != "this command's onecli run has ended" || !strings.Contains(e.Action, "onecli run") {
				t.Errorf("error %q, action %q", e.Error, e.Action)
			}
			if run.sessions.count() != started || len(h.api.callsTo(tc.route)) != 0 {
				t.Error("the command went on with the person's sign-in")
			}
		})
	}
}

// The order an agent command picks its session in: the token in the
// environment, then the run it is inside, then agent.env, then the
// sign-in. A vault named outright asks for the sign-in.
func TestWhichSessionACommandUses(t *testing.T) {
	cases := []struct {
		name                       string
		token, inRun, file, signIn bool
		args                       []string
		want                       string
	}{
		{name: "the token wins over a run", token: true, inRun: true, file: true, signIn: true, want: "ONECLI_AGENT_TOKEN"},
		{name: "the run wins over agent.env", inRun: true, file: true, signIn: true, want: "onecli run"},
		{name: "the run wins over the sign-in", inRun: true, signIn: true, want: "onecli run"},
		{name: "agent.env wins over the sign-in", file: true, signIn: true, want: "agent.env"},
		{name: "the sign-in is last", signIn: true, want: "sign-in"},
		{name: "a vault named asks for the sign-in", token: true, inRun: true, file: true, signIn: true,
			args: []string{"--vault", "team"}, want: "sign-in"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, run := startTestRun(t, nil)
			if tc.inRun {
				run.inside(t)
			}
			if tc.token {
				t.Setenv(sessionenv.TokenVar, testToken)
			}
			if tc.file {
				dir, _ := sessionenv.Dir()
				writeEnvFile(t, dir)
			}
			if tc.signIn {
				h.key = testKey
			}
			h.ok(append([]string{"status"}, tc.args...)...)
			if got := h.object()["token_source"]; got != tc.want {
				t.Fatalf("token_source = %v, want %s", got, tc.want)
			}
		})
	}
}

// The forwarder makes the session's own calls and no other: every listed
// call reaches the API with the token added, and anything else is a 404
// the API never sees.
func TestTheForwarderServesOnlyTheSessionsOwnCalls(t *testing.T) {
	h, run := startTestRun(t, nil)
	_, secretPath, _ := strings.Cut(strings.TrimPrefix(run.handle, "http://"), "/")
	base := "/" + secretPath
	// path is the route's pattern, and at a path it serves when the
	// pattern is not one itself.
	const oneApproval = "/v2/agent-sessions/me/approvals/" + approvalIDPattern
	served := []struct{ method, path, at string }{
		{"GET", "/v2/agent-sessions/me", ""},
		{"GET", "/v2/agent-sessions/me/services", ""},
		{"POST", "/v2/agent-sessions/me/check", ""},
		{"GET", "/v2/agent-sessions/me/approvals", ""},
		{"GET", oneApproval, approvalRoute},
		{"DELETE", oneApproval, approvalRoute},
	}
	approvalAnswers(h, inState("waiting", nil))
	h.api.on("DELETE "+approvalRoute, session(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	// The list is these and no other: a route added to it is added here.
	if len(sessionCallRoutes) != len(served) {
		t.Fatalf("the forwarder serves %d routes, and %d are named here", len(sessionCallRoutes), len(served))
	}
	for i, c := range served {
		if r := sessionCallRoutes[i]; r.method != c.method || r.path.String() != "^"+c.path+"$" {
			t.Fatalf("route %d is %s %s, want %s %s", i, r.method, r.path, c.method, c.path)
		}
	}
	for _, c := range served {
		c.path = cmp.Or(c.at, c.path)
		t.Run("served "+c.method+" "+c.path, func(t *testing.T) {
			// What the caller sends as its own authorization is dropped.
			status, header, body := run.call(t, c.method, base+c.path, "", map[string]string{
				"Authorization": "Bearer oc_agent_someone_ELSE", "Content-Type": "application/json"})
			if status < 200 || status > 299 {
				t.Fatalf("status %d: %s", status, body)
			}
			calls := h.api.callsTo(c.method + " " + c.path)
			if len(calls) == 0 || calls[len(calls)-1].Auth != "Bearer "+testRunToken {
				t.Fatalf("the API saw %+v", calls)
			}
			if strings.Contains(body, testRunToken) || header.Get("Access-Control-Allow-Origin") != "" {
				t.Fatalf("answer: %v %s", header, body)
			}
		})
	}
	// Only the listed query parameters pass.
	run.call(t, "GET", base+"/v2/agent-sessions/me/services?limit=5&cursor=c2&vault=other", "", nil)
	calls := h.api.callsTo("GET /v2/agent-sessions/me/services")
	if q := calls[len(calls)-1].Query; q != "cursor=c2&limit=5" {
		t.Fatalf("query passed on: %q", q)
	}

	// The read of the held calls takes no query.
	run.call(t, "GET", base+"/v2/agent-sessions/me/approvals?vault=other&limit=5", "", nil)
	calls = h.api.callsTo("GET /v2/agent-sessions/me/approvals")
	if q := calls[len(calls)-1].Query; q != "" {
		t.Fatalf("query passed on: %q", q)
	}

	// The read of one call passes how long the API may hold it, and
	// nothing else.
	run.call(t, "GET", base+approvalRoute+"?wait=30&vault=other", "", nil)
	calls = h.api.callsTo("GET " + approvalRoute)
	if q := calls[len(calls)-1].Query; q != "wait=30" {
		t.Fatalf("query passed on: %q", q)
	}

	before := len(h.api.allCalls())
	refused := []struct {
		name, method, path, host string
		header                   map[string]string
		status                   int
	}{
		{name: "ending the session", method: "DELETE", path: base + "/v2/agent-sessions/me", status: 404},
		{name: "another method", method: "PUT", path: base + "/v2/agent-sessions/me", status: 404},
		{name: "a person's route", method: "GET", path: base + "/v2/vaults", status: 404},
		{name: "starting a session", method: "POST", path: base + "/v2/agent-sessions", status: 404},
		{name: "another session", method: "GET", path: base + "/v2/agent-sessions/ses_1", status: 404},
		{name: "a path that climbs", method: "GET", path: base + "/v2/agent-sessions/me/..%2F..%2Fvaults", status: 404},
		{name: "a path under a served one", method: "GET", path: base + "/v2/agent-sessions/me/services/svc_1", status: 404},
		{name: "answering a held call", method: "POST", path: base + "/v2/agent-sessions/me/approvals", status: 404},
		{name: "answering one held call", method: "PATCH", path: base + approvalRoute, status: 404},
		{name: "an approval id that climbs", method: "GET", path: base + "/v2/agent-sessions/me/approvals/..%2F..%2Fme", status: 404},
		{name: "a path under one call", method: "GET", path: base + approvalRoute + "/decision", status: 404},
		{name: "a person's held calls", method: "GET", path: base + "/v2/approvals", status: 404},
		{name: "a preflight", method: "OPTIONS", path: base + "/v2/agent-sessions/me", status: 404},
		{name: "no secret", method: "GET", path: "/v2/agent-sessions/me", status: 404},
		{name: "a wrong secret", method: "GET", path: "/" + rand.Text() + "/v2/agent-sessions/me", status: 404},
		{name: "a name that resolves here", method: "GET", path: base + "/v2/agent-sessions/me",
			host: "rebind.example.com:" + run.ln.Addr().String()[len("127.0.0.1:"):], status: 403},
		{name: "localhost is not its address", method: "GET", path: base + "/v2/agent-sessions/me",
			host: "localhost:" + run.ln.Addr().String()[len("127.0.0.1:"):], status: 403},
		{name: "a web page", method: "POST", path: base + "/v2/agent-sessions/me/check",
			header: map[string]string{"Origin": "https://evil.example.com"}, status: 403},
	}
	for _, c := range refused {
		t.Run("refused "+c.name, func(t *testing.T) {
			status, header, body := run.call(t, c.method, c.path, c.host, c.header)
			if status != c.status {
				t.Fatalf("status %d, want %d: %s", status, c.status, body)
			}
			if c.status == 404 && !strings.Contains(body, sessionapi.NotServedCode) {
				t.Fatalf("body %s", body)
			}
			for k := range header {
				if strings.HasPrefix(k, "Access-Control-") {
					t.Fatalf("a CORS header: %s", k)
				}
			}
			if strings.Contains(body, testRunToken) {
				t.Fatal("the answer holds the token")
			}
		})
	}
	if got := len(h.api.allCalls()); got != before {
		t.Fatalf("%d refused calls reached the API", got-before)
	}
}

// The read of the held calls only looks: it goes with the session the run
// holds now, and with no live one it answers 503 without a call. So a
// command that makes no calls of its own does not keep the run's session
// alive because `onecli exec` watches it.
func TestTheRunsReadOfHeldCallsOnlyLooks(t *testing.T) {
	h, run := startTestRun(t, nil)
	_, secretPath, _ := strings.Cut(strings.TrimPrefix(run.handle, "http://"), "/")
	base := "/" + secretPath
	const read = "/v2/agent-sessions/me/approvals"
	changes := func() int {
		run.sessions.mu.Lock()
		defer run.sessions.mu.Unlock()
		return len(run.sessions.started) + len(run.sessions.extended) + len(run.sessions.ended)
	}
	noLive := func(when string) {
		t.Helper()
		calls, before := len(h.api.allCalls()), changes()
		for range 3 {
			if status, _, body := run.call(t, "GET", base+read, "", nil); status != http.StatusServiceUnavailable {
				t.Fatalf("%s: status %d, want 503: %s", when, status, body)
			}
		}
		if n := len(h.api.allCalls()); n != calls || changes() != before {
			t.Fatalf("%s: the read made %d calls and %d changes", when, n-calls, changes()-before)
		}
	}

	noLive("before the run has a session")

	if _, err := run.src.Session(t.Context()); err != nil {
		t.Fatal(err)
	}
	endsIn := func(d time.Duration) {
		run.src.mu.Lock()
		run.src.cur.ExpiresAt = time.Now().Add(d)
		run.src.mu.Unlock()
	}
	// A token works until its session runs out, also when it runs low.
	for i, left := range []time.Duration{time.Hour, sessionstore.MinRemaining / 2} {
		endsIn(left)
		before := changes()
		if status, _, body := run.call(t, "GET", base+read, "", nil); status != http.StatusOK || !strings.Contains(body, testApproveLink) {
			t.Fatalf("%s left: status %d: %s", left, status, body)
		}
		if asks := h.api.callsTo("GET " + read); len(asks) != i+1 || asks[i].Auth != "Bearer "+testRunToken || changes() != before {
			t.Fatalf("%s left: asks %+v, %d changes", left, asks, changes()-before)
		}
	}

	endsIn(-time.Second)
	noLive("with a session that ran out")
}

// `onecli run --services <a>`, then the agent's `onecli services`: the
// run's session, with only a, and not the sign-in's shared session.
func TestServicesInsideARunAreTheRunsOwn(t *testing.T) {
	const runToken = "oc_agent_run_TOKEN456"
	h, run := startTestRun(t, []string{"svc_1"})
	run.sessions.token = func(int) string { return runToken }
	h.api.on("GET /v2/agent-sessions/me/services", func(w http.ResponseWriter, r *http.Request) {
		all := []any{
			map[string]any{"id": "svc_1", "kind": "app", "name": "GitHub", "app": "github", "hosts": []string{"api.github.com"}, "allows": []string{}, "state": "working"},
			map[string]any{"id": "svc_2", "kind": "api_key", "name": "Stripe", "hosts": []string{"api.stripe.com"}, "allows": []string{}, "state": "working"},
		}
		switch r.Header.Get("Authorization") {
		case "Bearer " + runToken:
			writeJSON(w, 200, map[string]any{"data": all[:1], "nextCursor": nil})
		case "Bearer " + testToken:
			writeJSON(w, 200, map[string]any{"data": all, "nextCursor": nil})
		default:
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
		}
	})
	run.inside(t)
	// The person is signed in and has a shared session for the whole
	// vault: the agent's command must not use either.
	h.key = testKey
	storedSession(t, h, sessionstore.MinRemaining*4)
	h.ok("services")
	if l := h.list(); len(l) != 1 || l[0]["id"] != "svc_1" {
		t.Fatalf("services = %s", h.stdout)
	}
	started := run.sessions.started
	if len(started) != 1 || string(mustJSON(t, started[0]["services"])) != `["svc_1"]` {
		t.Fatalf("sessions started: %v", started)
	}
}

// `onecli exec` inside a run starts the command as it is: its proxy is
// the run's already. It never starts a session of the sign-in's.
func TestExecInsideARun(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	h.key = testKey
	t.Setenv(config.APIKeyVar, testKey)
	h.ok("exec", "--", "env")
	env := h.stdout.String()
	// The proxy is the run's, under a user name that says the command.
	proxy := envLookup(strings.Split(env, "\n"), "HTTPS_PROXY")
	if !strings.HasSuffix(proxy, strings.TrimPrefix(run.proxyURL, "http://"+localproxy.Username)) || !strings.Contains(env, runSessionVar+"="+run.handle+"\n") {
		t.Fatalf("the command's environment changed:\n%s", env)
	}
	if strings.Contains(env, testKey) || strings.Contains(env, testToken) || strings.Contains(env, testRunToken) {
		t.Fatalf("the command got a key or a token:\n%s", env)
	}
	if run.sessions.count() != 0 {
		t.Fatal("a session was started with the sign-in")
	}

	// What the command says of its calls changes only the user name the
	// forwarder gets: the run and the command, and the service of
	// --service-id.
	said := func(args ...string) sessionenv.ProxyName {
		t.Helper()
		h.ok(append([]string{"exec"}, args...)...)
		env := strings.Split(h.stdout.String(), "\n")
		first := envLookup(env, "HTTPS_PROXY")
		name, password := saidBy(t, first)
		if _, runs := saidBy(t, run.proxyURL); password != runs {
			t.Fatalf("%v: the proxy is not the run's", args)
		}
		for _, k := range proxyVarNames() {
			if !slices.Contains(env, k+"="+first) {
				t.Errorf("%v: child env lacks %s as HTTPS_PROXY has it", args, k)
			}
		}
		return name
	}
	if name := said("--", "env"); name.Command != "env" || len(name.Run) != 22 || name.ServiceID != "" {
		t.Fatalf("the command says %+v", name)
	}
	if name := said("--service-id", "svc_2", "--", "env"); name.Command != "env" || name.ServiceID != "svc_2" {
		t.Fatalf("the command says %+v", name)
	}
	if name := said("--service-id", "svc_2", "--", "env", "A="+strings.Repeat("a", sessionenv.MaxCommandBytes)); name != (sessionenv.ProxyName{ServiceID: "svc_2"}) {
		t.Fatalf("a command line over 512 bytes says %+v", name)
	}
	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--service-id", "svc_none", "--", "env")

	// A command line over 512 bytes with no service says nothing, so the
	// proxy settings stay as they were: the forwarder takes its own user
	// name, and refuses the plain one a name that says nothing would be.
	t.Run("a command line over 512 bytes", func(t *testing.T) {
		long := "A=" + strings.Repeat("a", sessionenv.MaxCommandBytes)
		accepted := func(proxy string) bool {
			t.Helper()
			u, err := url.Parse(proxy)
			if err != nil || u.User == nil {
				t.Fatalf("the proxy is %q", proxy)
			}
			password, _ := u.User.Password()
			conn, err := net.Dial("tcp", u.Host)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			// A port nothing listens on: an accepted user gets past the
			// forwarder and fails beyond it, never with a 407.
			_, _ = fmt.Fprintf(conn, "GET http://127.0.0.1:1/ HTTP/1.1\r\nHost: 127.0.0.1:1\r\nProxy-Authorization: %s\r\nConnection: close\r\n\r\n",
				localproxy.BasicAuth(u.User.Username(), password))
			_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				t.Fatalf("the forwarder gave no answer: %v", err)
			}
			return !strings.Contains(line, " 407 ")
		}
		if name := said("--", "env", long); name != (sessionenv.ProxyName{}) {
			t.Fatalf("a command line over 512 bytes says %+v", name)
		}
		env := strings.Split(h.stdout.String(), "\n")
		for _, k := range proxyVarNames() {
			if got := envLookup(env, k); got != run.proxyURL {
				t.Errorf("%s changed for a command that says nothing", k)
			}
		}
		if !accepted(envLookup(env, "HTTPS_PROXY")) {
			t.Fatal("the run's forwarder refuses the user name of a command line over 512 bytes")
		}
		// Inside a command that says something, that name stays too.
		outer := sessionenv.ProxyName{ServiceID: "svc_1", Run: "AAAAAAAAAAAAAAAAAAAAAA", Command: "make deploy"}
		outerURL := strings.Replace(run.proxyURL, "//onecli:", "//"+outer.String()+":", 1)
		for _, kv := range sessionenv.ProxyPairs(outerURL, "localhost,127.0.0.1") {
			t.Setenv(kv[0], kv[1])
		}
		if name := said("--", "env", long); name != outer {
			t.Fatalf("inside %+v a command line over 512 bytes says %+v", outer, name)
		}
		if got := envLookup(strings.Split(h.stdout.String(), "\n"), "HTTPS_PROXY"); got != outerURL || !accepted(got) {
			t.Fatal("the proxy of a command line over 512 bytes changed inside a command that says something, or is refused")
		}
	})

	t.Run("inside a command that already says something", func(t *testing.T) {
		outerRun := sessionenv.ProxyName{Run: "AAAAAAAAAAAAAAAAAAAAAA", Command: "make deploy"}
		withService := sessionenv.ProxyName{ServiceID: "svc_1", Run: outerRun.Run, Command: outerRun.Command}
		for _, tc := range []struct {
			outer sessionenv.ProxyName
			flags []string
			want  sessionenv.ProxyName
		}{
			{outer: outerRun, want: outerRun},
			{outer: outerRun, flags: []string{"--service-id", "svc_2"},
				want: sessionenv.ProxyName{ServiceID: "svc_2", Run: outerRun.Run, Command: outerRun.Command}},
			{outer: withService, want: withService},
			{outer: withService, flags: []string{"--service-id", "svc_2"},
				want: sessionenv.ProxyName{ServiceID: "svc_2", Run: outerRun.Run, Command: outerRun.Command}},
		} {
			for _, kv := range sessionenv.ProxyPairs(strings.Replace(run.proxyURL, "//onecli:", "//"+tc.outer.String()+":", 1), "localhost,127.0.0.1") {
				t.Setenv(kv[0], kv[1])
			}
			if got := said(append(tc.flags, "--", "env")...); got != tc.want {
				t.Errorf("inside %+v with %v the command says %+v, want %+v", tc.outer, tc.flags, got, tc.want)
			}
		}
		// An outer service alone: the run and the command are this exec's.
		for _, kv := range sessionenv.ProxyPairs(strings.Replace(run.proxyURL, "//onecli:", "//service-svc_1:", 1), "localhost,127.0.0.1") {
			t.Setenv(kv[0], kv[1])
		}
		if got := said("--", "env"); got.ServiceID != "svc_1" || got.Command != "env" || len(got.Run) != 22 {
			t.Errorf("inside a service the command says %+v", got)
		}
	})
	t.Run("a proxy that is not the run's", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "http://corp-proxy:3128")
		e := h.fails(exitcode.CodeValidation, exitcode.Error, "exec", "--service-id", "svc_2", "--", "env")
		if want := "--service-id needs the proxy settings onecli run made, and HTTPS_PROXY is not one of them"; e.Error != want {
			t.Errorf("error %q, want %q", e.Error, want)
		}
		// With no service to name the command runs as it is: nothing is
		// said, and nothing is refused.
		h.ok("exec", "--", "env")
		if env := strings.Split(h.stdout.String(), "\n"); envLookup(env, "HTTPS_PROXY") != "http://corp-proxy:3128" {
			t.Errorf("the proxy of the command changed: %q", envLookup(env, "HTTPS_PROXY"))
		}
	})

	h.ok("exec", "--dry-run", "--", "env")
	_ = run.ln.Close()
	if e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "exec", "--", "env"); e.Error != "this command's onecli run has ended" {
		t.Fatalf("error %q", e.Error)
	}
}

// `onecli run` inside a run is refused: the command is behind the gateway
// already, and a second run would start a session of the sign-in's.
func TestRunInsideARunIsRefused(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	h.key = testKey
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "run", "--", "sh")
	if !strings.Contains(e.Error, "already inside onecli run") || run.sessions.count() != 0 {
		t.Fatalf("error %q, %d sessions", e.Error, run.sessions.count())
	}
}

// `onecli connect` inside a run is refused in every form, a dry run too:
// the run has its session, the agent's calls would not use a new one (they
// go to the run's forwarder), and a new one would outlive the run. Nothing
// is asked, started or written.
func TestConnectInsideARunIsRefused(t *testing.T) {
	for _, args := range [][]string{
		{"connect"},
		{"connect", "--dry-run"},
		{"connect", "--from-env"},
		{"connect", "--vault", "Team"},
		{"connect", "--vault", "Team", "--dry-run"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h, run := startTestRun(t, nil)
			run.inside(t)
			h.key = testKey
			dir, err := sessionenv.Dir()
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, "--from-env") {
				t.Setenv(sessionenv.TokenVar, testToken)
			}
			before := len(h.api.allCalls())
			e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
			if !strings.Contains(e.Error, "already inside onecli run, which has its own agent session") ||
				!strings.Contains(e.Action, "whoever can manage your session") {
				t.Fatalf("error %q, action %q", e.Error, e.Action)
			}
			if n := len(h.api.allCalls()) - before; n != 0 || run.sessions.count() != 0 {
				t.Fatalf("%d calls, %d sessions started", n, run.sessions.count())
			}
			if _, err := os.Stat(filepath.Join(dir, sessionenv.FileName)); !os.IsNotExist(err) {
				t.Fatal("agent.env was written")
			}
		})
	}
}

// Inside a run, a session that is over is never answered with "connect":
// connect is refused there. The next step is the person's.
func TestASessionOverInsideARunIsNotToldToConnect(t *testing.T) {
	h, run := startTestRun(t, nil)
	run.inside(t)
	h.ok("status")
	run.src.mu.Lock()
	run.src.stop("the run's session stopped")
	run.src.mu.Unlock()
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "status")
	if strings.Contains(e.Action, "onecli connect") || e.Action != actionRunAgain {
		t.Fatalf("action %q", e.Action)
	}
}

// A handle that is not one a run makes is never called.
func TestAHandleFromElsewhereIsRefused(t *testing.T) {
	for _, bad := range []string{"https://evil.example.com/" + rand.Text(), "http://127.0.0.1:80/short",
		"http://10.0.0.1:80/" + rand.Text(), "http://127.0.0.1:80/" + rand.Text() + "/more", "x"} {
		t.Run(bad, func(t *testing.T) {
			sessionHome(t)
			t.Setenv(runSessionVar, bad)
			h := newHarness(t)
			h.fails(exitcode.CodeValidation, exitcode.Error, "services")
			if len(h.api.allCalls()) != 0 {
				t.Fatal("a call was made")
			}
		})
	}
}

// Under --enforce the agent reaches one address: the enforce forwarder.
// Its own commands call that, and it hands them to the session forwarder
// behind it, which still decides what is served.
func TestTheAgentsOwnCommandsInsideAnEnforcedRun(t *testing.T) {
	h, run := startTestRun(t, nil)
	ln, err := localproxy.Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		_ = (&localproxy.Server{
			Upstream: func(context.Context) (localproxy.Upstream, error) { return localproxy.Upstream{}, errors.New("unused") },
			Local:    relaySessionCalls(run.handle),
		}).Serve(ln)
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	outer := enforcedRunHandle(run.handle, port)
	if !runHandleRE.MatchString(outer) || !strings.Contains(outer, ":"+strconv.Itoa(int(port))+"/") ||
		outer[strings.LastIndex(outer, "/"):] != run.handle[strings.LastIndex(run.handle, "/"):] {
		t.Fatalf("handle %q from %q", outer, run.handle)
	}
	if enforcedRunHandle("", port) != "" {
		t.Fatal("a run with no handle got one")
	}
	t.Setenv(runSessionVar, outer)
	h.ok("services")
	if c := h.api.callsTo("GET /v2/agent-sessions/me/services"); len(c) == 0 || c[0].Auth != "Bearer "+testRunToken {
		t.Fatalf("calls %+v", c)
	}

	before := len(h.api.allCalls())
	relayed := &testRun{ln: ln}
	secret := outer[strings.LastIndex(outer, "/"):]
	for name, c := range map[string]struct {
		method, path string
		header       map[string]string
		status       int
	}{
		"a call that is not listed": {"GET", secret + "/v2/vaults", nil, 404},
		"a wrong secret":            {"GET", "/" + rand.Text() + "/v2/agent-sessions/me", nil, 404},
		"a web page":                {"GET", secret + "/v2/agent-sessions/me", map[string]string{"Origin": "https://evil.example.com"}, 403},
	} {
		if status, _, body := relayed.call(t, c.method, c.path, "", c.header); status != c.status {
			t.Errorf("%s: status %d, want %d: %s", name, status, c.status, body)
		}
	}
	if got := len(h.api.allCalls()); got != before {
		t.Fatalf("%d refused calls reached the API", got-before)
	}

	// The session forwarder is gone: the run is over.
	_ = run.ln.Close()
	if e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "services"); e.Error != "this command's onecli run has ended" {
		t.Fatalf("error %q", e.Error)
	}
}

// The run's forwarder passes on its own user name and one that names a
// service, a run with its command, or all three, and no other: a command cannot make up a user
// name for the gateway.
func TestTheRunsForwarderTakesOnlyItsOwnUsersNames(t *testing.T) {
	_, run := startTestRun(t, nil)
	u, err := url.Parse(run.proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	password, _ := u.User.Password()
	for user, refused := range map[string]bool{
		localproxy.Username: false,
		"service-svc_1":     false,
		"run-AAAAAAAAAAAAAAAAAAAAAA.cmd-Z2ggcHIgbGlzdA":               false,
		"service-svc_1.run-AAAAAAAAAAAAAAAAAAAAAA.cmd-Z2ggcHIgbGlzdA": false,
		"run-AAAAAAAAAAAAAAAAAAAAAA":                                  true,
		"cmd-Z2ggcHIgbGlzdA":                                          true,
		"someone":                                                     true,
		"service-":                                                    true,
		"service-svc 1":                                               true,
		"service-svc_1.someone":                                       true,
		"open":                                                        true,
		sessionenv.ProxyUser:                                          true,
	} {
		conn, err := net.Dial("tcp", u.Host)
		if err != nil {
			t.Fatal(err)
		}
		// A port nothing listens on: an accepted user gets past the
		// forwarder and fails beyond it, never with a 407.
		_, _ = fmt.Fprintf(conn, "GET http://127.0.0.1:1/ HTTP/1.1\r\nHost: 127.0.0.1:1\r\nProxy-Authorization: %s\r\nConnection: close\r\n\r\n",
			localproxy.BasicAuth(user, password))
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, _ := bufio.NewReader(conn).ReadString('\n')
		_ = conn.Close()
		if got := strings.Contains(line, " 407 "); got != refused {
			t.Errorf("user %q: answer %q, refused = %v, want %v", user, strings.TrimSpace(line), got, refused)
		}
	}
}
