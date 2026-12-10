package cli

import (
	"strings"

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
}

// sessionSources are the password managers among what a session was
// given: the entries of kind source.
func sessionSources(given []sessionServiceOut) []sessionServiceOut {
	var out []sessionServiceOut
	for _, sv := range given {
		if sv.Kind == sessionSourceKind {
			out = append(out, sv)
		}
	}
	return out
}

// sessionCanUse says how many services and how many password managers a
// session has, each by its own name. The API's count is of both together:
// with the list at hand they are counted apart, so a session with only a
// password manager never reads as having a service. With the count alone
// (a list of sessions) the number is the API's, of both.
func sessionCanUse(s sessionOut) string {
	if len(s.Services) == 0 {
		if s.ServiceCount == 0 {
			return "no service"
		}
		return plural(s.ServiceCount, "service")
	}
	sources := len(sessionSources(s.Services))
	services := "no service"
	if n := len(s.Services) - sources; n > 0 {
		services = plural(n, "service")
	}
	if sources == 0 {
		return services
	}
	return services + " and " + plural(sources, "password manager")
}

// sourcesLine says in one line which password managers a session just
// started may read from, or "" with none.
func sourcesLine(sources []sessionServiceOut) string {
	if len(sources) == 0 {
		return ""
	}
	names := make([]string, len(sources))
	for i, s := range sources {
		names[i] = output.Clean(s.Name) + " (" + s.ID + ")"
	}
	return "It can read from " + plural(len(sources), "password manager") + ": " + strings.Join(names, ", ")
}

// sourceOut is a password manager paired with a vault.
type sourceOut struct {
	ID       string  `json:"id"`
	Provider string  `json:"provider"`
	Name     *string `json:"name"`
	Status   string  `json:"status"`
	// SessionsCanList says --sources takes it: null when the API did
	// not say.
	SessionsCanList *bool `json:"sessions_can_list"`
}

// vaultDetailOut is one vault with the password managers paired with it.
type vaultDetailOut struct {
	vaultOut
	Sources []sourceOut `json:"sources"`
}

func toSourceOut(s api.Source) sourceOut {
	return sourceOut{ID: s.ID, Provider: s.Provider, Name: s.Name, Status: s.Status, SessionsCanList: s.SessionsCanList}
}

func toVaultOut(v api.Vault) vaultOut {
	return vaultOut{ID: v.ID, Name: v.Name, Slug: v.Slug, ServiceCount: v.ServiceCount,
		SessionCount: v.SessionCount, MemberCount: v.MemberCount, CreatedAt: v.CreatedAt, LastUsedAt: v.LastUsedAt,
		CanManage: v.CanManage}
}

// sessionStarterOut says what started an agent session: a person (in the
// dashboard, with an API key, by answering a request), or an identity.
// Person is then the computer's person, and null for a vault's identity.
type sessionStarterOut struct {
	Via      string              `json:"via"`
	Person   *string             `json:"person"`
	KeyName  *string             `json:"key_name"`
	Identity *starterIdentityOut `json:"identity"`
	// By is the starter in a few words, for a table: the identity's name,
	// else the person.
	By string `json:"by"`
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

// accessRequestOut is what a session asked a person for.
type accessRequestOut struct {
	ID          string             `json:"id"`
	VaultID     string             `json:"vault_id"`
	SessionID   string             `json:"session_id"`
	SessionName string             `json:"session_name"`
	Kind        string             `json:"kind"`
	Service     *sessionServiceOut `json:"service"`
	Wanted      *string            `json:"wanted"`
	MoreSeconds *int               `json:"more_seconds"`
	Reason      *string            `json:"reason"`
	Status      string             `json:"status"`
	URL         string             `json:"url"`
	CreatedAt   string             `json:"created_at"`
	ExpiresAt   string             `json:"expires_at"`
	DecidedAt   *string            `json:"decided_at"`
	// Asks is the request in a few words, for a table.
	Asks string `json:"asks"`
}

func toAccessRequestOut(r api.AccessRequest) accessRequestOut {
	out := accessRequestOut{ID: r.ID, VaultID: r.VaultID, SessionID: r.SessionID, SessionName: r.SessionName,
		Kind: r.Kind, Wanted: r.Wanted, MoreSeconds: r.MoreSeconds, Reason: r.Reason, Status: r.Status, URL: r.URL,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt, DecidedAt: r.DecidedAt}
	switch {
	case r.Service != nil:
		sv := toSessionServiceOut(*r.Service)
		out.Service, out.Asks = &sv, sv.Name
	case r.Wanted != nil:
		out.Asks = *r.Wanted + " (not in the vault)"
	case r.MoreSeconds != nil:
		out.Asks = plainLength(*r.MoreSeconds) + " more"
	}
	return out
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

// mapRows converts every element of a list.
func mapRows[T, U any](in []T, fn func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}

// identityAuthorOut says what made an identity, by name only.
type identityAuthorOut struct {
	Person  *string `json:"person"`
	KeyName *string `json:"key_name"`
}

// identityOut is an identity as the identities commands print it: what
// starts agent sessions. It holds no secret. A vault's identity has a
// vault_id, a computer its person's email as owner.
type identityOut struct {
	ID               string             `json:"id"`
	Kind             string             `json:"kind"`
	Name             string             `json:"name"`
	Description      *string            `json:"description"`
	VaultID          *string            `json:"vault_id"`
	Owner            *string            `json:"owner"`
	Paused           bool               `json:"paused"`
	CanChange        bool               `json:"can_change"`
	AuthKeyCount     int                `json:"auth_key_count"`
	LiveSessionCount int                `json:"live_session_count"`
	CreatedBy        *identityAuthorOut `json:"created_by"`
	CreatedAt        string             `json:"created_at"`
	LastUsedAt       *string            `json:"last_used_at"`
}

func toIdentityOut(i api.Identity) identityOut {
	out := identityOut{ID: i.ID, Kind: i.Kind, Name: i.Name, Description: i.Description, VaultID: i.VaultID,
		Paused: i.Paused, CanChange: i.CanChange, AuthKeyCount: i.AuthKeyCount, LiveSessionCount: i.LiveSessionCount,
		CreatedAt: i.CreatedAt, LastUsedAt: i.LastUsedAt}
	if i.Owner != nil {
		out.Owner = &i.Owner.Email
	}
	if i.CreatedBy != nil {
		out.CreatedBy = &identityAuthorOut{Person: i.CreatedBy.Person, KeyName: i.CreatedBy.KeyName}
	}
	return out
}

// authKeyOut is one auth key of an identity: never the key itself.
type authKeyOut struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"created_at"`
	ExpiresAt  string  `json:"expires_at"`
	LastUsedAt *string `json:"last_used_at"`
}

func toAuthKeyOut(k api.AuthKey) authKeyOut {
	return authKeyOut{ID: k.ID, Name: k.Name, CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt}
}

// createdAuthKeyOut is a new auth key with the key itself, printed once,
// the identity it is of, and the API that made it: the only one it is
// good at.
type createdAuthKeyOut struct {
	authKeyOut
	IdentityID string `json:"identity_id"`
	Key        string `json:"key"`
	API        string `json:"api"`
}

// createdIdentityOut is a new identity with its first auth key.
type createdIdentityOut struct {
	identityOut
	AuthKey createdAuthKeyOut `json:"auth_key"`
}
