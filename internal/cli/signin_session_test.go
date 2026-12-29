package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

var sessionVaults = []api.Vault{
	{ID: "vlt_1", Name: "Team", Slug: new("team")},
	{ID: "vlt_2", Name: "Production", Slug: new("production")},
}

// signInSessions is the agent sessions a sign-in started on the fake API.
type signInSessions struct {
	mu sync.Mutex
	// gateway is the address new sessions name.
	gateway string
	// token gives the nth session's token (from 1).
	token func(n int) string
	// started holds each start's body, in order. ended and extended hold
	// session ids.
	started         []map[string]any
	ended, extended []string
	// starters holds the key each start carried, in order.
	starters []string
	// live holds the names of the sessions a start answered 201 for.
	live []string
	// status is what a read of a session answers.
	status string
	// uniqueNames makes a start refuse a name a live session has, as a
	// server from before session names were labels does. A current server
	// takes a repeated name. taken are names live before the test's first start.
	uniqueNames bool
	taken       []string
}

// liveNames is the names of the sessions started and not refused, sorted.
func (s *signInSessions) liveNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := slices.Clone(s.live)
	slices.Sort(got)
	return got
}

func (s *signInSessions) isPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status == "paused"
}

func (s *signInSessions) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.started)
}

// vaults is the vault ids sessions were started on, in order.
func (s *signInSessions) vaults() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []string
	for _, b := range s.started {
		id, _ := b["vaultId"].(string)
		ids = append(ids, id)
	}
	return ids
}

// sessionHarness is a person signed in with testKey and no agent session
// here, in an empty working folder, against an API that serves the vaults
// and starts agent sessions with the token testRunToken. The API takes
// testAuthKey on the same routes, as it does for an identity: a test sets
// h.authKey to hold one.
func sessionHarness(t *testing.T, vaults []api.Vault) (*harness, *signInSessions) {
	t.Helper()
	sessionHome(t)
	t.Chdir(t.TempDir())
	h := newHarness(t)
	h.key = testKey
	s := &signInSessions{gateway: "gw.example.com:10255", token: func(int) string { return testRunToken }, status: "live"}
	end := func(seconds float64) string {
		return time.Now().Add(time.Duration(seconds) * time.Second).UTC().Format(time.RFC3339)
	}
	mux := http.NewServeMux()
	handle := func(pattern string, fn http.HandlerFunc) {
		mux.HandleFunc(pattern, bearerOf([]string{testKey, testAuthKey}, fn))
	}
	handle("GET /v2/vaults", func(w http.ResponseWriter, r *http.Request) {
		data := vaults
		if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n < len(data) {
			data = data[:n]
		}
		page(w, data)
	})
	handle("GET /v2/vaults/{id}", func(w http.ResponseWriter, r *http.Request) {
		for _, v := range vaults {
			if v.ID == r.PathValue("id") {
				writeJSON(w, 200, v)
				return
			}
		}
		notFound(w)
	})
	handle("POST /v2/agent-sessions", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.started = append(s.started, b)
		s.starters = append(s.starters, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		n := len(s.started)
		name, _ := b["name"].(string)
		refused := s.uniqueNames && (slices.Contains(s.taken, name) || slices.Contains(s.live, name))
		if !refused {
			s.live = append(s.live, name)
		}
		s.mu.Unlock()
		if refused {
			writeV2Error(w, 409, "conflict", "A live agent session on this vault already has this name.",
				map[string]string{"field": "name", "issue": issueNameTaken})
			return
		}
		seconds, _ := b["expiresIn"].(float64)
		writeJSON(w, 201, map[string]any{
			"id": "ses_s" + strconv.Itoa(n), "name": b["name"], "vaultId": b["vaultId"], "status": "live",
			"token": s.token(n), "expiresAt": end(seconds),
			"gateway": map[string]any{"address": s.gateway, "scheme": "http"},
		})
	})
	handle("PATCH /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		s.mu.Lock()
		s.extended = append(s.extended, r.PathValue("id"))
		s.mu.Unlock()
		seconds, _ := b["expiresIn"].(float64)
		writeJSON(w, 200, map[string]any{"id": r.PathValue("id"), "status": "live", "expiresAt": end(seconds)})
	})
	// A session is paused when the person who started it can no longer use
	// its vault, and the sessions here are the signed-in person's own. So,
	// as the real API does, their read of a paused one is "not found" (a
	// vault they cannot use is never shown), and only the session's own
	// token hears session_paused.
	handle("GET /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		if s.isPaused() {
			notFound(w)
			return
		}
		writeJSON(w, 200, map[string]any{"id": r.PathValue("id"), "status": s.status})
	})
	me := h.api.defaults("GET /v2/agent-sessions/me")
	h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, r *http.Request) {
		if s.isPaused() {
			pausedAnswerFor(w, r)
			return
		}
		me(w, r)
	})
	handle("DELETE /v2/agent-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.ended = append(s.ended, r.PathValue("id"))
		s.mu.Unlock()
		w.WriteHeader(204)
	})
	h.api.setOwner(mux)
	return h, s
}

