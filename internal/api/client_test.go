package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
		if err := New(srv.URL, key).do(context.Background(), request{method: http.MethodGet, path: "/x"}, nil); err != nil {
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
	if err := c.do(context.Background(), request{method: http.MethodPost, path: "/x", body: map[string]string{"name": "n"}}, nil); err != nil {
		t.Fatal(err)
	}
	if contentType != "application/json" || body["name"] != "n" {
		t.Errorf("POST: Content-Type %q, body %v", contentType, body)
	}
	if err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, nil); err != nil {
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
	if err := New(srv.URL+"/", "").do(context.Background(), request{method: http.MethodGet, path: "/v2/vaults"}, nil); err != nil {
		t.Fatal(err)
	}
	if path != "/v2/vaults" {
		t.Errorf("path = %q", path)
	}
}

func TestDoHandles204(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	var out map[string]any
	if err := New(srv.URL, "").do(context.Background(), request{method: http.MethodDelete, path: "/x"}, &out); err != nil {
		t.Fatalf("204: %v", err)
	}
}

func TestDoRefusesAnAnswerThatIsNotJSON(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) })
	var out map[string]any
	err := New(srv.URL, "").do(context.Background(), request{method: http.MethodGet, path: "/x"}, &out)
	if err == nil || !strings.Contains(err.Error(), "not the JSON") {
		t.Fatalf("err = %v", err)
	}
}

// Every error shape the API has reads as one APIError.
func TestParseAPIError(t *testing.T) {
	tests := []struct {
		name               string
		status             int
		body               string
		msg, code, errType string
	}{
		{"v2", 404, `{"error":{"code":"not_found","message":"No such vault","details":[]}}`, "No such vault", "not_found", ""},
		{"v1", 401, `{"error":{"message":"Bad key","type":"authentication_error"}}`, "Bad key", "", "authentication_error"},
		{"flat", 400, `{"error":"identifier already exists"}`, "identifier already exists", "", ""},
		{"not json", 500, `oops`, "Internal Server Error", "", ""},
		{"empty", 502, ``, "Bad Gateway", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			})
			err := New(srv.URL, "").do(context.Background(), request{method: http.MethodGet, path: "/x"}, nil)
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("err = %T %v", err, err)
			}
			if apiErr.StatusCode != tt.status || apiErr.Message != tt.msg || apiErr.Code != tt.code || apiErr.Type != tt.errType {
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
			err := New(srv.URL, "").do(context.Background(), request{method: http.MethodGet, path: "/x"}, nil)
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
	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x", timeout: 50 * time.Millisecond}, nil)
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
	if err := New(srv.URL, "").do(context.Background(), request{method: http.MethodGet, path: "/x"}, &out); err == nil {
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
	err = New("http://"+addr, "").do(context.Background(), request{method: http.MethodGet, path: "/x"}, nil)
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
	v, err := New(srv.URL, "oc_k").CreateVault(context.Background(), "Prod")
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
	if _, err := New(srv.URL, "oc_k").Vault(context.Background(), "v1"); err == nil {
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
		if _, err := c.CreateVault(context.Background(), "Prod"); err != nil {
			t.Fatal(err)
		}
	}
	if a, b := <-keys, <-keys; a == b {
		t.Errorf("two creates shared the key %q", a)
	}
}

func TestACancelledCallIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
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
