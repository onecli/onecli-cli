package cli

import (
	"context"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// whoamiResult is what this computer is signed in as: the person of its
// API key and their organization, the identity of its auth key, or both.
type whoamiResult struct {
	// The person signed in, nil with an auth key alone: id, email and name
	// are all there, or none is.
	*whoamiPerson
	Organization *orgOut `json:"organization"`
	// Identity is the identity this computer starts agent sessions as.
	Identity *selfIdentityOut `json:"identity"`
	// Vaults are the vaults the identity reaches, given when no person is
	// signed in: a person lists theirs with 'onecli vaults list'.
	Vaults []vaultRefOut `json:"vaults,omitempty"`
	API    string        `json:"api"`
}

// whoamiPerson is the person of the API key. Name is null for a person
// with no name.
type whoamiPerson struct {
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
}

type orgOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Role string `json:"role,omitempty"`
}

// selfIdentityOut is the identity of the auth key in use, and that key's
// end. Owner is the email of a computer's person.
type selfIdentityOut struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Kind             string  `json:"kind"`
	Paused           bool    `json:"paused"`
	VaultID          *string `json:"vault_id"`
	Owner            *string `json:"owner"`
	AuthKeyExpiresAt string  `json:"auth_key_expires_at"`
}

// vaultRefOut names a vault.
type vaultRefOut struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Slug *string `json:"slug"`
}

// whoamiPersonView is a computer with a person signed in.
var whoamiPersonView = output.Detail(
	output.Column{Title: "Email", Key: "email"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Organization", Key: "organization.name"},
	output.Column{Title: "Role", Key: "organization.role"},
	output.Column{Title: "Identity", Key: "identity.name"},
	output.Column{Title: "API", Key: "api"},
)

// whoamiIdentityView is a computer that holds an auth key alone.
var whoamiIdentityView = output.Detail(
	output.Column{Title: "Identity", Key: "identity.name"},
	output.Column{Title: "Kind", Key: "identity.kind"},
	output.Column{Title: "Person", Key: "identity.owner"},
	output.Column{Title: "Paused", Key: "identity.paused"},
	output.Column{Title: "Auth key ends", Key: "identity.auth_key_expires_at", Time: true},
	output.Column{Title: "Organization", Key: "organization.name"},
	output.Column{Title: "API", Key: "api"},
).Footer(func(v any, st output.Style) string {
	r, _ := v.(whoamiResult)
	if len(r.Vaults) == 0 {
		return st.Dim("It reaches no vault.") + "\n"
	}
	names := make([]string, len(r.Vaults))
	for i, vault := range r.Vaults {
		names[i] = output.Clean(vault.Name)
	}
	return st.Dim("It starts agent sessions on: "+strings.Join(names, ", ")) + "\n"
})

func newWhoamiCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who this computer is signed in as",
		Long: `Show what this computer is signed in as: you and your organization (its API
key), and the identity it starts agent sessions as (its auth key). A
computer that holds an auth key alone shows the identity, and the vaults
it can start agent sessions on.`,
		Example: `  onecli whoami
  onecli whoami --fields email
  onecli whoami --fields identity`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return f.whoami(cmd.Context()) },
	}
}

// whoami asks each key this run holds who it is. It is the one command
// that shows the sign-in itself, so it reads both keys: the person from
// the API key, the identity from the auth key.
func (f *Factory) whoami(ctx context.Context) error {
	in := f.SignIn()
	if in.Empty() {
		return notSignedIn()
	}
	res := whoamiResult{API: f.APIHost()}
	view := whoamiPersonView
	if in.APIKey != "" {
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		me, err := client.WhoAmI(ctx)
		if err != nil {
			return ownerFail(err)
		}
		res.whoamiPerson = &whoamiPerson{ID: me.User.ID, Email: me.User.Email, Name: me.User.Name}
		for _, o := range me.Organizations {
			if (me.ActiveOrgID != nil && o.ID == *me.ActiveOrgID) || len(me.Organizations) == 1 {
				res.Organization = &orgOut{ID: o.ID, Name: o.Name, Slug: o.Slug, Role: o.Role}
			}
		}
	}
	if in.AuthKey != "" {
		key, err := checkedAuthKey(in.AuthKey)
		if err != nil {
			return err
		}
		client := api.New(f.APIHost(), key)
		self, err := client.Self(ctx)
		if err != nil {
			return ownerFail(err)
		}
		res.Identity = toSelfIdentityOut(self)
		if in.APIKey == "" {
			view = whoamiIdentityView
			org := self.Organization
			res.Organization = &orgOut{ID: org.ID, Name: org.Name, Slug: org.Slug}
			vaults, err := client.Vaults(ctx)
			if err != nil {
				return ownerFail(err)
			}
			res.Vaults = mapRows(vaults, func(v api.Vault) vaultRefOut { return vaultRefOut{ID: v.ID, Name: v.Name, Slug: v.Slug} })
		}
	}
	return f.Printer().Print(res, view)
}

func toSelfIdentityOut(self api.Self) *selfIdentityOut {
	out := &selfIdentityOut{ID: self.Identity.ID, Name: self.Identity.Name, Kind: self.Identity.Kind,
		Paused: self.Identity.Paused, VaultID: self.Identity.VaultID, AuthKeyExpiresAt: self.AuthKey.ExpiresAt}
	if self.Identity.Owner != nil {
		out.Owner = &self.Identity.Owner.Email
	}
	return out
}
