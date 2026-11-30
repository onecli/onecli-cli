package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// ManagedVault is a vault available to the managing person.
type ManagedVault struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Slug       *string `json:"slug"`
	Personal   bool    `json:"personal"`
	ItemCount  int     `json:"itemCount"`
	AgentCount int     `json:"agentCount"`
	CreatedAt  string  `json:"createdAt"`
	LastUsedAt *string `json:"lastUsedAt"`
}

// ManagedAgentCreator describes who made an agent, when known.
type ManagedAgentCreator struct {
	Via     string  `json:"via"`
	Person  *string `json:"person"`
	KeyName *string `json:"keyName"`
}

// ManagedAgent is an agent visible to the managing person.
type ManagedAgent struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	VaultID    string               `json:"vaultId"`
	Runtime    *string              `json:"runtime"`
	Provider   *string              `json:"provider"`
	Status     string               `json:"status"`
	CreatedAt  string               `json:"createdAt"`
	ExpiresAt  *string              `json:"expiresAt"`
	LastSeenAt *string              `json:"lastSeenAt"`
	CreatedBy  *ManagedAgentCreator `json:"createdBy"`
}

// ManagedConnectToken is one live one-use connect token, never its value.
type ManagedConnectToken struct {
	ID        string  `json:"id"`
	VaultID   string  `json:"vaultId"`
	Name      *string `json:"name"`
	Provider  *string `json:"provider"`
	CreatedAt string  `json:"createdAt"`
	ExpiresAt string  `json:"expiresAt"`
}

// CreatedConnectToken includes a token's value, returned once.
type CreatedConnectToken struct {
	ManagedConnectToken
	ConnectToken string `json:"connectToken"`
}

// listManaged reads every page and rejects repeated cursors.
func listManaged[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	rows := []T{}
	if query == nil {
		query = url.Values{}
	}
	query.Set("limit", "100")
	seen := map[string]bool{}
	for {
		var page struct {
			Data       []T     `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		rows = append(rows, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return rows, nil
		}
		cursor := *page.NextCursor
		if seen[cursor] {
			return nil, fmt.Errorf("listing management resources: repeated pagination cursor")
		}
		seen[cursor] = true
		query.Set("cursor", cursor)
	}
}

// ListManagedVaults reads every vault page.
func (c *Client) ListManagedVaults(ctx context.Context) ([]ManagedVault, error) {
	return listManaged[ManagedVault](ctx, c, "/v2/vaults", nil)
}

// ListManagedAgents reads every agent page with the requested filters.
func (c *Client) ListManagedAgents(ctx context.Context, query url.Values) ([]ManagedAgent, error) {
	return listManaged[ManagedAgent](ctx, c, "/v2/agents", query)
}

// ListConnectTokens reads every live one-use token page for a vault.
func (c *Client) ListConnectTokens(ctx context.Context, vault string) ([]ManagedConnectToken, error) {
	return listManaged[ManagedConnectToken](ctx, c, "/v2/vaults/"+url.PathEscape(vault)+"/connect-tokens", nil)
}

// CreateConnectToken makes a short-lived, one-use token. Its value is shown once.
func (c *Client) CreateConnectToken(ctx context.Context, vault string, body any) (CreatedConnectToken, error) {
	var res CreatedConnectToken
	err := c.do(ctx, http.MethodPost, "/v2/vaults/"+url.PathEscape(vault)+"/connect-tokens", body, &res)
	return res, err
}

// DeleteManaged removes one management resource.
func (c *Client) DeleteManaged(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