// storedSession files a session for vlt_1 in the shared cache, as an
// earlier command left it, ending in left to the nanosecond: a test that
// starts a little above what counts as fresh must not lose that to a
// rounded second.
func storedSession(t *testing.T, h *harness, left time.Duration) {
	t.Helper()
	dir, _ := config.CredentialsDir()
	writeFile(t, filepath.Join(dir, sessionstore.FileName), fmt.Sprintf(
		`{"sessions":[{"api":%q,"tokenId":"person","vault":"vlt_1","sessionId":"ses_old","vaultId":"vlt_1","vaultName":"Team","token":%q,"expiresAt":%q,"gateway":{"address":"gw:1","scheme":"http"},"caPem":%q}],"aliases":[{"api":%[1]q,"tokenId":"person","ref":"*","vaultId":"vlt_1"}]}`,
		h.api.srv.URL, testRunToken, time.Now().Add(left).UTC().Format(time.RFC3339Nano), testPEM))
}

// With agent.env here and no vault named, the session this place holds is
// used, even when a key is stored.
func TestTheSessionHeldHereWinsOverTheSignIn(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	_, dir := sessionHome(t)
	writeEnvFile(t, dir)
	h.ok("status")
	if s.count() != 0 {
		t.Fatal("a session was started although one is held here")
	}
	if got := h.object(); got["token_source"] != "agent.env" || got["session_id"] != "ses_1" {
		t.Fatalf("status = %s", h.stdout)
	}
}

func TestNoSessionAndNoKeyNamesLoginAndSignup(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults)
	h.key = ""
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "services")
	if !strings.Contains(e.Action, "onecli login") || !strings.Contains(e.Action, "onecli signup --computer agent") {
		t.Fatalf("action %q", e.Action)
	}
}

// The session a sign-in's commands share: for all the vault's services,
// for an hour, started with the person's key and never with a retry key.
func TestSharedSessionRequestBody(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	t.Setenv("CLAUDECODE", "1")
	h.ok("services")
	c := h.api.callsTo("POST /v2/agent-sessions")
	if len(c) != 1 || c[0].Auth != "Bearer "+testKey || c[0].Idempotency != "" {
		t.Fatalf("calls %+v", c)
	}
	b := s.started[0]
	if b["vaultId"] != "vlt_1" || b["services"] != "all" || b["expiresIn"] != 3600.0 || b["kind"] != "claude" || b["runtime"] == nil {
		t.Fatalf("body %v", b)
	}
	for k := range b {
		switch k {
		case "vaultId", "services", "expiresIn", "name", "runtime", "kind":
		default:
			t.Fatalf("unexpected field %q", k)
		}
	}
	// The shared session is named for this machine.
	if host, _ := os.Hostname(); b["name"] != host {
		t.Fatalf("name %v, want %s", b["name"], host)
	}
}

