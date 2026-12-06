package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
)

// The /v2 owner routes: what a person reaches with an API key. No type here
// has a field for a secret value: an item's value is sent once, on create,
// and never read back (the API has no answer that carries it).

// Vault is a vault the person can use.
type Vault struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Slug        *string `json:"slug"`
	Personal    bool    `json:"personal"`
	ItemCount   int     `json:"itemCount"`
	AgentCount  int     `json:"agentCount"`
	MemberCount int     `json:"memberCount"`
	CreatedAt   string  `json:"createdAt"`
	LastUsedAt  *string `json:"lastUsedAt"`
}

// AgentCreator says who made an agent, when known.
type AgentCreator struct {
	Via     string  `json:"via"`
	Person  *string `json:"person"`
	KeyName *string `json:"keyName"`
}

// AgentVault is the vault an agent is on.
type AgentVault struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Personal bool   `json:"personal"`
}

// Agent is an agent on a vault the person can use. Never its credential.
type Agent struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	VaultID    string        `json:"vaultId"`
	Vault      *AgentVault   `json:"vault"`
	Runtime    *string       `json:"runtime"`
	Provider   *string       `json:"provider"`
	Kind       *string       `json:"kind"`
	Status     string        `json:"status"`
	CreatedAt  string        `json:"createdAt"`
	ExpiresAt  *string       `json:"expiresAt"`
	LastSeenAt *string       `json:"lastSeenAt"`
	CreatedBy  *AgentCreator `json:"createdBy"`
}

// ConnectToken is one live one-use connect token, never its value.
type ConnectToken struct {
	ID        string  `json:"id"`
	VaultID   string  `json:"vaultId"`
	Name      *string `json:"name"`
	Provider  *string `json:"provider"`
	CreatedAt string  `json:"createdAt"`
	ExpiresAt string  `json:"expiresAt"`
}

// CreatedConnectToken is a new token with its value, returned once.
type CreatedConnectToken struct {
	ConnectToken
	Token string `json:"connectToken"`
}

// NewConnectToken is what a new connect token is made with.
type NewConnectToken struct {
	ExpiresInMinutes int    `json:"expiresInMinutes"`
	Name             string `json:"name,omitempty"`
	Provider         string `json:"provider,omitempty"`
}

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

// PermissionSummary is what agents may do with an item, in counts.
type PermissionSummary struct {
	Item  *string `json:"item"`
	Allow int     `json:"allow"`
	Ask   int     `json:"ask"`
	Never int     `json:"never"`
}

// ItemAuthor names who added a key.
type ItemAuthor struct {
	Name string `json:"name"`
}

// Item is an app or a key in a vault. Never its value, nor anything made
// from it: SentAs shows the value as dots.
type Item struct {
	ID                string             `json:"id"`
	VaultID           string             `json:"vaultId"`
	Kind              string             `json:"kind"`
	Name              string             `json:"name"`
	Service           *string            `json:"service"`
	Hosts             []string           `json:"hosts"`
	State             string             `json:"state"`
	PermissionSummary *PermissionSummary `json:"permissionSummary"`
	AllowPlainHTTP    bool               `json:"allowPlainHttp"`
	Enabled           bool               `json:"enabled"`
	Version           int                `json:"version"`
	CreatedAt         string             `json:"createdAt"`
	RotatedAt         string             `json:"rotatedAt"`
	LastUsedAt        *string            `json:"lastUsedAt"`
	// SentAs and AddedBy come with one item (GET /v2/items/{id}) only.
	SentAs  *string     `json:"sentAs,omitempty"`
	AddedBy *ItemAuthor `json:"addedBy,omitempty"`
}

// NewItem is a key to add to a vault. Value is the secret: it is sent in
// the request body once and must never be printed, logged or echoed.
// String and GoString hide it from any %v.
type NewItem struct {
	Kind        string     `json:"kind"`
	Name        string     `json:"name,omitempty"`
	Value       string     `json:"value"`
	HostPattern string     `json:"hostPattern,omitempty"`
	PathPattern string     `json:"pathPattern,omitempty"`
	Injection   *Injection `json:"injectionConfig,omitempty"`
	Provider    string     `json:"provider,omitempty"`
}

// Injection is how the gateway puts an API key into a call: in a header
// (with ValueFormat around it), a URL parameter, or the URL path. One of
// HeaderName, ParamName and PathTemplate is set.
type Injection struct {
	HeaderName   string `json:"headerName,omitempty"`
	ValueFormat  string `json:"valueFormat,omitempty"`
	ParamName    string `json:"paramName,omitempty"`
	PathTemplate string `json:"pathTemplate,omitempty"`
}

// Hidden stands for a secret value wherever one would be shown.
const Hidden = "[hidden]"

// Redacted is the item as it may be shown: the value replaced by Hidden.
func (n NewItem) Redacted() NewItem {
	n.Value = Hidden
	return n
}

// String hides the value from %v and %s.
func (n NewItem) String() string { return fmt.Sprintf("%+v", newItemShown(n.Redacted())) }

// GoString hides the value from %#v.
func (n NewItem) GoString() string { return n.String() }

// newItemShown is NewItem without its methods, to print a redacted copy.
type newItemShown NewItem

// ItemChange is one change to an item: a new name or a new vault.
type ItemChange struct {
	Name    string `json:"name,omitempty"`
	VaultID string `json:"vaultId,omitempty"`
}

