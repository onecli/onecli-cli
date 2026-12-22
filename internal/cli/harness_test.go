package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/skill"
	"github.com/onecli/onecli-cli/v3/internal/testhome"
	"github.com/onecli/onecli-cli/v3/internal/update"
)

const (
	// testToken is the token of the session this place holds.
	testToken = "oc_agent_test_TOKEN123"
	// testRunToken is the token of a session a sign-in started. It is
	// another value so a test can tell which session a call was made as,
	// and which server it went to (see checkDoors).
	testRunToken = "oc_agent_test_RUN456"
	testKey      = "oc_key_person_KEY123"
	// testAuthKey is the auth key of the machine build-box.
	testAuthKey = "oc_auth_buildbox_AUTH789"
	// testDeviceKey is the device key of this device, ada-mbp: it
	// manages and starts agent sessions.
	testDeviceKey = "oc_device_adambp_DEVICE123"
	// testUseOnlyDeviceKey is the device key of ada-phone, which signed in
	// with --use-only: it only starts agent sessions.
	testUseOnlyDeviceKey = "oc_device_adaphone_USEONLY456"
	// testApproveLink is the page where a person answers the held calls of
	// the session ses_1.
	testApproveLink = "https://app.example.com/approve/vlt_1/ses_1"
	testPEM         = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
)

// The two doors of the fake API. A person's calls and an agent's own calls
// may go to different servers (agent.env names the API that started its
// session, the config file names the person's), so each has its own
// address here and every call records the door it came in by.
const (
	doorPerson  = "person"
	doorSession = "session"
)

// fakeAPI is the OneCLI API behind two httptest servers, one per door.
// Each route's handler may be replaced per test; every call is recorded.
type fakeAPI struct {
	// srv is the person's door: what APIHost names.
	srv *httptest.Server
	// sessionSrv is the door of an agent's own calls: what SessionAPI
	// names. Same routes, another address.
	sessionSrv *httptest.Server
	mu         sync.Mutex
	calls      []recorded
	handlers   map[string]http.HandlerFunc
	// owner serves the owner routes by pattern, after handlers and the
	// agent defaults.
	owner *http.ServeMux
}

type recorded struct {
	Method, Path, Query, Auth, Raw string
	// Door is the server the call came to: doorPerson or doorSession.
	Door string
	// Idempotency is the Idempotency-Key the call carried, or "".
	Idempotency string
	Body        map[string]any
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{handlers: map[string]http.HandlerFunc{}}
	f.srv = httptest.NewServer(f.door(doorPerson))
	f.sessionSrv = httptest.NewServer(f.door(doorSession))
	t.Cleanup(f.srv.Close)
	t.Cleanup(f.sessionSrv.Close)
	t.Cleanup(func() { f.checkDoors(t) })
	return f
}

// checkDoors fails a test in which a credential reached the wrong server:
// the token of the session held here at the person's door, or a key (a
// person's or an identity's) at the session's.
func (f *fakeAPI) checkDoors(t *testing.T) {
	t.Helper()
	for _, c := range f.allCalls() {
		if c.Door == doorPerson && strings.Contains(c.Auth, testToken) {
			t.Errorf("the held session's token went to the person's API: %s %s", c.Method, c.Path)
		}
		if c.Door == doorSession && strings.Contains(c.Auth, testKey) {
			t.Errorf("the person's key went to the session's API: %s %s", c.Method, c.Path)
		}
		for _, authKey := range []string{testAuthKey, testVaultAuthKey, testDeviceKey, testUseOnlyDeviceKey} {
			if c.Door == doorSession && strings.Contains(c.Auth, authKey) {
				t.Errorf("an auth key went to the session's API: %s %s", c.Method, c.Path)
			}
		}
		if c.Door == doorSession && strings.Contains(c.Auth, testRunToken) {
			t.Errorf("the token of a sign-in's session went to the held session's API: %s %s", c.Method, c.Path)
		}
	}
}

// door is the handler of one of the two servers.
func (f *fakeAPI) door(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		route := r.Method + " " + r.URL.EscapedPath()
		f.mu.Lock()
		f.calls = append(f.calls, recorded{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery,
			Auth: r.Header.Get("Authorization"), Raw: string(raw), Door: name,
			Idempotency: r.Header.Get("Idempotency-Key"), Body: body})
		h, owner := f.handlers[route], f.owner
		f.mu.Unlock()
		if h == nil {
			h = f.defaults(route)
		}
		if h == nil && owner != nil {
			if _, pattern := owner.Handler(r); pattern != "" {
				h = owner.ServeHTTP // sets the path values
			}
		}
		if h == nil {
			writeV2Error(w, 404, "not_found", "no route "+route)
			return
		}
		h(w, r)
	})
}

