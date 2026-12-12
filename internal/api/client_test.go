package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/clientid"
)

// serve starts a test API that answers every call with handler.
func serve(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestDoSetsTheAuthHeaderOnlyWithAKey(t *testing.T) {
	for _, key := range []string{"oc_testkey123", ""} {
		var got string
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{}`))
		})
		if err := New(srv.URL, key).do(t.Context(), request{method: http.MethodGet, path: "/x"}, nil); err != nil {
			t.Fatal(err)
		}
		want := ""
		if key != "" {
			want = "Bearer " + key
		}
		if got != want {
			t.Errorf("key %q: Authorization = %q, want %q", key, got, want)
		}
	}
}

func TestDoSendsJSONOnlyWithABody(t *testing.T) {
	var contentType string
	var body map[string]string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{}`))
	})
	c := New(srv.URL, "")
	if err := c.do(t.Context(), request{method: http.MethodPost, path: "/x", body: map[string]string{"name": "n"}}, nil); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/json" || body["name"] != "n" {
		t.Errorf("POST: Content-Type %q, body %v", contentType, body)
	}
	if err := c.do(t.Context(), request{method: http.MethodGet, path: "/x"}, nil); err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		t.Errorf("GET: Content-Type = %q, want none", contentType)
	}
}

func TestDoTrimsTheBaseURLSlash(t *testing.T) {
	var path string
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{}`))
	})
	if err := New(srv.URL+"/", "").do(t.Context(), request{method: http.MethodGet, path: "/v2/vaults"}, nil); err != nil {
		t.Fatal(err)
	}
	if path != "/v2/vaults" {
		t.Errorf("path = %q", path)
	}
}

func TestDoHandles204(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	var out map[string]any
	if err := New(srv.URL, "").do(t.Context(), request{method: http.MethodDelete, path: "/x"}, &out); err != nil {
		t.Fatalf("204: %v", err)
	}
}

func TestDoRefusesAnAnswerThatIsNotJSON(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) })
	var out map[string]any
	err := New(srv.URL, "").do(t.Context(), request{method: http.MethodGet, path: "/x"}, &out)
	if err == nil || !strings.Contains(err.Error(), "not the JSON") {
		t.Fatalf("err = %v", err)
	}
}

// Every error shape the API has reads as one APIError.
func TestParseAPIError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		msg    string
	}{
		{"v2", 404, `{"error":{"code":"not_found","message":"No such vault","details":[]}}`, "No such vault"},
		{"v1", 401, `{"error":{"message":"Bad key","type":"authentication_error"}}`, "Bad key"},
		{"flat", 400, `{"error":"identifier already exists"}`, "identifier already exists"},
		{"not json", 500, `oops`, "Internal Server Error"},
		{"empty", 502, ``, "Bad Gateway"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			err := New(srv.URL, "").do(t.Context(), request{method: http.MethodGet, path: "/x"}, nil)
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok {
				t.Fatalf("err = %T %v", err, err)
			}
			if apiErr.StatusCode != tt.status || apiErr.Message != tt.msg {
				t.Errorf("got %+v", apiErr)
			}
			if !IsStatus(err, tt.status) || IsStatus(err, 299) {
				t.Error("IsStatus disagrees with the error")
			}
		})
	}
}

// A /v2 error's details say why, and a 429 says how long to wait.
func TestAPIErrorIssuesAndRetryAfter(t *testing.T) {
	for _, tt := range []struct {
		name, retryAfter, body string
		issues                 []string
		wait                   int
	}{
		{"issues", "17", `{"error":{"code":"conflict","message":"m","details":[{"field":"","issue":"demo_sandbox_limit"},{"issue":""},{"issue":"other"}]}}`, []string{"demo_sandbox_limit", "other"}, 17},
		{"none", "", `{"error":{"code":"conflict","message":"m","details":[]}}`, nil, 0},
		// Only whole seconds are read; an HTTP date or nonsense is none.
		{"date", "Wed, 21 Oct 2026 07:28:00 GMT", `{"error":"m"}`, nil, 0},
		{"negative", "-5", `{"error":"m"}`, nil, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(tt.body))
			})
			err := New(srv.URL, "").do(t.Context(), request{method: http.MethodGet, path: "/x"}, nil)
			apiErr, ok := errors.AsType[*APIError](err)
			if !ok || !slices.Equal(apiErr.Issues, tt.issues) || apiErr.RetryAfter != tt.wait {
				t.Fatalf("got %+v", apiErr)
			}
			if apiErr.HasIssue("demo_sandbox_limit") != (tt.name == "issues") || apiErr.HasIssue("") {
				t.Error("HasIssue disagrees with the issues")
			}
		})
	}
}

// A call may wait longer than the client's own timeout, and only that
// call: the client keeps its timeout for the next.
func TestACallMayHaveItsOwnTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		<-release
		_, _ = w.Write([]byte(`{}`))
	})
	t.Cleanup(func() { close(release) })
	c := New(srv.URL, "")
	before := c.httpClient.Timeout
	err := c.do(t.Context(), request{method: http.MethodGet, path: "/x", timeout: 50 * time.Millisecond}, nil)
	if err == nil || !strings.Contains(err.Error(), "did not answer in time") {
		t.Fatalf("err = %v", err)
	}
	if c.httpClient.Timeout != before || before != 30*time.Second {
		t.Fatalf("the client's timeout became %s", c.httpClient.Timeout)
	}
}

func TestAnAnswerIsReadUpToItsBound(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`"`))
		_, _ = io.Copy(w, io.LimitReader(zeros{}, maxAnswerBytes+10))
	})
	var out string
	if err := New(srv.URL, "").do(t.Context(), request{method: http.MethodGet, path: "/x"}, &out); err == nil {
		t.Fatal("an answer past the bound was taken whole")
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestNetworkErrorsReadPlainly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	err = New("http://"+addr, "").do(t.Context(), request{method: http.MethodGet, path: "/x"}, nil)
	if err == nil || !strings.Contains(err.Error(), "could not connect to the OneCLI API at "+addr) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := errors.AsType[*networkFailure](err); ok {
		t.Error("the internal retry marker leaked out of the client")
	}
}

