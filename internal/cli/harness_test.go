package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/update"
)

const (
	testCred  = "oc_agent_test_CRED123"
	testToken = "oc_connect_test_TOKEN123"
	testKey   = "oc_key_person_KEY123"
	testPEM   = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
)

// fakeAPI is an httptest server for the OneCLI API. Each route's handler
// may be replaced per test; every call is recorded.
type fakeAPI struct {
	srv      *httptest.Server
	mu       sync.Mutex
	calls    []recorded
	handlers map[string]http.HandlerFunc
	// owner serves the owner routes by pattern, after handlers and the
	// agent defaults.
	owner *http.ServeMux
}

type recorded struct {
	Method, Path, Query, Auth, Held, Raw string
	Body                                 map[string]any
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{handlers: map[string]http.HandlerFunc{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		route := r.Method + " " + r.URL.EscapedPath()
		f.mu.Lock()
		f.calls = append(f.calls, recorded{r.Method, r.URL.EscapedPath(), r.URL.RawQuery,
			r.Header.Get("Authorization"), r.Header.Get(agentapi.CredentialHeader), string(raw), body})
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
	}))
	t.Cleanup(f.srv.Close)
	return f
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
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+want {
			writeV2Error(w, 401, "unauthenticated", "Not signed in.")
			return
		}
		next(w, r)
	}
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
	case "POST /v2/agents":
		return func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			if auth != "Bearer "+testToken && auth != "Bearer "+testKey {
				writeV2Error(w, 401, "unauthenticated", "Not signed in.")
				return
			}
			writeJSON(w, 201, map[string]any{
				"id": "agt_1", "name": "linux-ab12", "vaultId": "vlt_1", "runtime": "linux",
				"createdAt": "2026-11-27T00:00:00Z", "expiresAt": nil,
				"gateway":    map[string]any{"address": "gw.example.com:10255", "scheme": "http"},
				"credential": testCred,
			})
		}
	case "GET /v2/agents/me":
		return bearer(testCred, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{
				"id": "agt_1", "name": "linux-ab12", "vault": map[string]any{"id": "vlt_1", "name": "Personal"},
				"runtime": "linux", "expiresAt": nil,
				"gateway": map[string]any{"address": "gw.example.com:10255", "scheme": "http"},
			})
		})
	case "GET /v2/agents/me/items":
		return bearer(testCred, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("cursor") == "" {
				writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "itm_1", "kind": "app", "name": "GitHub", "service": "github", "hosts": []string{"api.github.com"}, "allows": []string{"read"}, "needsApproval": false, "state": "working", "example": nil}}, "nextCursor": "c2"})
				return
			}
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"id": "itm_2", "kind": "api_key", "name": "Key", "service": nil, "hosts": []string{"api.example.com"}, "allows": []string{}, "needsApproval": true, "state": "working", "example": nil}}, "nextCursor": nil})
		})
	case "POST /v2/agents/me/check":
		return bearer(testCred, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, 200, map[string]any{"decision": "allowed", "item": map[string]any{"id": "itm_1"}, "rule": nil, "reason": "Your item GitHub serves it."})
		})
	}
	return nil
}

// harness runs the real command tree in memory, against the fake API,
// the way a person or an agent runs the binary.
type harness struct {
	t   *testing.T
	api *fakeAPI

	// key is the person's stored API key ("" for none).
	key string
	// in is what the next run reads on stdin.
	in string
	// tty says which streams act as a terminal; secret is what a hidden
	// prompt reads.
	inTTY, outTTY, errTTY bool
	secret                string
	goos                  string
	// colour allows colour on the streams that are terminals.
	colour bool

	slept  []time.Duration
	opened []string
	// openErr, when set, is what the browser opener answers: nothing opens.
	openErr error
	// updater is the run's updater; nil acts as a build from source.
	updater *update.Updater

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
	return Run(context.Background(), h.factory(), args)
}

// factory is the factory of one run, over fresh buffers.
func (h *harness) factory() *Factory {
	streams, stdout, stderr := output.Buffers(h.in)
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
		APIHost:     func() string { return h.api.srv.URL },
		AgentAPI:    func() *agentapi.Client { return agentapi.New(h.api.srv.URL) },
		PersonKey:   func() string { return h.key },
		Updater:     h.newUpdater,
	}
}

// newUpdater stands in for the binary's updater: h.updater, or a build
// from source with none.
func (h *harness) newUpdater() (*update.Updater, error) {
	if h.updater == nil {
		return nil, update.ErrNotRelease
	}
	return h.updater, nil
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

// agentEnv points every agent path at temp folders and clears the
// credential variable and the agent signs, so no test depends on the agent
// that runs it.
func agentEnv(t *testing.T) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(t.TempDir(), "onecli")
	t.Setenv("HOME", home)
	t.Setenv(agentenv.HomeVar, dir)
	t.Setenv(agentenv.ProfileVar, filepath.Join(home, ".profile"))
	t.Setenv(agentenv.CredentialVar, "")
	t.Setenv(vaultEnvVar, "")
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("ONECLI_API_HOST", "")
	t.Setenv("ONECLI_API_KEY", "")
	t.Setenv("CI", "")
	t.Setenv(update.ModeVar, "")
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
	orig := agentenv.SystemCAPaths
	agentenv.SystemCAPaths = []string{p}
	t.Cleanup(func() { agentenv.SystemCAPaths = orig })
	return p
}

func writeEnvFile(t *testing.T, dir string) {
	t.Helper()
	_, err := agentenv.Write(dir, agentenv.Settings{
		AgentID: "agt_1", VaultID: "vlt_1", Credential: testCred,
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, agentenv.CAFileName),
		BundleFile: filepath.Join(dir, agentenv.CABundleFileName),
	})
	if err != nil {
		t.Fatal(err)
	}
}
