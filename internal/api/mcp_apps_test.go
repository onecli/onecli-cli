package api

import (
	"fmt"
	"testing"
)

func TestMcpAppRoutes(t *testing.T) {
	const app = `{"id":"chatgpt","name":"ChatGPT","allowed":false`
	for _, tc := range []struct {
		name        string
		call        func(c *Client) error
		answer      string
		method, uri string
		body        string
	}{
		{name: "the apps", answer: `{"data":[` + app + `}],"nextCursor":null}`,
			call: func(c *Client) error {
				l, err := c.McpApps(t.Context())
				if err == nil && (len(l) != 1 || l[0].ID != "chatgpt" || l[0].Name != "ChatGPT" || l[0].Allowed) {
					err = fmt.Errorf("apps = %+v", l)
				}
				return err
			}, method: "GET", uri: "/v2/org/mcp-apps?limit=100"},
		{name: "block an app", answer: app + `,"endedSessionCount":3}`,
			call: func(c *Client) error {
				a, err := c.SetMcpAppAllowed(t.Context(), "chat/gpt", false)
				if err == nil && (a.ID != "chatgpt" || a.Allowed || a.EndedSessionCount != 3) {
					err = fmt.Errorf("change = %+v", a)
				}
				return err
			}, method: "PATCH", uri: "/v2/org/mcp-apps/chat%2Fgpt", body: `{"allowed":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := routeServer(t, 200, tc.answer)
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			got := (*calls)[0]
			if got.method != tc.method || got.uri != tc.uri || got.body != tc.body || got.idempotency != "" {
				t.Fatalf("sent %+v", got)
			}
		})
	}
}