// A create is sent with an Idempotency-Key, and sent again with the same
// key when the first try got no answer; a plain call is not retried.
func TestIdempotentPostIsRetriedOnceWithTheSameKey(t *testing.T) {
	var calls atomic.Int32
	keys := make(chan string, 4)
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Idempotency-Key")
		if calls.Add(1) == 1 {
			// Drop the connection: the client sees no answer.
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"v1","name":"Prod"}`))
	})
	v, err := New(srv.URL, "oc_k").CreateVault(t.Context(), "Prod")
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != "v1" || calls.Load() != 2 {
		t.Fatalf("vault %+v after %d calls", v, calls.Load())
	}
	first, second := <-keys, <-keys
	if first == "" || first != second {
		t.Errorf("Idempotency-Key %q then %q: want one key, sent twice", first, second)
	}

	calls.Store(0)
	if _, err := New(srv.URL, "oc_k").Vault(t.Context(), "v1"); err == nil {
		t.Fatal("a dropped GET answered")
	}
	if calls.Load() != 1 {
		t.Errorf("a GET was retried: %d calls", calls.Load())
	}
}

func TestEachCreateGetsItsOwnKey(t *testing.T) {
	keys := make(chan string, 2)
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Idempotency-Key")
		_, _ = w.Write([]byte(`{"id":"v1"}`))
	})
	c := New(srv.URL, "oc_k")
	for range 2 {
		if _, err := c.CreateVault(t.Context(), "Prod"); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := <-keys, <-keys; a == b {
		t.Errorf("two creates shared the key %q", a)
	}
}

func TestACancelledCallIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// With the body read, the server sees the client leave.
		_, _ = io.Copy(io.Discard, r.Body)
		cancel()
		<-r.Context().Done()
	})
	_, err := New(srv.URL, "oc_k").CreateVault(ctx, "Prod")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d", calls.Load())
	}
}

// The header rides on both transports buildHTTPClient can pick, and on the
// prefix probe as well as the call itself.
func TestEveryCallSendsOneCLIClient(t *testing.T) {
	clientid.SetVersion("3.0.0")
	t.Cleanup(func() { clientid.SetVersion("dev") })
	for _, name := range []string{"default transport", "SSL_CERT_FILE transport"} {
		t.Run(name, func(t *testing.T) {
			if name == "SSL_CERT_FILE transport" {
				f := filepath.Join(t.TempDir(), "ca.pem")
				if err := os.WriteFile(f, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("SSL_CERT_FILE", f)
			} else {
				t.Setenv("SSL_CERT_FILE", "")
			}
			seen := map[string]string{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen[r.URL.Path] = r.Header.Get(clientid.Header)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
			}))
			defer srv.Close()
			c := New(srv.URL, "oc_key_x")
			if _, err := c.Keys(t.Context()); err != nil {
				t.Fatal(err)
			}
			if len(seen) == 0 {
				t.Fatal("no call reached the server")
			}
			for p, v := range seen {
				if v != "onecli-cli/3.0.0" {
					t.Errorf("%s: %s = %q", p, clientid.Header, v)
				}
			}
		})
	}
}

func TestIsGatewayProxy(t *testing.T) {
	cases := map[string]bool{
		"http://x:oc_agent_abc_DEF@gw.example.com:10255": true,
		"https://x:oc_agent_abc@gw.example.com:443":      true,
		"http://corp-proxy:3128":                         false,
		"http://user:pass@corp-proxy:3128":               false,
		"http://oc_key_x:@corp-proxy:3128":               false,
		"http://onecli:RUNPASS@127.0.0.1:52011":          true,
		"http://onecli:RUNPASS@localhost:52011":          true,
		"http://onecli:pass@corp-proxy:3128":             false,
		"http://service-svc_1:RUNPASS@127.0.0.1:52011":   true,
		"http://service-svc_1:RUNPASS@corp-proxy:3128":   false,
	}
	for raw, want := range cases {
		u, _ := url.Parse(raw)
		if got := isGatewayProxy(u); got != want {
			t.Errorf("isGatewayProxy(%s) = %v, want %v", raw, got, want)
		}
	}
}

// The API key never rides through the gateway, on either transport; a
// plain proxy from the environment is still used (the control).
func TestAPIClientSkipsTheGatewayProxyOnly(t *testing.T) {
	for _, withCA := range []bool{false, true} {
		// "" is a plain proxy. The others are the gateway's shapes: a session
		// token, a signed-in command's forwarder, and that forwarder inside
		// `exec --service-id`.
		for _, user := range []string{"x:oc_agent_abc_DEF123", "onecli:RUNPASS", "service-svc_1:RUNPASS", ""} {
			gateway := user != ""
			name := "plain"
			if gateway {
				name = "gateway_" + strings.SplitN(user, ":", 2)[0]
			}
			if withCA {
				name += "_with_SSL_CERT_FILE"
			}
			t.Run(name, func(t *testing.T) {
				var keySeen string
				var direct, proxied atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// A proxied request carries the absolute URL.
					if r.URL.IsAbs() {
						proxied.Add(1)
					} else {
						direct.Add(1)
					}
					keySeen = r.Header.Get("Authorization")
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
				}))
				defer srv.Close()
				// The environment names srv as the proxy, with or without an
				// agent credential in it.
				pu, _ := url.Parse(srv.URL)
				if name, pass, ok := strings.Cut(user, ":"); ok {
					pu.User = url.UserPassword(name, pass)
				}
				orig := envProxy
				envProxy = func(*http.Request) (*url.URL, error) { return pu, nil }
				t.Cleanup(func() { envProxy = orig })
				t.Setenv("SSL_CERT_FILE", "")
				if withCA {
					f := filepath.Join(t.TempDir(), "ca.pem")
					_ = os.WriteFile(f, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o600)
					t.Setenv("SSL_CERT_FILE", f)
				}
				c := New(srv.URL, "oc_key_secret")
				if _, err := c.Keys(t.Context()); err != nil {
					t.Fatal(err)
				}
				if keySeen != "Bearer oc_key_secret" {
					t.Fatalf("key seen = %q", keySeen)
				}
				if gateway && (proxied.Load() != 0 || direct.Load() != 1) {
					t.Fatalf("the API key went through the gateway proxy (proxied=%d direct=%d)", proxied.Load(), direct.Load())
				}
				if !gateway && (proxied.Load() != 1 || direct.Load() != 0) {
					t.Fatalf("a plain proxy from the environment was dropped (proxied=%d direct=%d)", proxied.Load(), direct.Load())
				}
			})
		}
	}
}

// A proxy at the agent.env gateway address is skipped even when its user
// info has no credential shape the CLI knows; any other address is kept.
func TestAPIProxySkipsTheGatewayByAddress(t *testing.T) {
	origEnv, origAddr := envProxy, gatewayAddress
	t.Cleanup(func() { envProxy, gatewayAddress = origEnv, origAddr })
	gatewayAddress = func() string { return "gw.example.com:443" }
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v2/keys", nil)
	cases := map[string]bool{ // proxy URL -> want skipped
		"https://x:newformat_abc@gw.example.com:443": true,
		"https://gw.example.com:443":                 true,
		"http://corp-proxy:3128":                     false,
		"https://gw.example.com:8443":                false,
	}
	for raw, skip := range cases {
		pu, _ := url.Parse(raw)
		envProxy = func(*http.Request) (*url.URL, error) { return pu, nil }
		got, err := apiProxy(req)
		if err != nil {
			t.Fatal(err)
		}
		if skip != (got == nil) {
			t.Errorf("%s: proxy = %v, want skipped=%v", raw, got, skip)
		}
	}
	// No agent.env: nothing is skipped by address.
	gatewayAddress = func() string { return "" }
	pu, _ := url.Parse("http://corp-proxy:3128")
	envProxy = func(*http.Request) (*url.URL, error) { return pu, nil }
	if got, _ := apiProxy(req); got == nil {
		t.Error("with no agent.env, a plain proxy was dropped")
	}
}

// gatewayAddress reads the address from agent.env in ONECLI_HOME.
func TestGatewayAddressReadsAgentEnv(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "onecli")
	t.Setenv("ONECLI_HOME", dir)
	if got := gatewayAddress(); got != "" {
		t.Fatalf("no agent.env: got %q", got)
	}
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "agent.env"),
		[]byte("export HTTPS_PROXY='https://x:oc_agent_abc@gw.example.com:443'\n"), 0o600)
	if got := gatewayAddress(); got != "gw.example.com:443" {
		t.Fatalf("got %q", got)
	}
}

// A key goes to the API it was made at and nowhere else. An answer that
// points somewhere else (a redirect) is not followed, to another server
// or to another address of the same one: Go's own policy would send the
// key on to a subdomain, and to the same host on another port or scheme.
// The error names where the API pointed, and a retried call is not sent
// twice for it.
func TestARedirectIsNeverFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		_, _ = w.Write([]byte(`{"data":[],"nextCursor":null}`))
	})
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		var calls atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			http.Redirect(w, r, other.URL+"/v2/vaults?secret=in-the-query", status)
		})
		c := New(srv.URL, "oc_key_person_KEY123")
		for name, call := range map[string]func() error{
			"a read":           func() error { _, err := c.Keys(t.Context()); return err },
			"a write":          func() error { return c.RevokeKey(t.Context(), "key_1", false) },
			"a retried create": func() error { _, err := c.CreateVault(t.Context(), "Team"); return err },
		} {
			calls.Store(0)
			err := call()
			redirect, ok := errors.AsType[*RedirectError](err)
			if !ok || redirect.From != srv.URL || redirect.To != other.URL {
				t.Fatalf("%d, %s: err = %v", status, name, err)
			}
			if msg := err.Error(); !strings.Contains(msg, other.URL) || !strings.Contains(msg, "ONECLI_API_HOST") ||
				strings.Contains(msg, "secret") || strings.Contains(msg, "oc_key_") {
				t.Errorf("%d, %s: message = %q", status, name, msg)
			}
			if calls.Load() != 1 {
				t.Errorf("%d, %s: the call was sent %d times", status, name, calls.Load())
			}
		}
	}
	if elsewhere.Load() != 0 {
		t.Fatalf("%d calls followed a redirect", elsewhere.Load())
	}
}

// A 429 with a short Retry-After is waited out and sent again, twice at
// most, with the same Idempotency-Key. Each wait is the Retry-After plus
// a little spread.
func TestAShortRateLimitIsWaitedOutAndSentAgain(t *testing.T) {
	waits := RecordSleeps(t)
	var calls atomic.Int32
	keys := make(chan string, 4)
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Idempotency-Key")
		if calls.Add(1) <= 2 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"Too many."}}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"v1","name":"Prod"}`))
	})
	v, err := New(srv.URL, "oc_k").CreateVault(t.Context(), "Prod")
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != "v1" || calls.Load() != 3 {
		t.Fatalf("vault %+v after %d calls", v, calls.Load())
	}
	if first := <-keys; first == "" || first != <-keys || first != <-keys {
		t.Error("the tries did not share one Idempotency-Key")
	}
	if len(waits.Waits()) != 2 {
		t.Fatalf("waits = %v", waits.Waits())
	}
	for _, wait := range waits.Waits() {
		if wait < time.Second || wait >= time.Second+250*time.Millisecond {
			t.Errorf("wait %v: want the Retry-After plus under 250ms", wait)
		}
	}
}

