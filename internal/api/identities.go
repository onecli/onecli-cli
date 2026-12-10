package api

import (
	"context"
	"net/http"
	"net/url"
)

// The two kinds of identity: one a vault owns (a CI job, a server), and a
// person's computer, which onecli login makes.
const (
	IdentityKindVault    = "vault"
	IdentityKindComputer = "computer"
)

// IdentityOwner is the person a computer belongs to.
type IdentityOwner struct {
	ID    string  `json:"id"`
	Name  *string `json:"name"`
	Email string  `json:"email"`
}

// IdentityAuthor says what made an identity, by name only.
type IdentityAuthor struct {
	Person  *string `json:"person"`
	KeyName *string `json:"keyName"`
}

// Identity is what starts agent sessions: it holds auth keys, and no
// secret of its own. A vault's identity has VaultID and no Owner; a
// computer has Owner and no VaultID. CanChange says whether the caller
// may rename, pause and delete it.
type Identity struct {
	ID               string          `json:"id"`
	Kind             string          `json:"kind"`
	Name             string          `json:"name"`
	Description      *string         `json:"description"`
	VaultID          *string         `json:"vaultId"`
	Owner            *IdentityOwner  `json:"owner"`
	Paused           bool            `json:"paused"`
	CanChange        bool            `json:"canChange"`
	CreatedAt        string          `json:"createdAt"`
	LastUsedAt       *string         `json:"lastUsedAt"`
	AuthKeyCount     int             `json:"authKeyCount"`
	LiveSessionCount int             `json:"liveSessionCount"`
	CreatedBy        *IdentityAuthor `json:"createdBy"`
}

// AuthKey is one auth key of an identity. Never the key itself.
type AuthKey struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"createdAt"`
	ExpiresAt  string  `json:"expiresAt"`
	LastUsedAt *string `json:"lastUsedAt"`
}

// CreatedAuthKey is a new auth key with the key itself, returned once.
// String and GoString hide it from any %v.
type CreatedAuthKey struct {
	AuthKey
	Key string `json:"key"`
}

// String hides the key from %v and %s.
func (k CreatedAuthKey) String() string { return "auth key{" + k.ID + " key:" + Hidden + "}" }

// GoString hides the key from %#v.
func (k CreatedAuthKey) GoString() string { return k.String() }

// NewIdentity is what a vault's identity is made with.
type NewIdentity struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// IdentityChange is one change to an identity. A nil field is left as it
// is: Paused false turns a paused identity on, and Description "" clears
// the description.
type IdentityChange struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Paused      *bool   `json:"paused,omitempty"`
}

// NewAuthKey is what an auth key is made with. ExpiresInDays 0 leaves the
// end to the server (90 days).
type NewAuthKey struct {
	Name          string `json:"name"`
	ExpiresInDays int    `json:"expiresInDays,omitempty"`
}

// Self is what an auth key learns about itself.
type Self struct {
	Identity     Identity         `json:"identity"`
	Organization SelfOrganization `json:"organization"`
	AuthKey      SelfAuthKey      `json:"authKey"`
}

// SelfOrganization is the organization of the identity that calls.
type SelfOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// SelfAuthKey is the auth key that called. Never the key itself.
type SelfAuthKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ExpiresAt string `json:"expiresAt"`
}

// Identities lists the identities of a vault: its own (kind
// IdentityKindVault), or the computers of the people who can use it
// (IdentityKindComputer), which are read only there.
func (c *Client) Identities(ctx context.Context, vaultID, kind string) ([]Identity, error) {
	return listAll[Identity](ctx, c, "/v2/vaults/"+esc(vaultID)+"/identities", url.Values{"kind": {kind}})
}

// Computers lists the caller's own computers in this organization.
func (c *Client) Computers(ctx context.Context) ([]Identity, error) {
	return listAll[Identity](ctx, c, "/v2/computers", nil)
}

// Identity reads one identity.
func (c *Client) Identity(ctx context.Context, id string) (Identity, error) {
	var i Identity
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/identities/" + esc(id)}, &i)
	return i, err
}

// CreateIdentity makes an identity of a vault. A retry after a network
// error makes it once.
func (c *Client) CreateIdentity(ctx context.Context, vaultID string, in NewIdentity) (Identity, error) {
	var i Identity
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/identities",
		body: in, idempotent: true}, &i)
	return i, err
}

// ChangeIdentity renames, describes, pauses or turns on an identity.
func (c *Client) ChangeIdentity(ctx context.Context, id string, change IdentityChange) (Identity, error) {
	var i Identity
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/identities/" + esc(id), body: change}, &i)
	return i, err
}

// DeleteIdentity removes an identity: its auth keys are revoked and its
// agent sessions end.
func (c *Client) DeleteIdentity(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/identities/" + esc(id)}, nil)
}

// AuthKeys lists an identity's auth keys that were not revoked.
func (c *Client) AuthKeys(ctx context.Context, identityID string) ([]AuthKey, error) {
	return listAll[AuthKey](ctx, c, "/v2/identities/"+esc(identityID)+"/auth-keys", nil)
}

// CreateAuthKey makes an auth key for a vault's identity. The key comes
// back once, in this answer, so the call is never sent twice and carries
// no Idempotency-Key: the server keeps no copy of an answer with a key.
func (c *Client) CreateAuthKey(ctx context.Context, identityID string, in NewAuthKey) (CreatedAuthKey, error) {
	var k CreatedAuthKey
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/identities/" + esc(identityID) + "/auth-keys", body: in}, &k)
	return k, err
}

// RevokeAuthKey turns an auth key off for good. The agent sessions it
// started go on, unless endSessions is set.
func (c *Client) RevokeAuthKey(ctx context.Context, identityID, keyID string, endSessions bool) error {
	return c.do(ctx, request{method: http.MethodDelete, path: RevokeAuthKeyPath(identityID, keyID, endSessions)}, nil)
}

// RevokeAuthKeyPath is the path RevokeAuthKey calls.
func RevokeAuthKeyPath(identityID, keyID string, endSessions bool) string {
	path := "/v2/identities/" + esc(identityID) + "/auth-keys/" + esc(keyID)
	if endSessions {
		path += "?endSessions=true"
	}
	return path
}

// Self reads the identity of the auth key the client calls with.
func (c *Client) Self(ctx context.Context) (Self, error) {
	var s Self
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/identity"}, &s)
	return s, err
}

// RevokeOwnAuthKey turns off the auth key the client calls with, when it
// is a computer's, which only onecli login makes: 409 for a vault's
// identity's key, which may be in use somewhere else. Its agent sessions
// go on.
func (c *Client) RevokeOwnAuthKey(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/identity/auth-key"}, nil)
}
