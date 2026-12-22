package sessionapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/clientid"
)

// Every call names the client, including the plain GETs that skip do().
func TestEveryCallSendsOneCLIClient(t *testing.T) {
	clientid.SetVersion("3.0.0")
	t.Cleanup(func() { clientid.SetVersion("dev") })
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get(clientid.Header)
		switch r.URL.Path {
		case "/v1/gateway/ca":
			_, _ = w.Write([]byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"))
		case "/v2/skill":
			_, _ = w.Write([]byte("# skill\n"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ses_1","vault":{"id":"v","name":"n"},"gateway":{"address":"a:1","scheme":"https"}}`))
		}
	}))
	defer srv.Close()
	c := New(srv.URL)
	ctx := t.Context()
	if _, err := c.CA(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Skill(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Me(ctx, "oc_agent_x"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/v1/gateway/ca", "/v2/skill", "/v2/agent-sessions/me"} {
		if seen[p] != "onecli-cli/3.0.0" {
			t.Errorf("%s: %s = %q", p, clientid.Header, seen[p])
		}
	}
}

// call is one request the test API saw.
type call struct {
	method, path, auth, body string
}

// recorder answers with status and body by "METHOD path", and records
// every request.
func recorder(t *testing.T, answers map[string]string) (*Client, *[]call) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, r.Header.Get("Authorization"), strings.TrimSpace(string(body))})
		answer, ok := answers[r.Method+" "+r.URL.Path]
		w.Header().Set("Content-Type", "application/json")
		switch {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"Not found"}}`))
		case answer == "":
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(answer))
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL), &calls
}

const token = "oc_agent_tok_SECRET"

// Each of a session's own calls sends the method, path and body the API
// has, with the session's token as the bearer.
func TestSessionCallsUseTheV2Routes(t *testing.T) {
	ctx := t.Context()
	tests := []struct {
		name, route, answer string
		do                  func(c *Client) error
		body                string
	}{
		{"me", "GET /v2/agent-sessions/me", `{}`, func(c *Client) error { _, err := c.Me(ctx, token); return err }, ""},
		{"services", "GET /v2/agent-sessions/me/services", `{"data":[],"nextCursor":null}`,
			func(c *Client) error { _, err := c.Services(ctx, token); return err }, ""},
		{"check", "POST /v2/agent-sessions/me/check", `{"decision":"allowed","reason":""}`,
			func(c *Client) error {
				_, err := c.CheckCall(ctx, token, CheckRequest{Method: "GET", URL: "https://a.example/x"})
				return err
			},
			`{"method":"GET","url":"https://a.example/x"}`},
		{"end", "DELETE /v2/agent-sessions/me", "", func(c *Client) error { return c.End(ctx, token) }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, calls := recorder(t, map[string]string{tt.route: tt.answer})
			if err := tt.do(c); err != nil {
				t.Fatal(err)
			}
			got := (*calls)[0]
			if got.method+" "+got.path != tt.route {
				t.Errorf("sent %s %s, want %s", got.method, got.path, tt.route)
			}
			if got.auth != "Bearer "+token {
				t.Errorf("Authorization = %q", got.auth)
			}
			if got.body != tt.body {
				t.Errorf("body = %s, want %s", got.body, tt.body)
			}
		})
	}
}

// The approve link is read from both answers. An older API sends none, and
// a check that is not held answers null.
func TestApproveURLIsDecoded(t *testing.T) {
	const link = "https://app.example.com/approve/vlt_1/ses_1"
	const me, check = "GET /v2/agent-sessions/me", "POST /v2/agent-sessions/me/check"
	for _, tt := range []struct {
		name, me, check string
		self            string
		held            *string
	}{
		{name: "sent", me: `{"id":"ses_1","approveUrl":"` + link + `"}`,
			check: `{"decision":"needs_approval","reason":"","approveUrl":"` + link + `"}`, self: link, held: new(link)},
		{name: "null for a call that is not held", me: `{"id":"ses_1","approveUrl":"` + link + `"}`,
			check: `{"decision":"allowed","reason":"","approveUrl":null}`, self: link},
		{name: "an older API sends none", me: `{"id":"ses_1"}`, check: `{"decision":"needs_approval","reason":""}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := recorder(t, map[string]string{me: tt.me, check: tt.check})
			self, err := c.Me(t.Context(), token)
			if err != nil {
				t.Fatal(err)
			}
			if self.ApproveURL != tt.self {
				t.Errorf("Self.ApproveURL = %q, want %q", self.ApproveURL, tt.self)
			}
			got, err := c.CheckCall(t.Context(), token, CheckRequest{Method: "GET", URL: "https://a.example/x"})
			if err != nil {
				t.Fatal(err)
			}
			if (got.ApproveURL == nil) != (tt.held == nil) || (tt.held != nil && *got.ApproveURL != *tt.held) {
				t.Errorf("Check.ApproveURL = %v, want %v", got.ApproveURL, tt.held)
			}
		})
	}
}

