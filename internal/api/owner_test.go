package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	ctx := context.Background()
	page := `{"data":[],"nextCursor":null}`
	lists := map[string]bool{"vaults": true, "items": true, "agents": true, "tokens": true, "keys": true}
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
		{"items", "GET /v2/vaults/v1/items", func(c *Client) error { _, err := c.Items(ctx, "v1"); return err }, ""},
		{"item", "GET /v2/items/i1", func(c *Client) error { _, err := c.Item(ctx, "i1"); return err }, ""},
		{"rename item", "PATCH /v2/items/i1", func(c *Client) error {
			_, err := c.ChangeItem(ctx, "i1", ItemChange{Name: "N"})
			return err
		}, `{"name":"N"}`},
		{"move item", "PATCH /v2/items/i1", func(c *Client) error {
			_, err := c.ChangeItem(ctx, "i1", ItemChange{VaultID: "v2"})
			return err
		}, `{"vaultId":"v2"}`},
		{"delete item", "DELETE /v2/items/i1", func(c *Client) error { return c.DeleteItem(ctx, "i1") }, ""},
		{"agents", "GET /v2/agents", func(c *Client) error { _, err := c.Agents(ctx, nil); return err }, ""},
		{"agent", "GET /v2/agents/a1", func(c *Client) error { _, err := c.Agent(ctx, "a1"); return err }, ""},
		{"rename agent", "PATCH /v2/agents/a1", func(c *Client) error { _, err := c.RenameAgent(ctx, "a1", "Bot"); return err }, `{"name":"Bot"}`},
		{"disconnect agent", "DELETE /v2/agents/a1", func(c *Client) error { return c.DisconnectAgent(ctx, "a1") }, ""},
		{"tokens", "GET /v2/vaults/v1/connect-tokens", func(c *Client) error { _, err := c.ConnectTokens(ctx, "v1"); return err }, ""},
		{"create token", "POST /v2/vaults/v1/connect-tokens", func(c *Client) error {
			_, err := c.CreateConnectToken(ctx, "v1", NewConnectToken{ExpiresInMinutes: 15})
			return err
		}, `{"expiresInMinutes":15}`},
		{"revoke token", "DELETE /v2/vaults/v1/connect-tokens/t1", func(c *Client) error { return c.RevokeConnectToken(ctx, "v1", "t1") }, ""},
		{"keys", "GET /v2/keys", func(c *Client) error { _, err := c.Keys(ctx); return err }, ""},
		{"key", "GET /v2/keys/k1", func(c *Client) error { _, err := c.Key(ctx, "k1"); return err }, ""},
		{"revoke key", "DELETE /v2/keys/k1", func(c *Client) error { return c.RevokeKey(ctx, "k1") }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer := `{}`
			switch {
			case strings.HasPrefix(tt.route, "DELETE"):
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

// A connect token shows its value once: it is never sent with an
// Idempotency-Key, so no replay could hand it out a second time.
func TestCreateConnectTokenIsNeverReplayed(t *testing.T) {
	c, calls := recorder(t, map[string]string{
		"POST /v2/vaults/v1/connect-tokens": `{"id":"t1","vaultId":"v1","connectToken":"oc_connect_x","expiresAt":"2026-12-01T00:15:00Z"}`,
	})
	tok, err := c.CreateConnectToken(context.Background(), "v1", NewConnectToken{ExpiresInMinutes: 15})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Token != "oc_connect_x" || tok.ID != "t1" {
		t.Errorf("token = %+v", tok)
	}
	if (*calls)[0].idempotency != "" {
		t.Error("a connect token create was sent with an Idempotency-Key")
	}
}

func TestAgentsListFiltersByQuery(t *testing.T) {
	c, calls := recorder(t, map[string]string{"GET /v2/agents": `{"data":[{"id":"a1"}],"nextCursor":null}`})
	agents, err := c.Agents(context.Background(), url.Values{"vault": {"v1"}, "createdBy": {"me"}})
	if err != nil || len(agents) != 1 {
		t.Fatalf("agents %v, err %v", agents, err)
	}
	q, _ := url.ParseQuery((*calls)[0].query)
	if q.Get("vault") != "v1" || q.Get("createdBy") != "me" || q.Get("limit") != "100" {
		t.Errorf("query = %s", (*calls)[0].query)
	}
}

func TestListAllFollowsPagesAndBoundsThem(t *testing.T) {
	served := 0
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		served++
		cursor := r.URL.Query().Get("cursor")
		switch cursor {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"id":"v1"}],"nextCursor":"p2"}`))
		case "p2":
			_, _ = w.Write([]byte(`{"data":[{"id":"v2"}],"nextCursor":""}`))
		}
	})
	vaults, err := New(srv.URL, "oc_k").Vaults(context.Background())
	if err != nil || len(vaults) != 2 || vaults[1].ID != "v2" || served != 2 {
		t.Fatalf("vaults %v, err %v, %d calls", vaults, err, served)
	}

	n := 0
	srv = serve(t, func(w http.ResponseWriter, _ *http.Request) {
		n++
		_, _ = fmt.Fprintf(w, `{"data":[],"nextCursor":"c%d"}`, n)
	})
	if _, err := New(srv.URL, "oc_k").Vaults(context.Background()); err == nil || !strings.Contains(err.Error(), "pages") {
		t.Fatalf("an endless list ended with %v", err)
	}
	if n != maxPages {
		t.Errorf("walked %d pages, want the bound %d", n, maxPages)
	}
}

func TestAnEmptyListIsAnEmptySlice(t *testing.T) {
	c, _ := recorder(t, map[string]string{"GET /v2/vaults": `{"data":[],"nextCursor":null}`})
	vaults, err := c.Vaults(context.Background())
	if err != nil || vaults == nil {
		t.Fatalf("vaults = %#v, err %v: want [] so JSON prints []", vaults, err)
	}
}

const canary = "sk_live_CANARY_must_never_show_4f9a"

// The value is sent once, in the body of the create, and nowhere else.
func TestAddItemSendsTheValueOnlyInTheBody(t *testing.T) {
	c, calls := recorder(t, map[string]string{
		"POST /v2/vaults/v1/items": `{"id":"i1","vaultId":"v1","kind":"api_key","name":"Stripe","hosts":["api.stripe.com"],"sentAs":"Bearer ••••"}`,
	})
	in := NewItem{Kind: "api_key", Name: "Stripe", Value: canary, HostPattern: "api.stripe.com"}
	it, err := c.AddItem(context.Background(), "v1", in)
	if err != nil {
		t.Fatal(err)
	}
	got := (*calls)[0]
	var body map[string]string
	if err := json.Unmarshal([]byte(got.body), &body); err != nil || body["value"] != canary {
		t.Fatalf("body = %s", got.body)
	}
	if strings.Contains(got.path+got.query, canary) {
		t.Error("the value is in the URL")
	}
	if got.idempotency == "" {
		t.Error("an item create was sent without an Idempotency-Key")
	}
	if data, _ := json.Marshal(it); strings.Contains(string(data), canary) {
		t.Error("the answer holds the value")
	}
}

// No way of printing a NewItem shows its value.
func TestNewItemNeverPrintsItsValue(t *testing.T) {
	in := NewItem{Kind: "api_key", Name: "Stripe", Value: canary, HostPattern: "api.stripe.com"}
	shown := []string{
		// Every verb is tried on purpose, %s included.
		fmt.Sprint(in), fmt.Sprintf("%v", in), fmt.Sprintf("%+v", in), fmt.Sprintf("%#v", in), fmt.Sprintf("%s", in), //nolint:staticcheck
		fmt.Sprint(&in), fmt.Sprintf("%+v", &in), fmt.Sprintf("%#v", &in),
	}
	if data, err := json.Marshal(in.Redacted()); err == nil {
		shown = append(shown, string(data))
	}
	for _, s := range shown {
		if strings.Contains(s, canary) {
			t.Errorf("the value shows in %q", s)
		}
	}
	if in.Redacted().Value != Hidden || in.Value != canary {
		t.Error("Redacted changed the original, or did not hide the value")
	}
}

func TestWhoAmIFallsBackToV1User(t *testing.T) {
	c, calls := recorder(t, map[string]string{"GET /v1/user": `{"id":"u1","email":"a@b.c","name":"Ada"}`})
	me, err := c.WhoAmI(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if me.User.Email != "a@b.c" || me.User.Name == nil || *me.User.Name != "Ada" || len(*calls) != 2 {
		t.Errorf("me = %+v after %d calls", me, len(*calls))
	}

	c, _ = recorder(t, map[string]string{"GET /v2/me": `{"user":{"id":"u1","email":"a@b.c","name":null},"organizations":[],"activeOrganizationId":null}`})
	if me, err := c.WhoAmI(context.Background()); err != nil || me.User.Email != "a@b.c" {
		t.Fatalf("v2: %+v, %v", me, err)
	}
}

func TestKeysOn404IsUnsupported(t *testing.T) {
	c, _ := recorder(t, nil)
	if _, err := c.Keys(context.Background()); err != ErrKeysUnsupported {
		t.Fatalf("err = %v", err)
	}
}
