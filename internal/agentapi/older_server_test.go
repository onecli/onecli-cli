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

// badName is a refusal for another reason.
const badName = `{"error":{"code":"validation_failed","message":"The request is not valid.","details":[{"field":"name","issue":"too_small","message":"Too short"}]}}`

// kindCall is one of the calls that send a kind: the connect trade and the
// start of a sign-up.
type kindCall struct {
	name string
	ok   string // the server's 201 answer
	send func(c *Client, kind string) error
}

var kindCalls = []kindCall{
	{"connect", `{"id":"agt_1","name":"mac","vaultId":"vlt_1","gateway":{"address":"gw.example.com:443","scheme":"https"},"credential":"oc_agent_test"}`,
		func(c *Client, kind string) error {
			_, _, err := c.Connect(context.Background(), "tok", "", ConnectInput{Runtime: "macos", Name: "mac", Kind: kind})
			return err
		}},
	{"sign-up", `{"id":"sgn_1","userCode":"ABCD-EFGH","verificationUrl":"https://app.example.com/connect-agent","pollToken":"poll_test","expiresAt":"2026-12-01T12:00:00Z","interval":5}`,
		func(c *Client, kind string) error {
			_, err := c.StartSignup(context.Background(), SignupInput{Runtime: "macos", Name: "mac", Kind: kind})
			return err
		}},
}

// refusingServer answers each POST with refuse(body) as a 422 when that is
// not "", else 201 with ok, and records every body it got.
func refusingServer(t *testing.T, ok string, refuse func(body map[string]any) string) (*Client, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if answer := refuse(body); answer != "" {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(answer))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(ok))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL), func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), bodies...)
	}
}

// A server that does not know kind refuses it. The call is sent once more
// without it, and everything else unchanged.
func TestRetriesWithoutKindWhenTheServerDoesNotKnowIt(t *testing.T) {
	for _, call := range kindCalls {
		t.Run(call.name, func(t *testing.T) {
			client, bodies := refusingServer(t, call.ok, func(body map[string]any) string {
				if _, ok := body["kind"]; ok {
					return unknownKind
				}
				return ""
			})
			if err := call.send(client, "claude"); err != nil {
				t.Fatal(err)
			}
			got := bodies()
			if len(got) != 2 {
				t.Fatalf("want 2 calls, got %d", len(got))
			}
			if got[0]["kind"] != "claude" {
				t.Fatalf("first body = %v, want kind claude", got[0])
			}
			if _, ok := got[1]["kind"]; ok || got[1]["runtime"] != "macos" || got[1]["name"] != "mac" {
				t.Fatalf("second body = %v, want the same without kind", got[1])
			}
		})
	}
}

// Any other refusal is the server's real answer: it is sent once.
func TestSendsOnceForAnyOtherRefusal(t *testing.T) {
	for _, call := range kindCalls {
		for _, tc := range []struct {
			name, kind, answer string
		}{
			{"another field is wrong", "claude", badName},
			{"no kind to drop", "", unknownKind},
		} {
			t.Run(call.name+"/"+tc.name, func(t *testing.T) {
				client, bodies := refusingServer(t, call.ok, func(map[string]any) string { return tc.answer })
				if err := call.send(client, tc.kind); err == nil {
					t.Fatal("want the server's refusal")
				}
				if n := len(bodies()); n != 1 {
					t.Fatalf("want 1 call, got %d", n)
				}
			})
		}
	}
}
