package cli

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/onecli/onecli-cli/v4/internal/api"
	"github.com/onecli/onecli-cli/v4/internal/exitcode"
	"github.com/onecli/onecli-cli/v4/internal/validate"
	"github.com/spf13/cobra"
)

// labelRE is a short label the server takes, such as a provider or a kind.
var labelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// checkLabel refuses a label the server would not take. what names it in
// the error ("provider", "kind").
func checkLabel(what, label string) error {
	if label != "" && !labelRE.MatchString(label) {
		return validationErr("invalid " + what + ": use 1 to 32 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	return nil
}

// checkID refuses an id that could not name one resource in a URL path.
func checkID(id string) error {
	if validate.ResourceID(id) != nil || strings.ContainsAny(id, "/\\") || len(id) > 64 {
		return validationErr("invalid resource id")
	}
	return nil
}

// checkIDs checks every id given.
func checkIDs(ids ...string) error {
	for _, id := range ids {
		if err := checkID(id); err != nil {
			return err
		}
	}
	return nil
}

// addYesFlag adds --yes to a command that cannot be undone.
func addYesFlag(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "Do not ask for confirmation (needed when no one can be asked)")
}

// addDryRunFlag adds --dry-run to a command that changes something.
func addDryRunFlag(cmd *cobra.Command, dryRun *bool) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "Show the request that would be sent, without sending it")
}

// confirm asks before a change that cannot be undone. With --yes it does
// not ask. When no one can be asked (a pipe, an agent, CI, --json) it
// refuses until --yes is given, so nothing is deleted by surprise.
func (f *Factory) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if !f.canPrompt() {
		return &cliError{code: exitcode.CodeConfirmationRequired, exit: exitcode.Error,
			msg:    "this cannot be undone, and there is no one here to confirm it",
			action: "run it again with --yes"}
	}
	ok, err := f.Streams.Confirm(question)
	if err != nil {
		return err
	}
	if !ok {
		return &cliError{code: exitcode.CodeCancelled, exit: exitcode.Error, msg: "cancelled: nothing was changed"}
	}
	return nil
}

// resolveVault finds the vault ref names: its id, else its exact name or
// slug. Never a guess: a name two vaults share is an error that lists them.
func resolveVault(ctx context.Context, client *api.Client, ref string) (api.Vault, error) {
	if ref == "" || validate.NoControlChars(ref) != nil || len(ref) > 255 {
		return api.Vault{}, validationErr("invalid vault: give its id or its exact name")
	}
	if checkID(ref) == nil {
		v, err := client.Vault(ctx, ref)
		if err == nil {
			return v, nil
		}
		if !api.IsStatus(err, 404) && !api.IsStatus(err, 422) && !api.IsStatus(err, 400) {
			return api.Vault{}, ownerFail(err)
		}
	}
	vaults, err := client.Vaults(ctx)
	if err != nil {
		return api.Vault{}, ownerFail(err)
	}
	var found []api.Vault
	for _, v := range vaults {
		if v.Name == ref || (v.Slug != nil && *v.Slug == ref) {
			found = append(found, v)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return api.Vault{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "no vault is named " + quote(ref), action: "see your vaults: onecli vaults list"}
	}
	ids := make([]string, len(found))
	for i, v := range found {
		ids[i] = v.ID
	}
	return api.Vault{}, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
		msg:    "more than one vault is named " + quote(ref) + ": " + strings.Join(ids, ", "),
		action: "name the vault by its id"}
}

// resolveVaultID is resolveVault for a command that needs only the id.
func resolveVaultID(ctx context.Context, client *api.Client, ref string) (string, error) {
	v, err := resolveVault(ctx, client, ref)
	return v.ID, err
}

func quote(s string) string { return "\"" + s + "\"" }

// errNoChange is a command given nothing to change.
var errNoChange = errors.New("nothing to change")

// The JSON the owner commands print: snake_case, like every command, and
// never a secret. The `manager` aliases print exactly the 3.x shapes, so
// the new commands only add keys to them.

// vaultOut is a vault as `manager vaults list` printed it in 3.x.
type vaultOut struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Slug       *string `json:"slug"`
	Personal   bool    `json:"personal"`
	ItemCount  int     `json:"item_count"`
	AgentCount int     `json:"agent_count"`
	CreatedAt  string  `json:"created_at"`
	LastUsedAt *string `json:"last_used_at"`
}

// vaultRow is a vault as the vaults commands print it.
type vaultRow struct {
	vaultOut
	MemberCount int `json:"member_count"`
}

func toVaultOut(v api.Vault) vaultOut {
	return vaultOut{ID: v.ID, Name: v.Name, Slug: v.Slug, Personal: v.Personal, ItemCount: v.ItemCount,
		AgentCount: v.AgentCount, CreatedAt: v.CreatedAt, LastUsedAt: v.LastUsedAt}
}

