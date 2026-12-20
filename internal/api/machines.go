package api

import (
	"context"
	"net/http"
)

// MachineAuthor says what made a machine, by name only.
type MachineAuthor struct {
	Person  *string `json:"person"`
	KeyName *string `json:"keyName"`
	// Left says the person has left the organization. The machine works
	// on: it stands on its own.
	Left bool `json:"left"`
}

// Machine is a machine: one vault's, for a CI job or a server.
// It starts agent sessions with its auth keys, and holds no secret of its
// own. CanChange says whether the caller may rename, pause and delete it.
type Machine struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Description      *string        `json:"description"`
	VaultID          string         `json:"vaultId"`
	Paused           bool           `json:"paused"`
	CanChange        bool           `json:"canChange"`
	CreatedAt        string         `json:"createdAt"`
	LastUsedAt       *string        `json:"lastUsedAt"`
	AuthKeyCount     int            `json:"authKeyCount"`
	LiveSessionCount int            `json:"liveSessionCount"`
	CreatedBy        *MachineAuthor `json:"createdBy"`
}

// AuthKey is one auth key of a machine. Never the key itself.
type AuthKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	// ExpiresAt is nil for a key with no end: it stops by itself after
	// 90 days unused.
	ExpiresAt  *string `json:"expiresAt"`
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

// NewMachine is what a machine is made with.
type NewMachine struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// MachineChange is one change to a machine. A nil field is left
// as it is: Paused false turns a paused machine on, and Description ""
// clears the description.
type MachineChange struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Paused      *bool   `json:"paused,omitempty"`
}

// NewAuthKey is what an auth key is made with. It has no end: it stops
// by itself after 90 days unused.
type NewAuthKey struct {
	Name string `json:"name"`
}

// The kinds of identity a key calls as (SelfIdentity.Kind).
const (
	SelfKindMachine = "machine"
	SelfKindDevice  = "device"
)

// Self is what a machine's auth key or a device key learns about itself:
// GET /v2/identity.
type Self struct {
	Identity     SelfIdentity     `json:"identity"`
	Organization SelfOrganization `json:"organization"`
	Key          SelfKey          `json:"key"`
}

// SelfIdentity is the identity that calls: a machine (VaultID is its
// vault) or a device (VaultID is nil).
type SelfIdentity struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	VaultID *string `json:"vaultId"`
}

// SelfOrganization is the organization of the identity that calls.
type SelfOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// SelfKey is the key that called. Never the key itself.
type SelfKey struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ExpiresAt *string `json:"expiresAt"`
}

// Machines lists the machines of a vault.
func (c *Client) Machines(ctx context.Context, vaultID string) ([]Machine, error) {
	return listAll[Machine](ctx, c, "/v2/vaults/"+esc(vaultID)+"/machines", nil)
}

// Machine reads one machine.
func (c *Client) Machine(ctx context.Context, id string) (Machine, error) {
	var m Machine
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/machines/" + esc(id)}, &m)
	return m, err
}

// CreateMachine makes a machine of a vault. A retry after a
// network error makes it once.
func (c *Client) CreateMachine(ctx context.Context, vaultID string, in NewMachine) (Machine, error) {
	var m Machine
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/machines",
		body: in, idempotent: true}, &m)
	return m, err
}

// ChangeMachine renames, describes, pauses or turns on a machine.
func (c *Client) ChangeMachine(ctx context.Context, id string, change MachineChange) (Machine, error) {
	var m Machine
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/machines/" + esc(id), body: change}, &m)
	return m, err
}

// DeleteMachine removes a machine: its auth keys are revoked and
// its agent sessions end.
func (c *Client) DeleteMachine(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/machines/" + esc(id)}, nil)
}

// AuthKeys lists a machine's auth keys that were not revoked.
func (c *Client) AuthKeys(ctx context.Context, machineID string) ([]AuthKey, error) {
	return listAll[AuthKey](ctx, c, "/v2/machines/"+esc(machineID)+"/auth-keys", nil)
}

// CreateAuthKey makes an auth key for a machine. The key comes
// back once, in this answer, so the call is never sent twice and carries
// no Idempotency-Key: the server keeps no copy of an answer with a key.
func (c *Client) CreateAuthKey(ctx context.Context, machineID string, in NewAuthKey) (CreatedAuthKey, error) {
	var k CreatedAuthKey
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/machines/" + esc(machineID) + "/auth-keys", body: in}, &k)
	return k, err
}

// RevokeAuthKey turns an auth key off for good. The agent sessions it
// started go on, unless endSessions is set.
func (c *Client) RevokeAuthKey(ctx context.Context, machineID, keyID string, endSessions bool) error {
	return c.do(ctx, request{method: http.MethodDelete, path: RevokeAuthKeyPath(machineID, keyID, endSessions)}, nil)
}

// RevokeAuthKeyPath is the path RevokeAuthKey calls.
func RevokeAuthKeyPath(machineID, keyID string, endSessions bool) string {
	path := "/v2/machines/" + esc(machineID) + "/auth-keys/" + esc(keyID)
	if endSessions {
		path += "?endSessions=true"
	}
	return path
}

// Self reads the identity of the key the client calls with: a machine's
// auth key, or a device key.
func (c *Client) Self(ctx context.Context) (Self, error) {
	var s Self
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/identity"}, &s)
	return s, err
}