// setOwner sets the mux of the owner routes.
func (f *fakeAPI) setOwner(mux *http.ServeMux) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owner = mux
}

func (f *fakeAPI) on(route string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handlers[route] = h
}

func (f *fakeAPI) callsTo(route string) []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, c := range f.calls {
		if c.Method+" "+c.Path == route {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAPI) allCalls() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.calls...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeV2Error(w http.ResponseWriter, status int, code, msg string, details ...map[string]string) {
	if details == nil {
		details = []map[string]string{}
	}
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg, "details": details, "requestId": nil}})
}

// bearer refuses a call that does not carry want.
func bearer(want string, next http.HandlerFunc) http.HandlerFunc {
	return bearerOf([]string{want}, next)
}

// bearerOf refuses a call that carries none of want.
func bearerOf(want []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(want, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			return
		}
		next(w, r)
	}
}

// session serves a route of an agent's own calls: it takes the token of
// the session held here or of one a sign-in started.
func session(next http.HandlerFunc) http.HandlerFunc {
	return bearerOf([]string{testToken, testRunToken}, next)
}

func (f *fakeAPI) defaults(route string) http.HandlerFunc {
	switch route {
	case "GET /v1/health":
		return func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, 200, map[string]any{}) }
	case "GET /v1/gateway/ca":
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, testPEM) }
	case "GET /v1/instance":
		return func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"origins": map[string]any{"external": "https://app.example.com"}})
		}
	case "GET /v2/skill":
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "# OneCLI for agents\n") }
	case "GET /v2/agent-sessions/me":
		return session(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{
				"id": "ses_1", "name": "linux-ab12", "vault": map[string]any{"id": "vlt_1", "name": "Team"},
				"expiresAt": nil,
				"gateway":   map[string]any{"address": "gw.example.com:10255", "scheme": "http"},
			})
		})
	case "DELETE /v2/agent-sessions/me":
		return session(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	case "GET /v2/agent-sessions/me/services":
		return session(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("cursor") == "" {
				writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "svc_1", "kind": "app", "name": "GitHub", "app": "github", "hosts": []string{"api.github.com"}, "allows": []string{"read"}, "needsApproval": false, "state": "working", "example": nil}}, "nextCursor": "c2"})
				return
			}
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "svc_2", "kind": "api_key", "name": "Key", "app": nil, "hosts": []string{"api.example.com"}, "allows": []string{}, "needsApproval": true, "state": "working", "example": nil}}, "nextCursor": nil})
		})
	case "GET /v2/agent-sessions/me/approvals":
		return session(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"data": []any{}, "nextCursor": nil, "approveUrl": testApproveLink})
		})
	case "POST /v2/agent-sessions/me/check":
		return session(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"decision": "allowed", "service": map[string]any{"id": "svc_1"}, "rule": nil, "reason": "Your service GitHub serves it."})
		})
	}
	return nil
}

// execed is one command `onecli run` handed to the system.
type execed struct {
	Binary    string
	Args, Env []string
}

// harness runs the real command tree in memory, against the fake API,
// the way a person or an agent runs the binary.
type harness struct {
	t   *testing.T
	api *fakeAPI

	// detect, when set, is exec's probe of the way to the gateway. Not
	// set: the proxy, with nothing dialed.
	detect func(ctx context.Context, u localproxy.Upstream, target string) localproxy.Way

	// key is the person's stored API key ("" for none), and authKey the
	// auth key of a machine ("" for none).
	key, authKey string
	// deviceKey is the stored device key ("" for none).
	deviceKey string
	// apiAs is the name the run reaches the stand-in API by, in place of
	// 127.0.0.1 ("" for 127.0.0.1): localhost, which no name server is
	// asked for.
	apiAs string
	// in is what the next run reads on stdin.
	in string
	// tty says which streams act as a terminal; secret is what a hidden
	// prompt reads.
	inTTY, outTTY, errTTY bool
	secret                string
	goos                  string
	// refusal is set by the test of what Windows refuses. Any other test
	// that meets that refusal on Windows is skipped.
	refusal bool
	// colour allows colour on the streams that are terminals.
	colour bool

	slept  []time.Duration
	opened []string
	// detached holds the background runs a command started, instead of
	// starting them.
	detached [][]string
	// execed holds the commands `onecli run` would have become, with
	// their environments, instead of replacing the test's process.
	execed []execed
	// openErr, when set, is what the browser opener answers: nothing opens.
	openErr error
	// updater is the run's updater; nil acts as a build from source.
	updater *update.Updater
	// syncer is what syncs the OneCLI skill for the run; nil syncs nothing
	// (see skills). skillAPIs are the APIs the run asked a syncer for.
	syncer    *skill.Syncer
	skillAPIs []string

	stdout, stderr *bytes.Buffer
	// streams are the last run's streams.
	streams *output.Streams
}

