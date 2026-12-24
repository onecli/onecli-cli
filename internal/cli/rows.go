package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// quote puts a name in quotes for a person to read. Names come from the
// server or from what someone typed: cleaned here, so no caller can print
// one raw to a terminal.
func quote(s string) string { return "\"" + output.Clean(s) + "\"" }

// The JSON the commands of a person's API key print: snake_case, like
// every command, and never a secret, but for the two that are printed
// once: the token of a session `sessions create` starts, and a new auth
// key from `identities create` and `identities keys create`.

// vaultOut is a vault as the vaults commands print it.
type vaultOut struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Slug         *string `json:"slug"`
	ServiceCount int     `json:"service_count"`
	SessionCount int     `json:"session_count"`
	MemberCount  int     `json:"member_count"`
	CreatedAt    string  `json:"created_at"`
	LastUsedAt   *string `json:"last_used_at"`
	CanManage    bool    `json:"can_manage"`
	// McpURL is the vault's own MCP address. An older API sends none.
	McpURL string `json:"mcp_url,omitempty"`
}

// sessionCanUse says how many services a session has.
func sessionCanUse(s sessionOut) string {
	n := s.ServiceCount
	if len(s.Services) > 0 {
		n = len(s.Services)
	}
	if n == 0 {
		return "no service"
	}
	return plural(n, "service")
}

func toVaultOut(v api.Vault) vaultOut {
	return vaultOut{ID: v.ID, Name: v.Name, Slug: v.Slug, ServiceCount: v.ServiceCount,
		SessionCount: v.SessionCount, MemberCount: v.MemberCount, CreatedAt: v.CreatedAt, LastUsedAt: v.LastUsedAt,
		CanManage: v.CanManage, McpURL: v.McpURL}
}

// sessionStarterOut says what started an agent session: a person (in the
// dashboard, with an API key, by answering a request, by connecting a chat
// app over MCP), or an identity. Person is then the device's person, and
// null for a machine.
type sessionStarterOut struct {
	Via      string              `json:"via"`
	Person   *string             `json:"person"`
	KeyName  *string             `json:"key_name"`
	Identity *starterIdentityOut `json:"identity"`
	McpApp   *starterMcpAppOut   `json:"mcp_app"`
	// By is the starter in a few words, for a table: the identity's name,
	// else the person, with the chat app they connected.
	By string `json:"by"`
}

// starterMcpAppOut is the chat app a person connected over MCP.
type starterMcpAppOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// starterIdentityOut is the identity that started an agent session.
type starterIdentityOut struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Paused  bool   `json:"paused"`
	Deleted bool   `json:"deleted"`
}

func toSessionStarterOut(by api.SessionStarter) *sessionStarterOut {
	out := &sessionStarterOut{Via: by.Via, Person: by.Person, KeyName: by.KeyName}
	switch {
	case by.McpApp != nil:
		out.McpApp = &starterMcpAppOut{ID: by.McpApp.ID, Name: by.McpApp.Name}
		out.By = by.McpApp.Name
		if by.Person != nil {
			out.By = *by.Person + " from " + by.McpApp.Name
		}
	case by.Identity != nil:
		i := by.Identity
		out.Identity = &starterIdentityOut{ID: i.ID, Name: i.Name, Kind: i.Kind, Paused: i.Paused, Deleted: i.Deleted}
		out.By = i.Name
		if i.Deleted {
			out.By += " (removed)"
		}
	case by.Person != nil:
		out.By = *by.Person
	}
	return out
}

// sessionServiceOut is one service an agent session can use.
type sessionServiceOut struct {
	ID   string  `json:"id"`
	Kind string  `json:"kind"`
	Name string  `json:"name"`
	App  *string `json:"app"`
}

// usableServiceOut is one service as `onecli services` prints it to the
// session that can use it: what it is for and what it allows, never a
// value.
type usableServiceOut struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Name          string   `json:"name"`
	App           *string  `json:"app"`
	Hosts         []string `json:"hosts"`
	Allows        []string `json:"allows"`
	NeedsApproval bool     `json:"needs_approval"`
	State         string   `json:"state"`
	Example       *string  `json:"example"`
}

func toUsableServiceOut(s sessionapi.Service) usableServiceOut {
	return usableServiceOut{ID: s.ID, Kind: s.Kind, Name: s.Name, App: s.App, Hosts: s.Hosts, Allows: s.Allows,
		NeedsApproval: s.NeedsApproval, State: s.State, Example: s.Example}
}