// A server from before session names were labels refuses a second live
// session with one name on a vault, with name_taken. A current server
// takes it, so the first try passes. Against the older server a
// name the CLI picks is tried again with a number, as a second vault of
// one name gets one. Only that cause is tried again, told by the answer's
// detail and never by its words.
func TestASessionNameThatIsTakenGetsANumber(t *testing.T) {
	host, _ := os.Hostname()
	names := func(s *signInSessions) []string {
		var got []string
		for _, b := range s.started {
			name, _ := b["name"].(string)
			got = append(got, name)
		}
		return got
	}
	source := func(t *testing.T, h *harness, command string) *sessionSource {
		t.Helper()
		src, err := (&runOptions{f: h.factory(), Vault: "team", Args: []string{command}}).runSource(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return src
	}

	t.Run("two terminals with the same agent, at the same time", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		s.uniqueNames = true
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			src := source(t, h, "/usr/local/bin/claude")
			wg.Go(func() { _, errs[i] = src.Session(t.Context()) })
		}
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("runs: %v", errs)
		}
		live := s.liveNames()
		if !slices.Equal(live, []string{"claude · " + host, "claude · " + host + " 2"}) {
			t.Fatalf("live sessions %q", live)
		}
	})
	t.Run("a run beside the shared session, and another agent", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		s.uniqueNames = true
		h.ok("services")
		for _, command := range []string{"claude", "codex"} {
			if _, err := source(t, h, command).Session(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := names(s); !slices.Equal(got, []string{host, "claude · " + host, "codex · " + host}) {
			t.Fatalf("names %q", got)
		}
	})
	t.Run("three homes on one machine", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		s.uniqueNames = true
		for range 3 {
			// A new home: no session file, so a session of its own.
			testhome.Set(t, t.TempDir())
			h.ok("services")
		}
		if got := s.liveNames(); !slices.Equal(got, []string{host, host + " 2", host + " 3"}) {
			t.Fatalf("live sessions %q", got)
		}
	})
	t.Run("nine are taken: the server's sentence", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		s.uniqueNames = true
		s.taken = sessionNames(host)
		e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "services")
		if e.Error != "A live agent session on this vault already has this name." || len(s.started) != 9 {
			t.Fatalf("error %q after %d tries", e.Error, len(s.started))
		}
	})
	t.Run("another conflict is not tried again", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		h.api.on("POST /v2/agent-sessions", bearer(testKey, func(w http.ResponseWriter, _ *http.Request) {
			s.started = append(s.started, nil)
			// The words of the taken name, without its detail.
			writeV2Error(w, 409, "conflict", "A live agent session on this vault already has this name.")
		}))
		h.fails(exitcode.CodeConflict, exitcode.Conflict, "services")
		if len(s.started) != 1 {
			t.Fatalf("%d tries", len(s.started))
		}
	})
	t.Run("a name the person gave is sent as it is", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		s.uniqueNames = true
		s.taken = []string{"Mine"}
		e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "sessions", "create", "--vault", "team", "--services", "all", "--name", "Mine")
		if len(s.started) != 1 || !strings.Contains(e.Action, "onecli sessions end") || !strings.Contains(e.Action, "another name") {
			t.Fatalf("%d tries, action %q", len(s.started), e.Action)
		}
	})
	t.Run("the names tried", func(t *testing.T) {
		long := strings.Repeat("a", 63)
		if got := sessionNames(long); len(got) != 1 {
			t.Fatalf("a name with no room for a number: %q", got)
		}
		if got := sessionNames("x"); len(got) != 9 || got[1] != "x 2" || got[8] != "x 9" {
			t.Fatalf("names %q", got)
		}
		if got := sessionNames(""); len(got) != 1 || got[0] != "" {
			t.Fatalf("no name: %q", got)
		}
		if got := runSessionName("/opt/bin/claude"); got != "claude · "+host {
			t.Fatalf("run name %q", got)
		}
	})
}

func TestSessionIsReusedWithNoCall(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	h.ok("exec", "--", "true")
	before := len(h.api.allCalls())
	h.ok("exec", "--", "true")
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("a reused session made calls: %+v", calls)
	}
	if n := len(h.api.callsTo("GET /v1/gateway/ca")); n != 1 {
		t.Fatalf("CA fetched %d times", n)
	}
	dir, _ := config.CredentialsDir()
	data, err := os.ReadFile(filepath.Join(dir, sessionstore.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testKey) || strings.Contains(string(data), "KEY123") {
		t.Fatal("the sessions file holds the key")
	}
	info, _ := os.Stat(filepath.Join(dir, sessionstore.FileName))
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
}