func newHarness(t *testing.T) *harness {
	return &harness{t: t, api: newFakeAPI(t), goos: runtime.GOOS}
}

// terminal makes the next runs look like a person at a terminal.
func (h *harness) terminal() *harness {
	h.inTTY, h.outTTY, h.errTTY = true, true, true
	return h
}

// run runs one command line and returns its exit code.
func (h *harness) run(args ...string) int {
	h.t.Helper()
	code := Run(h.t.Context(), h.factory(), args)
	if runtime.GOOS == "windows" && !h.refusal && strings.Contains(h.stdout.String()+h.stderr.String(), msgWindowsUnsupported) {
		h.t.Skip("needs 'onecli run' or 'onecli connect', which do not work on Windows yet")
	}
	return code
}

// bufferStreams returns streams over in-memory buffers, none a terminal.
// in is what standard input holds.
func bufferStreams(in string) (s *output.Streams, stdout, stderr *bytes.Buffer) {
	stdout, stderr = &bytes.Buffer{}, &bytes.Buffer{}
	return &output.Streams{In: strings.NewReader(in), Out: stdout, Err: stderr}, stdout, stderr
}

// factory is the factory of one run, over fresh buffers.
func (h *harness) factory() *Factory {
	streams, stdout, stderr := bufferStreams(h.in)
	streams.SetTerminal(h.inTTY, h.outTTY, h.errTTY)
	streams.SetColor(h.colour)
	if h.secret != "" {
		streams.SetSecretReader(func() ([]byte, error) { return []byte(h.secret), nil })
	}
	h.stdout, h.stderr, h.streams = stdout, stderr, streams
	return &Factory{
		Version:     "3.4.0-test",
		Streams:     streams,
		Getenv:      os.Getenv,
		GOOS:        h.goos,
		Sleep:       func(d time.Duration) { h.slept = append(h.slept, d) },
		OpenBrowser: h.openBrowser,
		APIHost:     func() string { return h.reachedAs(h.api.srv.URL) },
		SessionAPI:  func() *sessionapi.Client { return sessionapi.New(h.reachedAs(h.api.sessionSrv.URL)) },
		SignIn:      func() auth.SignIn { return auth.SignIn{APIKey: h.key, AuthKey: h.authKey, DeviceKey: h.deviceKey} },
		Updater:     h.newUpdater,
		Skills:      h.newSyncer,
		Exec: func(binary string, args, env []string) error {
			h.execed = append(h.execed, execed{binary, args, env})
			return nil
		},
		StartDetached: func(args ...string) error {
			h.detached = append(h.detached, args)
			return nil
		},
		CallWay: h.callWay,
	}
}

// callWay stands in for the probe of exec: the proxy, unless the test
// set h.detect to probe for real.
func (h *harness) callWay(ctx context.Context, u localproxy.Upstream, target string) localproxy.Way {
	if h.detect == nil {
		return localproxy.WayProxy
	}
	return h.detect(ctx, u, target)
}

// reachedAs is the stand-in's address as this run names it: with apiAs
// set, by that name in place of 127.0.0.1.
func (h *harness) reachedAs(u string) string {
	if h.apiAs == "" {
		return u
	}
	return strings.Replace(u, "127.0.0.1", h.apiAs, 1)
}

// newUpdater stands in for the binary's updater: h.updater, or a build
// from source with none.
func (h *harness) newUpdater() (*update.Updater, error) {
	if h.updater == nil {
		return nil, update.ErrNotRelease
	}
	return h.updater, nil
}

// newSyncer stands in for the binary's skill sync: h.syncer, or none. It
// keeps the API it was asked for.
func (h *harness) newSyncer(apiHost string) (*skill.Syncer, error) {
	h.skillAPIs = append(h.skillAPIs, apiHost)
	if h.syncer == nil {
		return nil, errors.New("no skill sync in this test")
	}
	return h.syncer, nil
}