// A 503 from check is an answer, never an allow.
func TestCheckUnknownIsNeverAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"decision":"unknown","reason":"the gateway did not answer"}`))
	}))
	defer srv.Close()
	got, err := New(srv.URL).CheckCall(t.Context(), token, CheckRequest{Method: "GET", URL: "https://a.example/x"})
	if !errors.Is(err, ErrUnknown) || got.Decision != "unknown" || got.Reason == "" {
		t.Fatalf("check = %+v, err %v", got, err)
	}
}

func TestPlainHTTPWarning(t *testing.T) {
	cases := map[string]bool{
		"https://api.onecli.sh":        false,
		"http://localhost:10254":       false,
		"http://127.0.0.1:10254":       false,
		"http://[::1]:10254":           false,
		"http://api.example.com":       true,
		"http://10.0.0.5:10254":        true,
		"http://localhost.example.com": true,
	}
	for base, want := range cases {
		if got := PlainHTTPWarning(base) != ""; got != want {
			t.Errorf("%s: warned %v, want %v", base, got, want)
		}
	}
}

// A session's token goes to the API that started the session and nowhere
// else: a redirect is not followed, and the error names where it pointed.
func TestARedirectIsNeverFollowed(t *testing.T) {
	followed := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	c := New(srv.URL)
	const token = "oc_session_TOKEN123"
	_, skillErr := c.Skill(t.Context())
	_, passErr := c.Pass(t.Context(), http.MethodGet, "/v2/agent-sessions/me", token, "", nil)
	for name, err := range map[string]error{"a call with the token": c.End(t.Context(), token), "a plain read": skillErr, "a call passed on": passErr} {
		redirect, ok := errors.AsType[*api.RedirectError](err)
		if !ok || redirect.To != other.URL || strings.Contains(err.Error(), token) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if followed {
		t.Fatal("a redirect was followed")
	}
}

// A file of the skill is read with no credential. An API that has no such
// file (one older than the files) is told apart from one that failed.
func TestSkillFile(t *testing.T) {
	t.Parallel()
	var paths, auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths, auths = append(paths, r.URL.EscapedPath()), append(auths, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/v2/skill/run.md":
			_, _ = io.WriteString(w, "# OneCLI: calling APIs\n")
		case "/v2/skill/writes.md":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":{"code":"internal","message":"busy"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"The skill has no file of that name."}}`)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL)
	if text, err := c.SkillFile(t.Context(), "run.md"); err != nil || text != "# OneCLI: calling APIs\n" {
		t.Fatalf("run.md = %q, %v", text, err)
	}
	if _, err := c.SkillFile(t.Context(), "errors.md"); !errors.Is(err, ErrNoSkillFile) {
		t.Fatalf("a file the API lacks: %v", err)
	}
	if _, err := c.SkillFile(t.Context(), "writes.md"); err == nil || errors.Is(err, ErrNoSkillFile) {
		t.Fatalf("a failed read: %v", err)
	}
	// A name is one path segment, whatever it holds.
	if _, err := c.SkillFile(t.Context(), "../skill/run.md"); !errors.Is(err, ErrNoSkillFile) {
		t.Fatalf("a name with a slash: %v", err)
	}
	want := []string{"/v2/skill/run.md", "/v2/skill/errors.md", "/v2/skill/writes.md", "/v2/skill/..%2Fskill%2Frun.md"}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths %q, want %q", paths, want)
	}
	for _, auth := range auths {
		if auth != "" {
			t.Fatalf("a credential was sent: %q", auth)
		}
	}
}