// A shared session running low is the same session with its end moved
// forward, not a new one. One that already ran out is replaced.
func TestSessionRunningLowIsExtended(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	storedSession(t, h, 2*time.Minute)
	h.ok("services")
	if s.count() != 0 || len(s.extended) != 1 || s.extended[0] != "ses_old" {
		t.Fatalf("started %d, extended %v: want the held session extended", s.count(), s.extended)
	}
	if c := h.api.callsTo("PATCH /v2/agent-sessions/ses_old"); c[0].Body["expiresIn"] != 3600.0 || len(c[0].Body) != 1 {
		t.Fatalf("extend body %v", c[0].Body)
	}
	before := len(h.api.allCalls())
	h.ok("exec", "--", "true")
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("an extended session was not kept: %+v", calls)
	}
}

func TestSessionThatRanOutOrEndedIsReplaced(t *testing.T) {
	t.Run("ran out", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		storedSession(t, h, -time.Minute)
		h.ok("services")
		if s.count() != 1 || len(s.extended) != 0 {
			t.Fatalf("started %d, extended %v", s.count(), s.extended)
		}
	})
	t.Run("ended by a person", func(t *testing.T) {
		h, s := sessionHarness(t, sessionVaults[:1])
		storedSession(t, h, 2*time.Minute)
		h.api.on("PATCH /v2/agent-sessions/ses_old", func(w http.ResponseWriter, _ *http.Request) {
			writeV2Error(w, 409, "conflict", "This agent session has ended.")
		})
		h.ok("services")
		if s.count() != 1 {
			t.Fatalf("started %d, want a new session", s.count())
		}
	})
}

func TestExecSessionChildEnv(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	t.Setenv(sessionenv.TokenVar, "")   // set in the shell, it must not pass on
	t.Setenv(config.APIKeyVar, testKey) // the sign-in itself, set in the shell
	h.ok("exec", "--vault", "team", "--", "env")
	env := h.stdout.String()
	if strings.Contains(env, config.APIKeyVar) || strings.Contains(env, testKey) {
		t.Fatalf("the child got the person's key:\n%s", env)
	}
	if strings.Contains(env, testRunToken) || strings.Contains(env, sessionenv.TokenVar+"=") {
		t.Fatalf("the child got the token:\n%s", env)
	}
	if !strings.Contains(env, "\n"+vaultEnvVar+"=vlt_1\n") {
		t.Fatalf("no ONECLI_VAULT:\n%s", env)
	}
	proxy := envLookup(strings.Split(env, "\n"), "HTTPS_PROXY")
	if said, _ := saidBy(t, proxy); said.Command != "env" || said.Run == "" || !strings.Contains(proxy, "@127.0.0.1:") {
		t.Fatalf("proxy not at the local forwarder with the command's name:\n%s", env)
	}
	if !strings.Contains(env, "SSL_CERT_FILE=") {
		t.Fatalf("no CA bundle:\n%s", env)
	}
}

// With a sign-in too, an exec inside an exec keeps the outer run and
// command, and the outer service unless it names one, in the proxy form
// and in the address form. The nested command here prints its proxy.
func TestExecSessionInsideAnExecKeepsTheOuterRunAndCommand(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	outer := sessionenv.ProxyName{ServiceID: "svc_1", Run: "AAAAAAAAAAAAAAAAAAAAAA", Command: "make deploy"}
	says := func(args ...string) sessionenv.ProxyName {
		t.Helper()
		h.ok(append(append([]string{"exec", "--vault", "team"}, args...), "--", "sh", "-c", `echo "$HTTPS_PROXY"`)...)
		said, _ := saidBy(t, strings.TrimSpace(h.stdout.String()))
		return said
	}
	for _, detect := range []func(context.Context, localproxy.Upstream, string) localproxy.Way{nil, addressWay} {
		h.detect = detect
		t.Setenv("HTTPS_PROXY", localProxyURL(outer, "PASSWORD", 1))
		if said := says(); said != outer {
			t.Errorf("inside an exec the command says %+v, want %+v", said, outer)
		}
		want := outer
		want.ServiceID = "svc_2"
		if said := says("--service-id", "svc_2"); said != want {
			t.Errorf("inside an exec the command says %+v, want %+v", said, want)
		}
		// A proxy that is no forwarder's on this machine says nothing.
		t.Setenv("HTTPS_PROXY", "http://"+outer.String()+":PASSWORD@proxy.example.com:3128")
		if said := says(); said.Run == outer.Run || !strings.HasPrefix(said.Command, "sh -c") {
			t.Errorf("behind another proxy the command says %+v", said)
		}
	}
}

