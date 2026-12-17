package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// sourceSearchTimeout is how long a search of a source may take: Bitwarden
// answers only once its person approves on their computer.
const sourceSearchTimeout = 5 * time.Minute

// Source is a password manager connected to a vault (1Password,
// Bitwarden). A key of that vault can read its value from it: the key
// holds a reference, never the value.
type Source struct {
	ID string `json:"id"`
	// Provider is the password manager: onepassword or bitwarden.
	Provider string `json:"provider"`
	// Name is the name the password manager gave, when it gave one.
	Name         *string            `json:"name"`
	Status       string             `json:"status"`
	Capabilities SourceCapabilities `json:"capabilities"`
	// UsedBy is how many keys of the vault read their value from it.
	UsedBy          int     `json:"usedBy"`
	LastConnectedAt *string `json:"lastConnectedAt"`
	CreatedAt       string  `json:"createdAt"`
}

// SourceCapabilities says how an item of a source is found: by browsing
// it (1Password), or by searching it for a website (Bitwarden).
type SourceCapabilities struct {
	Browse bool `json:"browse"`
	Search bool `json:"search"`
}

// SourceEntry is a folder, an item or a field of a source: names only,
// never a value. Ref is set on a field: the reference a key can hold.
type SourceEntry struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"`
	Name   string  `json:"name"`
	Detail *string `json:"detail"`
	Ref    *string `json:"ref"`
}

// NewSource connects a password manager to a vault. The token or the
// pairing code is a secret: sent in the body once, never printed. String
// and GoString hide it from any %v.
type NewSource struct {
	Provider            string `json:"provider"`
	ServiceAccountToken string `json:"serviceAccountToken,omitempty"`
	PairingCode         string `json:"pairingCode,omitempty"`
}

// Redacted is the request as it may be shown: the secret replaced by Hidden.
func (n NewSource) Redacted() NewSource {
	if n.ServiceAccountToken != "" {
		n.ServiceAccountToken = Hidden
	}
	if n.PairingCode != "" {
		n.PairingCode = Hidden
	}
	return n
}

// String hides the secret from %v and %s.
func (n NewSource) String() string { return fmt.Sprintf("%+v", newSourceShown(n.Redacted())) }

// GoString hides the secret from %#v.
func (n NewSource) GoString() string { return n.String() }

type newSourceShown NewSource

// Sources lists the password managers connected to a vault.
func (c *Client) Sources(ctx context.Context, vaultID string) ([]Source, error) {
	return listAll[Source](ctx, c, "/v2/vaults/"+esc(vaultID)+"/sources", nil)
}

// ConnectSource connects a password manager to a vault, or replaces the
// vault's connection to it. Never retried: the secret is sent once.
func (c *Client) ConnectSource(ctx context.Context, vaultID string, in NewSource) (Source, error) {
	var src Source
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/sources", body: in}, &src)
	return src, err
}

// DisconnectSource disconnects a password manager from its vault.
func (c *Client) DisconnectSource(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/sources/" + esc(id)}, nil)
}

// SourceEntries searches a source: for a website, in a source that is
// searched (Bitwarden). Names only, never a value. It waits for the
// person to approve, longer than the client's own timeout.
func (c *Client) SourceEntries(ctx context.Context, id, search string) ([]SourceEntry, error) {
	var page struct {
		Data []SourceEntry `json:"data"`
	}
	q := url.Values{"search": {search}}
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/sources/" + esc(id) + "/entries?" + q.Encode(), timeout: sourceSearchTimeout}, &page)
	return page.Data, err
}
