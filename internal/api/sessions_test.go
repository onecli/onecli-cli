package api

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// A new session shows its token once: the start is never sent with an
// Idempotency-Key, so no replay could hand the token out a second time,
// and the server refuses one. No way of printing the answer shows it.
func TestStartSessionIsNeverReplayedAndHidesItsToken(t *testing.T) {
	c, calls := recorder(t, map[string]string{
		"POST /v2/agent-sessions": `{"id":"ses_1","name":"Bot","vaultId":"v1","status":"live","serviceCount":2,` +
			`"expiresAt":"2026-12-01T01:00:00Z","token":"oc_agent_tok_CANARY","gateway":{"address":"gw.example.com:443","scheme":"https"}}`,
	})
	got, err := c.StartSession(t.Context(), NewSession{VaultID: "v1", Services: AllServices})
	if err != nil {
		t.Fatal(err)
	}
	if got.Token != "oc_agent_tok_CANARY" || got.ID != "ses_1" || got.Gateway.Address != "gw.example.com:443" || got.ServiceCount != 2 {
		t.Errorf("session = %+v", got)
	}
	if (*calls)[0].idempotency != "" {
		t.Error("a session start was sent with an Idempotency-Key")
	}
	for _, s := range []string{fmt.Sprint(got), fmt.Sprintf("%+v", got), fmt.Sprintf("%#v", got), fmt.Sprintf("%v", &got)} {
		if strings.Contains(s, "CANARY") {
			t.Errorf("the token shows in %q", s)
		}
	}
}

func TestSessionsListFiltersByQuery(t *testing.T) {
	c, calls := recorder(t, map[string]string{"GET /v2/agent-sessions": `{"data":[{"id":"a1"}],"nextCursor":null}`})
	sessions, err := c.Sessions(t.Context(), url.Values{"vault": {"v1"}, "status": {"live"}})
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %v, err %v", sessions, err)
	}
	q, _ := url.ParseQuery((*calls)[0].query)
	if q.Get("vault") != "v1" || q.Get("status") != "live" || q.Get("limit") != "100" {
		t.Errorf("query = %s", (*calls)[0].query)
	}
}
