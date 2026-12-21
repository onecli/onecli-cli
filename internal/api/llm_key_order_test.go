package api

import "testing"

// A rest reads its service, until and reason; a missing reason is nil.
func TestLlmKeyRestsDecode(t *testing.T) {
	c, _ := recorder(t, map[string]string{"GET /v2/vaults/v1/llm-key-rests": `{"data":[` +
		`{"serviceId":"s1","provider":"anthropic","until":"2026-12-21T13:40:00Z","reason":"plan_limit_reached"},` +
		`{"serviceId":"s2","provider":"anthropic","until":"2026-12-21T13:41:00Z","reason":null}]}`})
	rests, err := c.LlmKeyRests(t.Context(), "v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(rests) != 2 || rests[0].ServiceID != "s1" || rests[0].Until != "2026-12-21T13:40:00Z" ||
		rests[0].Reason == nil || *rests[0].Reason != "plan_limit_reached" || rests[1].Reason != nil {
		t.Fatalf("rests = %+v", rests)
	}
}
