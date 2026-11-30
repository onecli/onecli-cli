package agentapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A server from before 3.2 refuses a runtime or a field it does not know.
// The trade is sent once more with what it does know.
func TestConnectFallsBackForAnOlderServer(t *testing.T) {
	var bodies []ConnectInput
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in ConnectInput
		_ = json.Unmarshal(raw, &in)
		bodies = append(bodies, in)
		w.Header().Set("Content-Type", "application/json")
		if in.Kind != "" || (in.Runtime != "linux" && in.Runtime != "docker") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"validation_failed","message":"The request is not valid.","details":[]}}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"agt_1","name":"a","vaultId":"v","gateway":{"address":"a:1","scheme":"https"},"credential":"c"}`))
	}))
	defer srv.Close()

	agent, created, err := New(srv.URL).Connect(context.Background(), "tok", "", ConnectInput{Runtime: "macos", Kind: "claude", Name: "mac"})
	if err != nil || !created || agent.ID != "agt_1" {
		t.Fatalf("connect: agent=%+v created=%v err=%v", agent, created, err)
	}
	if len(bodies) != 2 {
		t.Fatalf("want 2 calls, got %d", len(bodies))
	}
	if got := bodies[1]; got.Runtime != "linux" || got.Kind != "" || got.Name != "mac" {
		t.Fatalf("second body = %+v, want runtime linux, no kind, the same name", got)
	}
}

// A body the older server already takes is sent once: a refusal is the
// server's real answer, never retried.
func TestConnectDoesNotRetryABodyAnOlderServerKnows(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"validation_failed","message":"The request is not valid.","details":[]}}`))
	}))
	defer srv.Close()

	if _, _, err := New(srv.URL).Connect(context.Background(), "tok", "", ConnectInput{Runtime: "linux"}); err == nil {
		t.Fatal("want the server's refusal")
	}
	if calls != 1 {
		t.Fatalf("want 1 call, got %d", calls)
	}
}
