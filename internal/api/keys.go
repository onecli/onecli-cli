package api

import (
	"context"
	"net/http"
)

// Key is one of the person's own API keys. Never the key itself.
type Key struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	CreatedVia  string   `json:"createdVia"`
	CreatedAt   string   `json:"createdAt"`
	ExpiresAt   *string  `json:"expiresAt"`
	LastUsedAt  *string  `json:"lastUsedAt"`
}

// Keys lists the person's own live keys.
func (c *Client) Keys(ctx context.Context) ([]Key, error) {
	return listAll[Key](ctx, c, "/v2/keys", nil)
}

// Key reads one of the person's keys, never the key itself.
func (c *Client) Key(ctx context.Context, id string) (Key, error) {
	var k Key
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/keys/" + esc(id)}, &k)
	return k, err
}

// RevokeKey turns one of the person's keys off for good.
func (c *Client) RevokeKey(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/keys/" + esc(id)}, nil)
}

// RevokeOwnKey turns off the key the client calls with, when onecli login
// made it: 409 for any other key, which may be in use somewhere else.
func (c *Client) RevokeOwnKey(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/me/key"}, nil)
}
