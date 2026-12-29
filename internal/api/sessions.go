package api

import (
	"context"
	"net/http"
	"net/url"
)

// Gateway is where an agent session reaches the gateway.
type Gateway struct {
	Address string `json:"address"`
	Scheme  string `json:"scheme"`
}

// SessionStarter says what started an agent session, when known. Via is
// "dashboard", "key" (a person's API key), "request", "identity" or "mcp"
// (a person connected a chat app over MCP). Identity is set only for
// "identity": Person is then the device's person, and nil for a machine.
// McpApp is set only for "mcp": Person is then who connected the app.
type SessionStarter struct {
	Via      string           `json:"via"`
	Person   *string          `json:"person"`
	KeyName  *string          `json:"keyName"`
	Identity *StarterIdentity `json:"identity"`
	McpApp   *StarterMcpApp   `json:"mcpApp"`
}

// StarterMcpApp is the chat app a person connected over MCP. For an app
// OneCLI does not know (ID "other"), Name is the host of its client id.
type StarterMcpApp struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// StarterIdentity is the identity that started an agent session. Paused
// says its sessions reach nothing until it is turned on. Deleted says it
// is gone: its sessions ended with it, and its name is kept for the list.
type StarterIdentity struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Paused  bool   `json:"paused"`
	Deleted bool   `json:"deleted"`
}

// SessionVault is the vault an agent session is on.
type SessionVault struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SessionService is one service an agent session can use.
type SessionService struct {
	ID   string  `json:"id"`
	Kind string  `json:"kind"`
	Name string  `json:"name"`
	App  *string `json:"app"`
}

// AgentSession is an agent session on a vault the person can use. Never
// its token. A list may leave Services out and give ServiceCount only.
type AgentSession struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	VaultID      string           `json:"vaultId"`
	Vault        *SessionVault    `json:"vault"`
	Kind         *string          `json:"kind"`
	Provider     *string          `json:"provider"`
	Runtime      *string          `json:"runtime"`
	Status       string           `json:"status"`
	StartedBy    *SessionStarter  `json:"startedBy"`
	Services     []SessionService `json:"services"`
	ServiceCount int              `json:"serviceCount"`
	CreatedAt    string           `json:"createdAt"`
	ExpiresAt    *string          `json:"expiresAt"`
	EndedAt      *string          `json:"endedAt"`
	LastUsedAt   *string          `json:"lastUsedAt"`
}

// StartedSession is a new agent session with its token, returned once,
// and where it reaches the gateway. String and GoString hide the token
// from any %v.
type StartedSession struct {
	AgentSession
	Token   string  `json:"token"`
	Gateway Gateway `json:"gateway"`
}

// String hides the token from %v and %s.
func (s StartedSession) String() string { return "session{" + s.ID + " token:" + Hidden + "}" }

// GoString hides the token from %#v.
func (s StartedSession) GoString() string { return s.String() }

// AllServices is the word that gives a new session every service its
// vault has at that moment.
const AllServices = "all"

// NewSession is what an agent session is started with. Services is
// AllServices or a list of service ids. At most one of ExpiresIn (seconds),
// ExpiresAt and NoExpiry is set; with none the server gives it one hour.
type NewSession struct {
	VaultID  string `json:"vaultId"`
	Services any    `json:"services"`
	// SourceIDs are the paired secret managers the session may read
	// from. "all" services never includes one.
	SourceIDs []string `json:"sourceIds,omitempty"`
	Name      string   `json:"name,omitempty"`
	ExpiresIn int      `json:"expiresIn,omitempty"`
	ExpiresAt string   `json:"expiresAt,omitempty"`
	NoExpiry  bool     `json:"noExpiry,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Provider  string   `json:"provider,omitempty"`
	Runtime   string   `json:"runtime,omitempty"`
}

// SessionChange is one change to a live agent session: a new name, or a
// new end (the same three ways as NewSession).
type SessionChange struct {
	Name      string `json:"name,omitempty"`
	ExpiresIn int    `json:"expiresIn,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	NoExpiry  bool   `json:"noExpiry,omitempty"`
}

// Sessions lists agent sessions. query filters: vault, status, service,
// identity.
func (c *Client) Sessions(ctx context.Context, query url.Values) ([]AgentSession, error) {
	return listAll[AgentSession](ctx, c, "/v2/agent-sessions", query)
}

// Session reads one agent session with its services.
func (c *Client) Session(ctx context.Context, id string) (AgentSession, error) {
	var s AgentSession
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/agent-sessions/" + esc(id)}, &s)
	return s, err
}

// StartSession starts an agent session. Its token comes back once, in
// this answer, so the call is never sent twice: after a network error the
// caller starts another.
func (c *Client) StartSession(ctx context.Context, in NewSession) (StartedSession, error) {
	var s StartedSession
	err := c.do(ctx, request{method: http.MethodPost, path: "/v2/agent-sessions", body: in}, &s)
	return s, err
}

// ChangeSession renames a live agent session or moves its end.
func (c *Client) ChangeSession(ctx context.Context, id string, change SessionChange) (AgentSession, error) {
	var s AgentSession
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/agent-sessions/" + esc(id), body: change}, &s)
	return s, err
}

// EndSession ends an agent session for good: its token stops working.
// Ending one that ended already is not an error.
func (c *Client) EndSession(ctx context.Context, id string) error {
	return c.do(ctx, request{method: http.MethodDelete, path: "/v2/agent-sessions/" + esc(id)}, nil)
}

// AddSessionService lets a session use one more service of its vault.
func (c *Client) AddSessionService(ctx context.Context, id, serviceID string) error {
	return c.do(ctx, request{method: http.MethodPut,
		path: "/v2/agent-sessions/" + esc(id) + "/services/" + esc(serviceID)}, nil)
}

// RemoveSessionService takes a service away from a session.
func (c *Client) RemoveSessionService(ctx context.Context, id, serviceID string) error {
	return c.do(ctx, request{method: http.MethodDelete,
		path: "/v2/agent-sessions/" + esc(id) + "/services/" + esc(serviceID)}, nil)
}