// sessionOut is an agent session as the sessions commands print it. It
// has no field for the token.
type sessionOut struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	VaultID      string              `json:"vault_id"`
	VaultName    *string             `json:"vault_name"`
	Kind         *string             `json:"kind"`
	Provider     *string             `json:"provider"`
	Runtime      *string             `json:"runtime"`
	Status       string              `json:"status"`
	StartedBy    *sessionStarterOut  `json:"started_by"`
	Services     []sessionServiceOut `json:"services"`
	ServiceCount int                 `json:"service_count"`
	CreatedAt    string              `json:"created_at"`
	ExpiresAt    *string             `json:"expires_at"`
	EndedAt      *string             `json:"ended_at"`
	LastUsedAt   *string             `json:"last_used_at"`
}

func toSessionServiceOut(sv api.SessionService) sessionServiceOut {
	return sessionServiceOut{ID: sv.ID, Kind: sv.Kind, Name: sv.Name, App: sv.App}
}

func toSessionOut(a api.AgentSession) sessionOut {
	row := sessionOut{ID: a.ID, Name: a.Name, VaultID: a.VaultID, Kind: a.Kind, Provider: a.Provider,
		Runtime: a.Runtime, Status: a.Status, Services: mapRows(a.Services, toSessionServiceOut),
		ServiceCount: a.ServiceCount, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, EndedAt: a.EndedAt,
		LastUsedAt: a.LastUsedAt}
	if a.StartedBy != nil {
		row.StartedBy = toSessionStarterOut(*a.StartedBy)
	}
	if a.Vault != nil {
		row.VaultName = &a.Vault.Name
	}
	return row
}

// startedSessionOut is a new agent session with its token, printed once.
type startedSessionOut struct {
	sessionOut
	Token   string `json:"token"`
	Gateway string `json:"gateway"`
	// API is the API that issued the token: the only one it is good at.
	API string `json:"api"`
}

// deletedOut is the answer to a delete or a revoke.
type deletedOut struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// permissionsOut is what agents may do with a service, in counts.
type permissionsOut struct {
	Service *string `json:"service"`
	Allow   int     `json:"allow"`
	Ask     int     `json:"ask"`
	Never   int     `json:"never"`
}

// serviceOut is a service in a vault. It has no field for a value: the
// API never sends one back, and sent_as shows it as dots.
type serviceOut struct {
	ID             string          `json:"id"`
	VaultID        string          `json:"vault_id"`
	Kind           string          `json:"kind"`
	Name           string          `json:"name"`
	App            *string         `json:"app"`
	Hosts          []string        `json:"hosts"`
	State          string          `json:"state"`
	Enabled        bool            `json:"enabled"`
	AllowPlainHTTP bool            `json:"allow_plain_http"`
	Permissions    *permissionsOut `json:"permissions"`
	Version        int             `json:"version"`
	CreatedAt      string          `json:"created_at"`
	RotatedAt      string          `json:"rotated_at"`
	LastUsedAt     *string         `json:"last_used_at"`
	SentAs         *string         `json:"sent_as,omitempty"`
	AddedBy        *string         `json:"added_by,omitempty"`
	// Source is the secret manager item the key reads its value from:
	// null for a value of its own, and for an app.
	Source *serviceSourceOut `json:"source"`
}

// serviceSourceOut is the item a key reads its value from: a reference,
// never the value.
type serviceSourceOut struct {
	Provider string   `json:"provider"`
	Ref      string   `json:"ref"`
	Label    []string `json:"label"`
}

func toServiceOut(sv api.Service) serviceOut {
	out := serviceOut{ID: sv.ID, VaultID: sv.VaultID, Kind: sv.Kind, Name: sv.Name, App: sv.App,
		Hosts: sv.Hosts, State: sv.State, Enabled: sv.Enabled, AllowPlainHTTP: sv.AllowPlainHTTP,
		Version: sv.Version, CreatedAt: sv.CreatedAt, RotatedAt: sv.RotatedAt, LastUsedAt: sv.LastUsedAt,
		SentAs: sv.SentAs}
	if out.Hosts == nil {
		out.Hosts = []string{}
	}
	if p := sv.PermissionSummary; p != nil {
		out.Permissions = &permissionsOut{Service: p.Service, Allow: p.Allow, Ask: p.Ask, Never: p.Never}
	}
	if sv.AddedBy != nil {
		out.AddedBy = &sv.AddedBy.Name
	}
	if s := sv.Source; s != nil {
		out.Source = &serviceSourceOut{Provider: s.Provider, Ref: s.Ref, Label: s.Label}
	}
	return out
}

