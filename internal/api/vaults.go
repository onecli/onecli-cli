package api

import (
	"context"
	"net/http"
	"strconv"
)

// The /v2 owner routes: what a person reaches with an API key. No type here
// has a field for a secret value: a key's value is sent once, on create,
// and never read back (the API has no answer that carries it).

// Vault is a vault the person can use.
type Vault struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Slug         *string `json:"slug"`
	ServiceCount int     `json:"serviceCount"`
	SessionCount int     `json:"sessionCount"`
	MemberCount  int     `json:"memberCount"`
	CreatedAt    string  `json:"createdAt"`
	LastUsedAt   *string `json:"lastUsedAt"`
	// CanManage says whether the caller may rename, delete and share the
	// vault. false: they can use it and its services.
	CanManage bool `json:"canManage"`
	// McpURL is the vault's own MCP address: a chat app that connects
	// there is for this vault and no other. An older API sends none.
	McpURL string `json:"mcpUrl"`
}

// Vaults lists every vault the person can use.
func (c *Client) Vaults(ctx context.Context) ([]Vault, error) {
	return listAll[Vault](ctx, c, "/v2/vaults", nil)
}

// FirstVaults reads one page of at most n vaults: enough to tell whether
// the key can use none, one or several.
func (c *Client) FirstVaults(ctx context.Context, n int) ([]Vault, error) {
	var page struct {
		Data []Vault `json:"data"`
	}
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/vaults?limit=" + strconv.Itoa(n)}, &page)
	return page.Data, err
}

// Vault reads one vault.
func (c *Client) Vault(ctx context.Context, id string) (Vault, error) {
	var v Vault
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/vaults/" + esc(id)}, &v)
	return v, err
}

// CreateVault makes a vault. A retry after a network error makes it once.
func (c *Client) CreateVault(ctx context.Context, name string) (Vault, error) {
	var v Vault
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults",
		body: map[string]string{"name": name}, idempotent: true}, &v)
	return v, err
}

// RenameVault gives a vault a new name.
func (c *Client) RenameVault(ctx context.Context, id, name string) (Vault, error) {
	var v Vault
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/vaults/" + esc(id),
		body: map[string]string{"name": name}}, &v)
	return v, err
}

// DeleteVault deletes a vault with its services, and ends its agent
// sessions.
func (c *Client) DeleteVault(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/vaults/" + esc(id)}, nil)
}
