package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestKeys(t *testing.T) {
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		wantIDs   []string
		wantErr   error
		wantCalls int
	}{
		{
			name: "one page",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"data":[{"id":"k1","name":"a","permissions":["manage"],"createdVia":"dashboard","createdAt":"2026-11-27T00:00:00.000Z","expiresAt":null,"lastUsedAt":null}],"nextCursor":null}`))
			},
			wantIDs:   []string{"k1"},
			wantCalls: 1,
		},
		{
			name: "follows the cursor",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("cursor") == "c+1" {
					_, _ = w.Write([]byte(`{"data":[{"id":"k2"}],"nextCursor":null}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"k1"}],"nextCursor":"c+1"}`))
			},
			wantIDs:   []string{"k1", "k2"},
			wantCalls: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/v2/keys" || r.Method != http.MethodGet {
					t.Errorf("got %s %s", r.Method, r.URL.Path)
				}
				tt.handler(w, r)
			}))
			defer srv.Close()
			keys, err := New(srv.URL, "oc_k").Keys(t.Context())
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			var ids []string
			for _, k := range keys {
				ids = append(ids, k.ID)
			}
			if strings.Join(ids, ",") != strings.Join(tt.wantIDs, ",") {
				t.Errorf("ids = %v, want %v", ids, tt.wantIDs)
			}
			if calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestKeysStopsOnARepeatedCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[],"nextCursor":"again"}`))
	}))
	defer srv.Close()
	_, err := New(srv.URL, "oc_k").Keys(t.Context())
	if err == nil || !strings.Contains(err.Error(), "cursor twice") {
		t.Fatalf("want the repeated cursor error, got %v", err)
	}
}

func TestRevokeKey(t *testing.T) {
	var path, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.RequestURI(), r.Method
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := New(srv.URL, "oc_k").RevokeKey(t.Context(), "k/1", false); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/v2/keys/k%2F1" {
		t.Errorf("got %s %s", method, path)
	}
	// The auth keys the key made are revoked with it only when asked.
	if err := New(srv.URL, "oc_k").RevokeKey(t.Context(), "k/1", true); err != nil {
		t.Fatal(err)
	}
	if path != "/v2/keys/k%2F1?revokeAuthKeys=true" {
		t.Errorf("got %s", path)
	}
}