func toVaultRow(v api.Vault) vaultRow {
	return vaultRow{vaultOut: toVaultOut(v), MemberCount: v.MemberCount}
}

type agentCreatorOut struct {
	Via     string  `json:"via"`
	Person  *string `json:"person"`
	KeyName *string `json:"key_name"`
}

// agentOut is an agent as `manager agents list` printed it in 3.x.
type agentOut struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	VaultID    string           `json:"vault_id"`
	Runtime    *string          `json:"runtime"`
	Provider   *string          `json:"provider"`
	Status     string           `json:"status"`
	CreatedAt  string           `json:"created_at"`
	ExpiresAt  *string          `json:"expires_at"`
	LastSeenAt *string          `json:"last_seen_at"`
	CreatedBy  *agentCreatorOut `json:"created_by"`
}

// agentRow is an agent as the agents commands print it.
type agentRow struct {
	agentOut
	Kind      *string `json:"kind"`
	VaultName *string `json:"vault_name"`
}

func toAgentOut(a api.Agent) agentOut {
	var creator *agentCreatorOut
	if a.CreatedBy != nil {
		creator = &agentCreatorOut{Via: a.CreatedBy.Via, Person: a.CreatedBy.Person, KeyName: a.CreatedBy.KeyName}
	}
	return agentOut{ID: a.ID, Name: a.Name, VaultID: a.VaultID, Runtime: a.Runtime, Provider: a.Provider,
		Status: a.Status, CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, LastSeenAt: a.LastSeenAt, CreatedBy: creator}
}

func toAgentRow(a api.Agent) agentRow {
	row := agentRow{agentOut: toAgentOut(a), Kind: a.Kind}
	if a.Vault != nil {
		row.VaultName = &a.Vault.Name
	}
	return row
}

// tokenOut is a live connect token, never its value.
type tokenOut struct {
	ID        string  `json:"id"`
	VaultID   string  `json:"vault_id"`
	Name      *string `json:"name"`
	Provider  *string `json:"provider"`
	CreatedAt string  `json:"created_at"`
	ExpiresAt string  `json:"expires_at"`
}

// createdTokenOut is a new connect token, with its value, printed once.
type createdTokenOut struct {
	tokenOut
	ConnectToken   string `json:"connect_token"`
	ConnectCommand string `json:"connect_command"`
	InstallCommand string `json:"install_command"`
}

func toTokenOut(t api.ConnectToken) tokenOut {
	return tokenOut{ID: t.ID, VaultID: t.VaultID, Name: t.Name, Provider: t.Provider, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt}
}

// deletedOut is the answer to a delete, a revoke or a disconnect.
type deletedOut struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

// permissionsOut is what agents may do with an item, in counts.
type permissionsOut struct {
	Item  *string `json:"item"`
	Allow int     `json:"allow"`
	Ask   int     `json:"ask"`
	Never int     `json:"never"`
}

// itemOut is an item in a vault. It has no field for a value: the API
// never sends one back, and sent_as shows it as dots.
type itemOut struct {
	ID             string          `json:"id"`
	VaultID        string          `json:"vault_id"`
	Kind           string          `json:"kind"`
	Name           string          `json:"name"`
	Service        *string         `json:"service"`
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

func toItemOut(it api.Item) itemOut {
	out := itemOut{ID: it.ID, VaultID: it.VaultID, Kind: it.Kind, Name: it.Name, Service: it.Service,
		Hosts: it.Hosts, State: it.State, Enabled: it.Enabled, AllowPlainHTTP: it.AllowPlainHTTP,
		Version: it.Version, CreatedAt: it.CreatedAt, RotatedAt: it.RotatedAt, LastUsedAt: it.LastUsedAt,
		SentAs: it.SentAs}
	if out.Hosts == nil {
		out.Hosts = []string{}
	}
	if p := it.PermissionSummary; p != nil {
		out.Permissions = &permissionsOut{Item: p.Item, Allow: p.Allow, Ask: p.Ask, Never: p.Never}
	}
	if it.AddedBy != nil {
		out.AddedBy = &it.AddedBy.Name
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
}

func toKeyOut(k api.Key) keyOut {
	perms := k.Permissions
	if perms == nil {
		perms = []string{}
	}
	return keyOut{ID: k.ID, Name: k.Name, Permissions: perms, CreatedVia: k.CreatedVia,
		CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt}
}

// mapRows converts every element of a list.
func mapRows[T, U any](in []T, fn func(T) U) []U {
	out := make([]U, len(in))
	for i, v := range in {
		out[i] = fn(v)
	}
	return out
}
