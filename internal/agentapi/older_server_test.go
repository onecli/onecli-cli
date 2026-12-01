package agentapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// unknownKind is what a server that does not know kind answers: the /v2
// validation error for a key it does not recognize.
const unknownKind = `{"error":{"code":"validation_failed","message":"The request is not valid.","details":[{"field":"","issue":"unrecognized_keys","message":"Unrecognized key: \"kind\""}],"requestId":"req_1"}}`

// connectServer answers POST /v2/agents with refuse(body), or a new agent
// when it returns "", and records each body it got.
func connectServer(t *testing.T, refuse func(in ConnectInput) string) (*httptest.Server, func() []ConnectInput) {
	t.Helper()
	var mu sync.Mutex
	var bodies []ConnectInput
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var in ConnectInput
		_ = json.Unmarshal(raw, &in)
		mu.Lock()
		bodies = append(bodies, in)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if answer := refuse(in); answer != "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(answer))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"agt_1","name":"mac","vaultId":"vlt_1","gateway":{"address":"gw.example.com:443","scheme":"https"},"credential":"oc_agent_test"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []ConnectInput {
		mu.Lock()
		defer mu.Unlock()
		return append([]ConnectInput(nil), bodies...)
	}
}

// A server that does not know kind refuses it. The trade is sent once more
// without it, and everything else unchanged.
func TestConnectRetriesWithoutKindWhenTheServerDoesNotKnowIt(t *testing.T) {
	srv, bodies := connectServer(t, func(in ConnectInput) string {
		if in.Kind != "" {
			return unknownKind
		}
		return ""
	})

	agent, created, err := New(srv.URL).Connect(context.Background(), "tok", "", ConnectInput{Runtime: "macos", Kind: "claude", Name: "mac"})
	if err != nil || !created || agent.ID != "agt_1" {
		t.Fatalf("connect: agent=%+v created=%v err=%v", agent, created, err)
	}
	got := bodies()
	if len(got) != 2 {
		t.Fatalf("want 2 calls, got %d", len(got))
	}
	if want := (ConnectInput{Runtime: "macos", Name: "mac"}); got[1] != want {
		t.Fatalf("second body = %+v, want %+v", got[1], want)
	}
}

// Any other refusal is the server's real answer: it is sent once.
func TestConnectSendsOnceForAnyOtherRefusal(t *testing.T) {
	cases := []struct {
		name   string
		in     ConnectInput
		answer string
	}{
		{"another field is wrong", ConnectInput{Runtime: "linux", Kind: "claude", Name: "x"},
			`{"error":{"code":"validation_failed","message":"The request is not valid.","details":[{"field":"name","issue":"too_small","message":"Too short"}]}}`},
		{"no kind to drop", ConnectInput{Runtime: "linux"}, unknownKind},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, bodies := connectServer(t, func(ConnectInput) string { return c.answer })
			if _, _, err := New(srv.URL).Connect(context.Background(), "tok", "", c.in); err == nil {
				t.Fatal("want the server's refusal")
			}
			if n := len(bodies()); n != 1 {
				t.Fatalf("want 1 call, got %d", n)
			}
		})
	}
}