func TestExecSessionDryRunStartsNothing(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.ok("exec", "--dry-run", "--vault", "Production", "--", "true")
	if s.count() != 0 {
		t.Fatal("a dry run started a session")
	}
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["vault"] != "Production" {
		t.Fatalf("payload %v", payload)
	}
	// The preview names what the command would get for git and gh too.
	names, _ := payload["env_set"].([]any)
	for _, want := range []string{"HTTPS_PROXY", "GH_TOKEN", "ONECLI_GIT_CONFIG_AT", "GIT_CONFIG_COUNT"} {
		if !slices.Contains(names, any(want)) {
			t.Errorf("env_set = %v lacks %s", names, want)
		}
	}
}

func TestStatusWithASignIn(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	h.ok("status")
	got := h.object()
	if got["token_source"] != signInTokenSource || got["expires_at"] == nil {
		t.Fatalf("status %v", got)
	}
	h.mustNotContain(testRunToken)
	h.terminal()
	h.ok("status")
	// The rows end with the sign-in's own line, and nothing comes after it.
	ends, err := time.Parse(time.RFC3339, got["expires_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	footer := "Token       sign-in\n\nThis is your sign-in, using vault \"Team\" until " + ends.Local().Format("15:04 on Jan 2") + ".\n"
	if !strings.HasSuffix(h.stdout.String(), footer) {
		t.Fatalf("status text %q, want it to end with %q", h.stdout, footer)
	}
}

// The server never lets a session outlast the key that started it. An end
// too near to use means the key is about to expire.
func TestSessionFromAKeyAboutToExpireTellsToLogin(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	h.api.on("POST /v2/agent-sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 201, map[string]any{"id": "ses_s1", "vaultId": "vlt_1", "status": "live", "token": testRunToken,
			"expiresAt": time.Now().Add(2 * time.Minute).UTC().Format(time.RFC3339),
			"gateway":   map[string]any{"address": "gw.example.com:10255", "scheme": "http"}})
	})
	e := h.fails(exitcode.CodeAuthRequired, exitcode.AuthRequired, "services")
	if !strings.Contains(e.Action, "onecli login") {
		t.Fatalf("action %q", e.Action)
	}
}

// Logout ends the sessions the sign-in's commands shared, with the key it
// is about to remove, then forgets them.
func TestLogoutEndsTheSharedSessions(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	h.ok("services")
	dir, _ := config.CredentialsDir()
	path := filepath.Join(dir, sessionstore.FileName)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	h.ok("logout")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("logout left the sessions")
	}
	if len(s.ended) != 1 || s.ended[0] != "ses_s1" {
		t.Fatalf("ended %v, want the shared session", s.ended)
	}
	if c := h.api.callsTo("DELETE /v2/agent-sessions/ses_s1"); c[0].Auth != "Bearer "+testKey {
		t.Fatalf("ended with %q", c[0].Auth)
	}
}

// When OneCLI does not confirm the end, logout does not say the sessions
// ended: it names them, and says they are not over yet.
func TestLogoutSaysWhichSessionsItCouldNotEnd(t *testing.T) {
	h, _ := sessionHarness(t, sessionVaults[:1])
	h.ok("services")
	h.api.on("DELETE /v2/agent-sessions/ses_s1", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "Try again.")
	})
	h.ok("logout")
	if got := h.object()["sessions_not_ended"]; fmt.Sprint(got) != "[ses_s1]" {
		t.Fatalf("sessions_not_ended = %v", got)
	}
	// One that is gone already has ended.
	h2, _ := sessionHarness(t, sessionVaults[:1])
	h2.ok("services")
	h2.api.on("DELETE /v2/agent-sessions/ses_s1", func(w http.ResponseWriter, _ *http.Request) { notFound(w) })
	h2.ok("logout")
	if got := h2.object()["sessions_not_ended"]; fmt.Sprint(got) != "[]" {
		t.Fatalf("sessions_not_ended after a 404 = %v", got)
	}
}

// stubGatewaySession is a session harness whose sessions name a stand-in
// gateway. It answers "through-gateway" and keeps the Proxy-Authorization
// it last got. It skips the test where curl is not installed.
func stubGatewaySession(t *testing.T) (*harness, *atomic.Value) {
	t.Helper()
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	seen := &atomic.Value{}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "through-gateway")
	}))
	t.Cleanup(gw.Close)
	h, s := sessionHarness(t, sessionVaults[:1])
	s.gateway = gw.Listener.Addr().String()
	return h, seen
}

