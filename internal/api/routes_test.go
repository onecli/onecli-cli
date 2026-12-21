package api

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// call is one request the test API saw.
type call struct {
	method, path, query, body, idempotency string
}

// recorder answers with the given bodies by "METHOD path" and records
// every request.
func recorder(t *testing.T, answers map[string]string) (*Client, *[]call) {
	t.Helper()
	var calls []call
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, string(body), r.Header.Get("Idempotency-Key")})
		answer, ok := answers[r.Method+" "+r.URL.EscapedPath()]
		switch {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"Not found"}}`))
		case answer == "":
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(answer))
		}
	})
	return New(srv.URL, "oc_key_test"), &calls
}

// Each owner call sends the method and path the v2 API has.
func TestOwnerCallsUseTheV2Routes(t *testing.T) {
	ctx := t.Context()
	page := `{"data":[],"nextCursor":null}`
	lists := map[string]bool{"vaults": true, "services": true, "sessions": true, "requests": true, "keys": true}
	tests := []struct {
		name  string
		route string
		do    func(c *Client) error
		body  string
	}{
		{"vaults", "GET /v2/vaults", func(c *Client) error { _, err := c.Vaults(ctx); return err }, ""},
		{"vault", "GET /v2/vaults/v%2F1", func(c *Client) error { _, err := c.Vault(ctx, "v/1"); return err }, ""},
		{"create vault", "POST /v2/vaults", func(c *Client) error { _, err := c.CreateVault(ctx, "Prod"); return err }, `{"name":"Prod"}`},
		{"rename vault", "PATCH /v2/vaults/v1", func(c *Client) error { _, err := c.RenameVault(ctx, "v1", "New"); return err }, `{"name":"New"}`},
		{"delete vault", "DELETE /v2/vaults/v1", func(c *Client) error { return c.DeleteVault(ctx, "v1") }, ""},
		{"llm key order", "GET /v2/vaults/v1/llm-key-order", func(c *Client) error { _, err := c.LlmKeyOrders(ctx, "v1"); return err }, ""},
		{"set llm key order", "PUT /v2/vaults/v1/llm-key-order/anthropic", func(c *Client) error {
			_, err := c.SetLlmKeyOrder(ctx, "v1", "anthropic", []string{"s2", "s1"})
			return err
		}, `{"serviceIds":["s2","s1"]}`},
		{"reset llm key order", "DELETE /v2/vaults/v1/llm-key-order/anthropic", func(c *Client) error { return c.ResetLlmKeyOrder(ctx, "v1", "anthropic") }, ""},
		{"llm key rests", "GET /v2/vaults/v1/llm-key-rests", func(c *Client) error { _, err := c.LlmKeyRests(ctx, "v1"); return err }, ""},
		{"wake llm key", "DELETE /v2/vaults/v1/llm-key-rests/s%2F1", func(c *Client) error { return c.WakeLlmKey(ctx, "v1", "s/1") }, ""},
		{"services", "GET /v2/vaults/v1/services", func(c *Client) error { _, err := c.Services(ctx, "v1"); return err }, ""},
		{"service", "GET /v2/services/s1", func(c *Client) error { _, err := c.Service(ctx, "s1"); return err }, ""},
		{"rename service", "PATCH /v2/services/s1", func(c *Client) error {
			_, err := c.ChangeService(ctx, "s1", ServiceChange{Name: "N"})
			return err
		}, `{"name":"N"}`},
		{"move service", "PATCH /v2/services/s1", func(c *Client) error {
			_, err := c.ChangeService(ctx, "s1", ServiceChange{VaultID: "v2"})
			return err
		}, `{"vaultId":"v2"}`},
		{"delete service", "DELETE /v2/services/s1", func(c *Client) error { return c.DeleteService(ctx, "s1") }, ""},
		{"sessions", "GET /v2/agent-sessions", func(c *Client) error { _, err := c.Sessions(ctx, nil); return err }, ""},
		{"session", "GET /v2/agent-sessions/a1", func(c *Client) error { _, err := c.Session(ctx, "a1"); return err }, ""},
		{"start session", "POST /v2/agent-sessions", func(c *Client) error {
			_, err := c.StartSession(ctx, NewSession{VaultID: "v1", Services: AllServices})
			return err
		}, `{"vaultId":"v1","services":"all"}`},
		{"start session for some", "POST /v2/agent-sessions", func(c *Client) error {
			_, err := c.StartSession(ctx, NewSession{VaultID: "v1", Services: []string{"s1", "s2"}, ExpiresIn: 3600, Name: "Bot"})
			return err
		}, `{"vaultId":"v1","services":["s1","s2"],"name":"Bot","expiresIn":3600}`},
		{"rename session", "PATCH /v2/agent-sessions/a1", func(c *Client) error {
			_, err := c.ChangeSession(ctx, "a1", SessionChange{Name: "Bot"})
			return err
		}, `{"name":"Bot"}`},
		{"extend session", "PATCH /v2/agent-sessions/a1", func(c *Client) error {
			_, err := c.ChangeSession(ctx, "a1", SessionChange{ExpiresIn: 900})
			return err
		}, `{"expiresIn":900}`},
		{"session with no end", "PATCH /v2/agent-sessions/a1", func(c *Client) error {
			_, err := c.ChangeSession(ctx, "a1", SessionChange{NoExpiry: true})
			return err
		}, `{"noExpiry":true}`},
		{"end session", "DELETE /v2/agent-sessions/a1", func(c *Client) error { return c.EndSession(ctx, "a1") }, ""},
		{"add service to session", "PUT /v2/agent-sessions/a1/services/s1", func(c *Client) error { return c.AddSessionService(ctx, "a1", "s1") }, ""},
		{"remove service from session", "DELETE /v2/agent-sessions/a1/services/s1", func(c *Client) error { return c.RemoveSessionService(ctx, "a1", "s1") }, ""},
		{"keys", "GET /v2/keys", func(c *Client) error { _, err := c.Keys(ctx); return err }, ""},
		{"key", "GET /v2/keys/k1", func(c *Client) error { _, err := c.Key(ctx, "k1"); return err }, ""},
		{"revoke key", "DELETE /v2/keys/k1", func(c *Client) error { return c.RevokeKey(ctx, "k1", false) }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer := `{}`
			switch {
			case strings.HasPrefix(tt.route, "DELETE"), strings.HasPrefix(tt.route, "PUT"):
				answer = ""
			case lists[tt.name]:
				answer = page
			}
			c, calls := recorder(t, map[string]string{tt.route: answer})
			if err := tt.do(c); err != nil {
				t.Fatal(err)
			}
			got := (*calls)[0]
			if got.method+" "+got.path != tt.route {
				t.Errorf("sent %s %s, want %s", got.method, got.path, tt.route)
			}
			if tt.body != "" && strings.TrimSpace(got.body) != tt.body {
				t.Errorf("body = %s, want %s", got.body, tt.body)
			}
		})
	}
}

const canary = "sk_live_CANARY_must_never_show_4f9a"
