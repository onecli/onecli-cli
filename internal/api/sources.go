package api

import "context"

// Source is a password manager paired with a vault (Bitwarden,
// 1Password). It is never one of "all" the vault's services. An agent
// session reads from one it can list only when it was given it by its
// id.
type Source struct {
	ID string `json:"id"`
	// Provider is the password manager, for example bitwarden.
	Provider string `json:"provider"`
	// Name is the name the password manager gave, when it gave one.
	Name   *string `json:"name"`
	Status string  `json:"status"`
	// SessionsCanList says a session can be given this source by its id
	// (Bitwarden). Where it is false (1Password) a key that points at the
	// password manager works for every session that has the key, and the
	// API refuses a session that lists it. Nil is an API that did not
	// say: then nothing is known, and nothing is claimed or refused here.
	SessionsCanList *bool   `json:"sessionsCanList"`
	LastConnectedAt *string `json:"lastConnectedAt"`
	CreatedAt       string  `json:"createdAt"`
}

// Sources lists the password managers paired with a vault.
func (c *Client) Sources(ctx context.Context, vaultID string) ([]Source, error) {
	return listAll[Source](ctx, c, "/v2/vaults/"+esc(vaultID)+"/sources", nil)
}