// End to end: the command's call goes through the forwarder, which adds
// the session's token on the way to the gateway.
func TestExecSessionCallReachesTheGatewayWithTheToken(t *testing.T) {
	h, seen := stubGatewaySession(t)
	h.ok("exec", "--", "curl", "-s", "http://example.com/x")
	if h.stdout.String() != "through-gateway" {
		t.Fatalf("stdout %q", h.stdout)
	}
	if _, token := saidToGateway(t, seen.Load()); token != testRunToken {
		t.Fatalf("gateway saw %v", seen.Load())
	}
}

// With --service-id and a sign-in, the forwarder sends the session's
// token with the service's proxy user name, once the session's services
// hold it.
func TestExecSessionServiceIDReachesTheGatewayAsTheService(t *testing.T) {
	h, seen := stubGatewaySession(t)
	h.ok("exec", "--service-id", "svc_1", "--", "curl", "-s", "http://example.com/x")
	if h.stdout.String() != "through-gateway" {
		t.Fatalf("stdout %q", h.stdout)
	}
	said, token := saidToGateway(t, seen.Load())
	if want := "curl -s http://example.com/x"; said.ServiceID != "svc_1" || said.Command != want || len(said.Run) != 22 || token != testRunToken {
		t.Fatalf("the gateway was told %+v", said)
	}

	h.fails(exitcode.CodeNotFound, exitcode.NotFound, "exec", "--service-id", "svc_9", "--", "curl", "-s", "http://example.com/x")
}

// With a sign-in, the forwarder sends the session's token with a proxy
// user name that says the run and the command, and says neither for a
// command line over 512 bytes.
func TestExecSessionSaysTheRunAndTheCommand(t *testing.T) {
	h, seen := stubGatewaySession(t)
	h.ok("exec", "--", "curl", "-s", "-H", "Accept: text/plain", "http://example.com/x")
	first, token := saidToGateway(t, seen.Load())
	if want := "curl -s -H 'Accept: text/plain' http://example.com/x"; first.Command != want || len(first.Run) != 22 || first.ServiceID != "" || token != testRunToken {
		t.Fatalf("the gateway was told %+v", first)
	}
	h.ok("exec", "--", "curl", "-s", "-H", "Accept: text/plain", "http://example.com/x")
	if again, _ := saidToGateway(t, seen.Load()); again.Run == first.Run || again.Command != first.Command {
		t.Fatalf("a second run said %+v after %+v", again, first)
	}
	h.ok("exec", "--", "curl", "-s", "-H", "X-Long: "+strings.Repeat("a", sessionenv.MaxCommandBytes), "http://example.com/x")
	if seen.Load() != localproxy.BasicAuth(gatewayUser, testRunToken) {
		t.Fatal("a command line over 512 bytes was told to the gateway")
	}
}

func TestExecSessionServiceIDDryRunStartsNothing(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	h.ok("exec", "--dry-run", "--vault", "Production", "--service-id", "svc_1", "--", "true")
	if s.count() != 0 {
		t.Fatal("a dry run started a session")
	}
	payload, _ := h.object()["payload"].(map[string]any)
	if payload["service_id"] != "svc_1" {
		t.Fatalf("payload %v", payload)
	}
}

// A vault's name, id and slug share one session, and once each was used, a
// warm command with any of them makes no call.
func TestSessionNameIDAndSlugShareOneSession(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults)
	refs := []string{"Team", "vlt_1", "team"}
	for _, ref := range refs {
		h.ok("exec", "--vault", ref, "--", "true")
	}
	if s.count() != 1 {
		t.Fatalf("started %d sessions, want one", s.count())
	}
	before := len(h.api.allCalls())
	for _, ref := range refs {
		h.ok("exec", "--vault", ref, "--", "true")
	}
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("a warm command made calls: %+v", calls)
	}
}

// numbered makes each session the API starts carry its own token,
// oc_agent_test_N.
func (s *signInSessions) numbered() {
	s.token = func(n int) string { return "oc_agent_test_" + strconv.Itoa(n) }
}