// openBrowser stands in for the system's opener: it records the link, or
// answers openErr and opens nothing.
func (h *harness) openBrowser(u string) error {
	if h.openErr != nil {
		return h.openErr
	}
	h.opened = append(h.opened, u)
	return nil
}

// ok runs a command line that must succeed.
func (h *harness) ok(args ...string) {
	h.t.Helper()
	if code := h.run(args...); code != 0 {
		h.t.Fatalf("onecli %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, h.stdout, h.stderr)
	}
}

// object decodes stdout as one JSON object.
func (h *harness) object() map[string]any {
	h.t.Helper()
	var m map[string]any
	if err := json.Unmarshal(h.stdout.Bytes(), &m); err != nil {
		h.t.Fatalf("stdout is not one JSON object: %v\n%s", err, h.stdout)
	}
	return m
}

// list decodes stdout as a JSON list of objects.
func (h *harness) list() []map[string]any {
	h.t.Helper()
	var l []map[string]any
	if err := json.Unmarshal(h.stdout.Bytes(), &l); err != nil {
		h.t.Fatalf("stdout is not a JSON list: %v\n%s", err, h.stdout)
	}
	return l
}

// fails runs a command line that must fail with this code and exit code,
// and returns the error it wrote.
func (h *harness) fails(code string, exit int, args ...string) output.ErrorResponse {
	h.t.Helper()
	got := h.run(args...)
	lines := strings.Split(strings.TrimSpace(h.stderr.String()), "\n")
	var e output.ErrorResponse
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &e); err != nil {
		h.t.Fatalf("onecli %s: stderr's last line is not a JSON error: %q", strings.Join(args, " "), h.stderr)
	}
	if e.Code != code || got != exit {
		h.t.Fatalf("onecli %s: %s/exit %d (%s), want %s/exit %d", strings.Join(args, " "), e.Code, got, e.Error, code, exit)
	}
	return e
}

// failsText runs a command line at a terminal that must fail with this
// exit code, and returns the error line it wrote for the person.
func (h *harness) failsText(exit int, args ...string) string {
	h.t.Helper()
	got := h.run(args...)
	line, _, _ := strings.Cut(h.stderr.String(), "\n")
	if got != exit || !strings.HasPrefix(line, "✗ ") {
		h.t.Fatalf("onecli %s: exit %d, stderr %q; want exit %d and a ✗ line", strings.Join(args, " "), got, h.stderr, exit)
	}
	return strings.TrimPrefix(line, "✗ ")
}

// sessionHome points every agent path at temp folders and clears the
// token variable and the agent signs, so no test depends on the agent
// that runs it.
func sessionHome(t *testing.T) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(t.TempDir(), "onecli")
	testhome.Set(t, home)
	t.Setenv(sessionenv.HomeVar, dir)
	t.Setenv(sessionenv.ProfileVar, filepath.Join(home, ".profile"))
	t.Setenv(sessionenv.TokenVar, "")
	t.Setenv(vaultEnvVar, "")
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("ONECLI_API_HOST", "")
	for _, name := range config.KeyVars {
		t.Setenv(name, "")
	}
	t.Setenv("CI", "")
	t.Setenv(update.ModeVar, "")
	t.Setenv(skill.ModeVar, "")
	t.Setenv(config.BrowserVar, "")
	for _, k := range agentKindSigns {
		for _, sign := range k.signs {
			t.Setenv(sign, "")
		}
	}
	fakeSystemRoots(t)
	return home, dir
}

// testRootPEM stands in for the system's root certificates.
const testRootPEM = "-----BEGIN CERTIFICATE-----\nUk9PVA==\n-----END CERTIFICATE-----\n"

// fakeSystemRoots points the system root lookup at one temp file, so tests
// never depend on the machine's roots.
func fakeSystemRoots(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "roots.pem")
	if err := os.WriteFile(p, []byte(testRootPEM), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := sessionenv.SystemCAPaths
	sessionenv.SystemCAPaths = []string{p}
	t.Cleanup(func() { sessionenv.SystemCAPaths = orig })
	return p
}

func writeEnvFile(t *testing.T, dir string) {
	t.Helper()
	_, err := sessionenv.Write(dir, sessionenv.Settings{
		SessionID: "ses_1", VaultID: "vlt_1", Token: testToken,
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	})
	if err != nil {
		t.Fatal(err)
	}
}