// Me is the signed-in person, and their organizations.
type Me struct {
	User          MeUser           `json:"user"`
	Organizations []MeOrganization `json:"organizations"`
	ActiveOrgID   *string          `json:"activeOrganizationId"`
}

// MeUser is the person.
type MeUser struct {
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
}

// MeOrganization is one organization the person is a member of.
type MeOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Role string `json:"role"`
}

// ErrKeysUnsupported means the server has no /v2/keys: it runs a OneCLI
// older than 3.0.
var ErrKeysUnsupported = errors.New("this server has no /v2/keys: it runs a OneCLI older than 3.0")

// maxPages bounds a listing, so a server that keeps answering with a
// cursor cannot keep the CLI looping.
const maxPages = 100

// listAll reads every page of a /v2 list.
func listAll[T any](ctx context.Context, c *Client, path string, query url.Values) ([]T, error) {
	rows := []T{}
	q := url.Values{}
	maps.Copy(q, query)
	q.Set("limit", "100")
	seen := map[string]bool{}
	for range maxPages {
		var page struct {
			Data       []T     `json:"data"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := c.do(ctx, request{method: http.MethodGet, path: path + "?" + q.Encode()}, &page); err != nil {
			return nil, err
		}
		rows = append(rows, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return rows, nil
		}
		cursor := *page.NextCursor
		if seen[cursor] {
			return nil, errors.New("the server sent the same page cursor twice")
		}
		seen[cursor] = true
		q.Set("cursor", cursor)
	}
	return nil, fmt.Errorf("more than %d pages: narrow the list", maxPages)
}

func esc(id string) string { return url.PathEscape(id) }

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

// DeleteVault deletes a vault with its items, and disconnects its agents.
func (c *Client) DeleteVault(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/vaults/" + esc(id)}, nil)
}

// Items lists a vault's items.
func (c *Client) Items(ctx context.Context, vaultID string) ([]Item, error) {
	return listAll[Item](ctx, c, "/v2/vaults/"+esc(vaultID)+"/items", nil)
}

// Item reads one item, never its value.
func (c *Client) Item(ctx context.Context, id string) (Item, error) {
	var it Item
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/items/" + esc(id)}, &it)
	return it, err
}

// AddItem adds a key to a vault. The answer never carries the value. A
// retry after a network error adds it once.
func (c *Client) AddItem(ctx context.Context, vaultID string, in NewItem) (Item, error) {
	var it Item
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/items",
		body: in, idempotent: true}, &it)
	return it, err
}

// ChangeItem renames an item or moves a key to another vault.
func (c *Client) ChangeItem(ctx context.Context, id string, change ItemChange) (Item, error) {
	var it Item
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/items/" + esc(id), body: change}, &it)
	return it, err
}

// DeleteItem deletes an item. It can be restored for 30 days.
func (c *Client) DeleteItem(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/items/" + esc(id)}, nil)
}

// Agents lists agents. query filters: vault, createdBy=me.
func (c *Client) Agents(ctx context.Context, query url.Values) ([]Agent, error) {
	return listAll[Agent](ctx, c, "/v2/agents", query)
}

// Agent reads one agent.
func (c *Client) Agent(ctx context.Context, id string) (Agent, error) {
	var a Agent
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/agents/" + esc(id)}, &a)
	return a, err
}

// RenameAgent gives an agent a new name.
func (c *Client) RenameAgent(ctx context.Context, id, name string) (Agent, error) {
	var a Agent
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/agents/" + esc(id),
		body: map[string]string{"name": name}}, &a)
	return a, err
}

// DisconnectAgent disconnects an agent: its credential stops working.
func (c *Client) DisconnectAgent(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/agents/" + esc(id)}, nil)
}

// ConnectTokens lists a vault's live one-use connect tokens.
func (c *Client) ConnectTokens(ctx context.Context, vaultID string) ([]ConnectToken, error) {
	return listAll[ConnectToken](ctx, c, "/v2/vaults/"+esc(vaultID)+"/connect-tokens", nil)
}

// CreateConnectToken makes a short-lived, one-use token. Its value comes
// back once, in this answer.
func (c *Client) CreateConnectToken(ctx context.Context, vaultID string, in NewConnectToken) (CreatedConnectToken, error) {
	var t CreatedConnectToken
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/vaults/" + esc(vaultID) + "/connect-tokens", body: in}, &t)
	return t, err
}

// RevokeConnectToken turns a one-use connect token off.
func (c *Client) RevokeConnectToken(ctx context.Context, vaultID, id string) error {
	return c.do(ctx, request{method: http.MethodDelete,
		path: "/v2/vaults/" + esc(vaultID) + "/connect-tokens/" + esc(id)}, nil)
}

// Keys lists the person's own live keys.
func (c *Client) Keys(ctx context.Context) ([]Key, error) {
	keys, err := listAll[Key](ctx, c, "/v2/keys", nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil, ErrKeysUnsupported
	}
	return keys, err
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

// WhoAmI reads the person the key belongs to: /v2/me, or /v1/user on a
// server that has no /v2/me yet.
func (c *Client) WhoAmI(ctx context.Context) (Me, error) {
	var me Me
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/me"}, &me)
	if !IsStatus(err, http.StatusNotFound) {
		return me, err
	}
	var user struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/user"}, &user); err != nil {
		return Me{}, err
	}
	me = Me{User: MeUser{ID: user.ID, Email: user.Email}}
	if user.Name != "" {
		me.User.Name = &user.Name
	}
	return me, nil
}