// heldSource is a shared session source holding sess, as a forwarder does.
func heldSource(t *testing.T, h *harness, sess sessionstore.Session) *sessionSource {
	t.Helper()
	src, err := h.factory().newSessionSource(testKey, "vlt_1")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName, src.cur = sess.VaultID, sess.VaultName, sess
	return src
}

// Commands whose shared session runs low at the same time go through the
// cache: the session is extended once, and they all keep the one token.
func TestCommandsRenewingTogetherShareOneSession(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.numbered()
	h.ok("exec", "--vault", "vlt_1", "--", "true")
	dir, _ := config.CredentialsDir()
	st := sessionstore.NewStore(dir)
	key := sessionstore.Key{API: h.api.srv.URL, TokenID: "person", Vault: "vlt_1"}
	low, ok := st.Lookup(key)
	if !ok {
		t.Fatal("no session cached")
	}
	low.ExpiresAt = time.Now().Add(3 * time.Minute)
	storedLow, _ := json.Marshal(map[string]any{"sessions": []any{low}})
	writeFile(t, filepath.Join(dir, sessionstore.FileName), string(storedLow))
	srcs := make([]*sessionSource, 4)
	for i := range srcs {
		srcs[i] = heldSource(t, h, low)
	}
	got := make([]string, len(srcs))
	var wg sync.WaitGroup
	for i, src := range srcs {
		wg.Go(func() {
			sess, err := src.Session(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			got[i] = sess.Token
		})
	}
	wg.Wait()
	if s.count() != 1 || len(s.extended) != 1 {
		t.Fatalf("started %d, extended %d times: want one session, extended once", s.count(), len(s.extended))
	}
	for _, c := range got {
		if c != "oc_agent_test_1" {
			t.Fatalf("tokens %v, want all oc_agent_test_1", got)
		}
	}
}

// A token the gateway refuses, of a session that only ran out, is
// replaced once: dropped from the cache, a new session started, and the
// call tried again. The same token refused again, or another within 30
// seconds, is not replaced again.
func TestRefusedTokenIsReplacedOnce(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.numbered()
	s.status = "expired"
	src, err := h.factory().newSessionSource(testKey, "vlt_1")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID = "vlt_1"
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	refused := localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}
	if !src.Refused(refused) {
		t.Fatal("a refused token was not replaced")
	}
	second, _ := src.Session(t.Context())
	if s.count() != 2 || second.Token == first.Token {
		t.Fatalf("started %d, still %s", s.count(), second.SessionID)
	}
	if cached, _ := src.cached(); cached.Token != second.Token {
		t.Fatal("the cache still holds the refused token")
	}
	// A call that still had the old token is tried with the new one.
	if !src.Refused(refused) {
		t.Fatal("a call with the replaced token was not tried again")
	}
	// The new one refused at once: not replaced again within 30 seconds.
	if src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, second.Token)}) || s.count() != 2 {
		t.Fatalf("replaced again at once: %d starts", s.count())
	}
}

// A shared session a person ended before this command's first call is
// only an old entry in the cache: the command gets a new session, once.
func TestRefusedBecauseItWasEndedBeforeTheCommandStartsAnother(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.status = "ended"
	s.token = func(n int) string { return "oc_agent_test_" + strconv.Itoa(n) }
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Team"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}) {
		t.Fatal("the call was not tried again on a new session")
	}
	if second, _ := src.Session(t.Context()); s.count() != 2 || second.Token == first.Token {
		t.Fatalf("started %d sessions", s.count())
	}
	if warn.Len() != 0 {
		t.Fatalf("stderr %q", warn.String())
	}
}