// The calls the gateway holds for the session are read with its token.
// Only what a line about a call needs is kept, and when the call began to
// wait.
func TestHeldCallsReadsTheCallsAndThePage(t *testing.T) {
	c, calls := recorder(t, map[string]string{
		"GET /v2/agent-sessions/me/approvals": `{"data":[{"id":"apr_1","method":"POST","host":"api.example.com",` +
			`"path":"/v1/refunds","createdAt":"2026-12-17T14:28:05Z","expiresAt":"2026-12-17T14:31:05Z"},` +
			`{"id":"apr_2","method":"GET","host":"api.example.com","path":"/v1/items","createdAt":null,"expiresAt":null}],` +
			`"nextCursor":null,"approveUrl":"https://app.example.com/approve/vlt_1/ses_1"}`,
	})
	got, err := c.HeldCalls(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	// When each call began to wait is read as the API sent it. One that
	// does not say reads as empty.
	want := Held{Calls: []HeldCall{
		{ID: "apr_1", Method: "POST", Host: "api.example.com", Path: "/v1/refunds", CreatedAt: "2026-12-17T14:28:05Z"},
		{ID: "apr_2", Method: "GET", Host: "api.example.com", Path: "/v1/items"},
	}, ApproveURL: "https://app.example.com/approve/vlt_1/ses_1"}
	if len(got.Calls) != 2 || got.Calls[0] != want.Calls[0] || got.Calls[1] != want.Calls[1] || got.ApproveURL != want.ApproveURL {
		t.Fatalf("held = %+v, want %+v", got, want)
	}
	if sent := (*calls)[0]; sent.method != "GET" || sent.path != "/v2/agent-sessions/me/approvals" ||
		sent.auth != "Bearer "+token || sent.body != "" {
		t.Fatalf("sent %+v", sent)
	}
}

// An answer that is not "these calls wait" is an error with its status: an
// older API has no such route, a machine's session cannot be read, and a
// gateway that did not answer is never "nothing waits".
func TestHeldCallsErrorsCarryTheStatus(t *testing.T) {
	for status, code := range map[int]string{404: "not_found", 409: "conflict", 503: "unavailable"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"code":"` + code + `","message":"No.","details":[]}}`))
		}))
		got, err := New(srv.URL).HeldCalls(t.Context(), token)
		srv.Close()
		e, ok := errors.AsType[*Error](err)
		if !ok || e.StatusCode != status || e.Code != code {
			t.Errorf("%d: err = %v, want an *Error with the status", status, err)
		}
		if len(got.Calls) != 0 || got.ApproveURL != "" {
			t.Errorf("%d: held = %+v with an error", status, got)
		}
	}
}

// The fingerprints of testdata/gateway-ca.pem, two certificates, and of the
// first of them alone, computed with openssl and shasum:
//
//	openssl x509 -outform DER, for each in order | shasum -a 256
const (
	twoCAsFingerprint = "sha256:c4ed5b25715dac628697b95aaf0a489591fc201576d81effe504e4e7fa58b83e"
	oldCAFingerprint  = "sha256:ad9856fe2b190b217ae1052db401f43440266f008fe47dd8b5c2902e9302130b"
)

// twoCAs is testdata/gateway-ca.pem, and its first certificate alone.
func twoCAs(t *testing.T) (both, first string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "gateway-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	const end = "-----END CERTIFICATE-----\n"
	first, _, _ = strings.Cut(string(data), end)
	return string(data), first + end
}

// The server computes the same fingerprint: onecli pins the same value on the
// same two certificates (packages/api/src/lib/gateway-ca.test.ts).
func TestCAFingerprint(t *testing.T) {
	both, first := twoCAs(t)
	second := strings.TrimPrefix(both, first)
	key := "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"
	for _, tt := range []struct{ name, list, want string }{
		{"two certificates", both, twoCAsFingerprint},
		{"one certificate", first, oldCAFingerprint},
		{"text around the certificates", "# old\n" + first + "\n# new\n" + second + "# end\n", twoCAsFingerprint},
		{"nothing", "", ""},
		{"no PEM", "<html>sign in</html>", ""},
		{"a PEM header around garbage", "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n", ""},
		{"garbage after a certificate", first + "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n", ""},
		{"a last certificate cut short", both[:len(both)-40], ""},
		{"a middle certificate cut short", first[:len(first)-40] + "\n" + second, ""},
		{"a key", first + key, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CAFingerprint([]byte(tt.list))
			if got != tt.want || (err == nil) != (tt.want != "") {
				t.Fatalf("CAFingerprint = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestSessionCA(t *testing.T) {
	both, _ := twoCAs(t)
	answer := func(list, fingerprint string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"pem": list, "fingerprint": fingerprint})
		}
	}
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
	}
	text := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }
	}
	for _, tt := range []struct {
		name, held string
		route, old http.HandlerFunc
		ok         bool
		// calls are the requests made, with their query and credential.
		calls []string
	}{
		{"the list", oldCAFingerprint, answer(both, twoCAsFingerprint), nil, true,
			[]string{"/v2/agent-sessions/me/gateway-ca?held=" + url.QueryEscape(oldCAFingerprint) + " Bearer " + token}},
		{"nothing held", "", answer(both, twoCAsFingerprint), nil, true,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token}},
		{"another list's fingerprint", "", answer(both, oldCAFingerprint), nil, false,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token}},
		{"an older API", "", status(404), text(both), true,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token, "/v1/gateway/ca "}},
		{"an older API with garbage", "", status(404), text("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), false,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token, "/v1/gateway/ca "}},
		{"a server fault", "", status(500), text(both), false,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token}},
		{"a session refused", "", status(401), text(both), false,
			[]string{"/v2/agent-sessions/me/gateway-ca Bearer " + token}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.String()+" "+r.Header.Get("Authorization"))
				if r.URL.Path == "/v1/gateway/ca" {
					tt.old(w, r)
					return
				}
				tt.route(w, r)
			}))
			defer srv.Close()
			got, err := New(srv.URL).SessionCA(t.Context(), token, tt.held)
			if (err == nil) != tt.ok {
				t.Fatalf("SessionCA: %v, want success %v", err, tt.ok)
			}
			if tt.ok && got != (CAList{PEM: both, Fingerprint: twoCAsFingerprint}) {
				t.Errorf("got the list %s", got.Fingerprint)
			}
			if !slices.Equal(calls, tt.calls) {
				t.Errorf("called %q, want %q", calls, tt.calls)
			}
		})
	}
}