func TestARateLimitIsSentAgainTwiceAtMost(t *testing.T) {
	waits := RecordSleeps(t)
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"Too many."}}`))
	})
	_, err := New(srv.URL, "oc_k").Vault(t.Context(), "v1")
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.StatusCode != http.StatusTooManyRequests || apiErr.RetryAfter != 2 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 3 || len(waits.Waits()) != 2 {
		t.Errorf("%d calls, waits %v: want 3 calls and 2 waits", calls.Load(), waits.Waits())
	}
}

// A long wait, or none named, fails at once: the command says how long.
func TestALongOrUnnamedRateLimitIsNotWaitedOut(t *testing.T) {
	for _, retryAfter := range []string{"6", "60", ""} {
		waits := RecordSleeps(t)
		var calls atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := New(srv.URL, "oc_k").Vault(t.Context(), "v1")
		if !IsStatus(err, http.StatusTooManyRequests) {
			t.Fatalf("Retry-After %q: err = %v", retryAfter, err)
		}
		if calls.Load() != 1 || len(waits.Waits()) != 0 {
			t.Errorf("Retry-After %q: %d calls, waits %v", retryAfter, calls.Load(), waits.Waits())
		}
	}
}

func TestOnlyA429IsWaitedOut(t *testing.T) {
	waits := RecordSleeps(t)
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	if _, err := New(srv.URL, "oc_k").Vault(t.Context(), "v1"); err == nil {
		t.Fatal("a 503 answered")
	}
	if calls.Load() != 1 || len(waits.Waits()) != 0 {
		t.Errorf("%d calls, waits %v", calls.Load(), waits.Waits())
	}
}

// A cancel during the wait (Ctrl-C) ends the call with the cancel, not
// the 429, and sends nothing more.
func TestACancelledWaitStopsTheRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	RecordSleeps(t, cancel)
	var calls atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, err := New(srv.URL, "oc_k").Vault(ctx, "v1")
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Errorf("err = %v after %d calls: want the cancel after one call", err, calls.Load())
	}
}

// A create without an Idempotency-Key could run twice: it is not sent
// again. One with a key is. A change (PATCH) is not, key or none: the API
// honors the key on POST only.
func TestOnlyACallSafeToRepeatIsSentAgain(t *testing.T) {
	for _, tt := range []struct {
		method string
		keyed  bool
		calls  int32
	}{
		{http.MethodPost, false, 1},
		{http.MethodPatch, false, 1},
		{http.MethodPost, true, 3},
		{http.MethodPatch, true, 1},
		{http.MethodGet, false, 3},
		{http.MethodPut, false, 3},
		{http.MethodDelete, false, 3},
	} {
		RecordSleeps(t)
		var calls atomic.Int32
		srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		err := New(srv.URL, "oc_k").do(t.Context(), request{method: tt.method, path: "/x", idempotent: tt.keyed}, nil)
		if !IsStatus(err, http.StatusTooManyRequests) || calls.Load() != tt.calls {
			t.Errorf("%s keyed=%v: err %v after %d calls, want %d", tt.method, tt.keyed, err, calls.Load(), tt.calls)
		}
	}
}