// A paused session is not over and not usable now: the forwarder says why
// once and starts nothing in its place. It is not a stop: the session
// stays this run's, and when it reads live again the same token is tried
// and calls go through, with no new session.
func TestRefusedBecauseTheSessionIsPausedKeepsItAndStartsNothing(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.status = "paused"
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Team"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	refused := localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}
	for range 3 {
		if src.Refused(refused) {
			t.Fatal("tried again on a paused session")
		}
		// As if recoverEvery had passed: the next refusal asks again.
		src.lastRecover = time.Time{}
	}
	if src.isStopped() {
		t.Fatal("a paused session stopped the run for good")
	}
	if up, err := src.Upstream(t.Context()); err != nil || up.Auth != refused.Auth {
		t.Fatalf("the run no longer offers its own session: %v", err)
	}
	want := "onecli: the agent session on vault Team is paused: what started it cannot use this vault now (its identity is paused, or its person can no longer use the vault). It works again when it can, and nothing new is started\n"
	if warn.String() != want {
		t.Fatalf("stderr %q", warn.String())
	}

	// The person is back on the vault: the session reads live.
	s.status = "live"
	if !src.Refused(refused) {
		t.Fatal("the call was not tried again once the session was live")
	}
	if up, err := src.Upstream(t.Context()); err != nil || up.Auth != refused.Auth {
		t.Fatalf("another token is offered after the pause: %v", err)
	}
	if s.count() != 1 {
		t.Fatalf("started %d sessions", s.count())
	}
	if warn.String() != want {
		t.Fatalf("stderr after the pause %q", warn.String())
	}
}

// The question "is it paused" can fail by itself (the network, a busy
// API). That says nothing about the session: nothing is started, nothing
// stops, and the next refusal asks again.
func TestRefusedWhenTheSessionCannotBeAskedStartsNothingAndAsksAgain(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Team"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	refused := localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}
	// The person lost the vault, and the API is too busy to say so.
	s.status = "paused"
	paused := h.api.handlers["GET /v2/agent-sessions/me"]
	h.api.on("GET /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 503, "unavailable", "Try again.")
	})
	if src.Refused(refused) {
		t.Fatal("tried again with no answer about the session")
	}
	if src.isStopped() || warn.String() != "" {
		t.Fatalf("one failed question stopped the run or spoke: %q", warn.String())
	}
	if s.count() != 1 {
		t.Fatalf("started %d sessions", s.count())
	}
	// The pause is lifted, and the API answers: the next refusal asks
	// again at once and the same session goes on.
	s.status = "live"
	h.api.on("GET /v2/agent-sessions/me", paused)
	if up, err := src.Upstream(t.Context()); err != nil || up.Auth != refused.Auth {
		t.Fatalf("the run no longer offers its own session: %v", err)
	}
}

// A session a person ended while the command ran never comes back by
// itself: the forwarder says so once and refuses calls from then on, with
// no new session.
func TestRefusedBecauseAPersonEndedItStops(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.status = "ended"
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Team"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	working := localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}
	src.Accepted(working)
	if src.Refused(working) {
		t.Fatal("tried again after a person ended the session")
	}
	if _, err := src.Upstream(t.Context()); err == nil {
		t.Fatal("a call went through after the session was ended")
	}
	if s.count() != 1 {
		t.Fatalf("started %d sessions: an ended one was replaced", s.count())
	}
	if got := warn.String(); got != "onecli: the agent session on vault Team was ended: run the command again to start a new one\n" {
		t.Fatalf("stderr %q", got)
	}
}

// When the key stopped working, the forwarder says so once on stderr and
// refuses calls from then on with no more calls to the API.
func TestRefusedWithAStoppedKeyStopsWithOneLine(t *testing.T) {
	h, s := sessionHarness(t, sessionVaults[:1])
	s.status = "expired"
	src, err := h.factory().newSessionSource(testKey, "Team")
	if err != nil {
		t.Fatal(err)
	}
	src.vaultID, src.vaultName = "vlt_1", "Team"
	var warn strings.Builder
	src.warn = &warn
	first, err := src.Session(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	h.api.on("POST /v2/agent-sessions", func(w http.ResponseWriter, _ *http.Request) {
		writeV2Error(w, 401, "unauthenticated", "This key was revoked.")
	})
	if src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(gatewayUser, first.Token)}) {
		t.Fatal("tried again with no token")
	}
	before := len(h.api.allCalls())
	for range 3 {
		if _, err := src.Upstream(t.Context()); err == nil {
			t.Fatal("a call went through after the sign-in stopped")
		}
	}
	if calls := h.api.allCalls()[before:]; len(calls) != 0 {
		t.Fatalf("kept calling the API: %+v", calls)
	}
	if got := warn.String(); got != "onecli: your sign-in stopped working for vault Team: run 'onecli login'\n" {
		t.Fatalf("stderr %q", got)
	}
}

// ---- the session of one `onecli run` ----