// keyOut is one of the person's API keys: never the key itself.
type keyOut struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Permissions []string `json:"permissions"`
	CreatedVia  string   `json:"created_via"`
	CreatedAt   string   `json:"created_at"`
	ExpiresAt   *string  `json:"expires_at"`
	LastUsedAt  *string  `json:"last_used_at"`
	// AuthKeyCount is how many live auth keys of identities the key made.
	AuthKeyCount int `json:"auth_key_count"`
}

// revokedKeyOut is the answer of `keys revoke`: the auth keys the key
// had made, and whether they were revoked with it or left on.
type revokedKeyOut struct {
	deletedOut
	AuthKeysRevoked int `json:"auth_keys_revoked"`
	AuthKeysLeftOn  int `json:"auth_keys_left_on"`
}

func toKeyOut(k api.Key) keyOut {
	perms := k.Permissions
	if perms == nil {
		perms = []string{}
	}
	return keyOut{ID: k.ID, Name: k.Name, Permissions: perms, CreatedVia: k.CreatedVia,
		CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt, AuthKeyCount: k.AuthKeyCount}
}

// mcpAppOut is a chat app with whether it may connect over MCP.
type mcpAppOut struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
}

func toMcpAppOut(a api.McpApp) mcpAppOut {
	return mcpAppOut{ID: a.ID, Name: a.Name, Allowed: a.Allowed}
}

// mcpAppChangeOut is the answer of `mcp apps allow` and `mcp apps block`:
// the app, and how many agent sessions it had started that the change
// ended.
type mcpAppChangeOut struct {
	mcpAppOut
	EndedSessionCount int `json:"ended_session_count"`
}

func toMcpAppChangeOut(a api.McpAppChange) mcpAppChangeOut {
	return mcpAppChangeOut{mcpAppOut: toMcpAppOut(a.McpApp), EndedSessionCount: a.EndedSessionCount}
}

// mapRows converts every element of a list.
func mapRows[T, U any](in []T, fn func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}

// machineAuthorOut says what made a machine, by name only.
type machineAuthorOut struct {
	Person  *string `json:"person"`
	KeyName *string `json:"key_name"`
	Left    bool    `json:"left"`
}

// machineOut is a machine as the machines commands print it. It
// holds no secret.
type machineOut struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      *string           `json:"description"`
	VaultID          string            `json:"vault_id"`
	Paused           bool              `json:"paused"`
	CanChange        bool              `json:"can_change"`
	AuthKeyCount     int               `json:"auth_key_count"`
	LiveSessionCount int               `json:"live_session_count"`
	CreatedBy        *machineAuthorOut `json:"created_by"`
	CreatedAt        string            `json:"created_at"`
	LastUsedAt       *string           `json:"last_used_at"`
}

func toMachineOut(m api.Machine) machineOut {
	out := machineOut{ID: m.ID, Name: m.Name, Description: m.Description, VaultID: m.VaultID,
		Paused: m.Paused, CanChange: m.CanChange, AuthKeyCount: m.AuthKeyCount, LiveSessionCount: m.LiveSessionCount,
		CreatedAt: m.CreatedAt, LastUsedAt: m.LastUsedAt}
	if m.CreatedBy != nil {
		out.CreatedBy = &machineAuthorOut{Person: m.CreatedBy.Person, KeyName: m.CreatedBy.KeyName, Left: m.CreatedBy.Left}
	}
	return out
}

// authKeyOut is one auth key of a machine: never the key itself.
type authKeyOut struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	// ExpiresAt is null for a key with no end (see noKeyEnd).
	ExpiresAt  *string `json:"expires_at"`
	LastUsedAt *string `json:"last_used_at"`
}

func toAuthKeyOut(k api.AuthKey) authKeyOut {
	return authKeyOut{ID: k.ID, Name: k.Name, CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt}
}

// createdAuthKeyOut is a new auth key with the key itself, printed once,
// the machine it is of, and the API that made it: the only one it is
// good at.
type createdAuthKeyOut struct {
	authKeyOut
	MachineID string `json:"machine_id"`
	Key       string `json:"key"`
	API       string `json:"api"`
}

// createdMachineOut is a new machine with its first auth key.
type createdMachineOut struct {
	machineOut
	AuthKey createdAuthKeyOut `json:"auth_key"`
}

// noKeyEnd is how a key with no end date reads: it stops by itself after
// 90 days unused.
const noKeyEnd = "none (stops after 90 days unused)"
