package cli

import (
	"context"
	"net/http"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// whoamiResult is what this device is signed in as: the person and the
// device of its device key, the person of an API key, the machine
// identity of an auth key, or a person and a machine (both keys in the
// environment).
type whoamiResult struct {
	// The person signed in, nil with an auth key alone: id, email and name
	// are all there, or none is.
	*whoamiPerson
	Organization *orgOut `json:"organization"`
	// Identity is what the key calls as (GET /v2/identity): this device,
	// signed in with its device key, or the machine of the auth
	// key in use. Null for an API key alone.
	Identity *whoamiIdentityOut `json:"identity"`
	// Vaults are the vaults the machine reaches, given when no person is
	// signed in: a person lists theirs with 'onecli vaults list'.
	Vaults []vaultRefOut `json:"vaults,omitempty"`
	API    string        `json:"api"`
	// Signup is the account this machine signed up for, without the
	// claim link: 'onecli status' shows that.
	Signup *signupOut `json:"signup,omitempty"`
}

// whoamiPerson is the person of the key. Name is null for a person with
// no name.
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

// whoamiIdentityOut is the device or the machine a key calls as,
// and that key's end. Kind is device or machine. VaultID is a machine's
// vault, null for a device.
type whoamiIdentityOut struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	VaultID *string `json:"vault_id"`
	// ExpiresAt is null for a key with no end.
	ExpiresAt *string `json:"expires_at"`
}

// vaultRefOut names a vault.
type vaultRefOut struct {
	ID   string  `json:"id"`
	Name string  `json:"name"`
	Slug *string `json:"slug"`
}

// whoamiPersonView is a device with a person signed in.
var whoamiPersonView = output.Detail(
	output.Column{Title: "Email", Key: "email"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Organization", Key: "organization.name"},
	output.Column{Title: "Role", Key: "organization.role"},
	output.Column{Title: "Identity", Key: "identity.name"},
	output.Column{Title: "Kind", Key: "identity.kind"},
	output.Column{Title: "Key ends", Key: "identity.expires_at", Time: true, Null: noKeyEnd},
	output.Column{Title: "API", Key: "api"},
).Footer(func(v any, st output.Style) string {
	r, _ := v.(whoamiResult)
	return r.Signup.text(st)
})

// whoamiMachineView is a sign-in that holds a machine's auth key alone.
var whoamiMachineView = output.Detail(
	output.Column{Title: "Machine", Key: "identity.name"},
	output.Column{Title: "Vault id", Key: "identity.vault_id"},
	output.Column{Title: "Auth key ends", Key: "identity.expires_at", Time: true, Null: noKeyEnd},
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
		Short: "Show who this device is signed in as",
		Long: `Show what this device is signed in as: you and your organization
(GET /v2/me), and the device (GET /v2/identity) when it signed in with
'onecli login'. A sign-in that holds a machine's auth key alone
shows the machine, and the vaults it can start agent sessions on.

After 'onecli signup' it also shows how the account stands: unclaimed
and until when, or claimed and by whom. The claim link is shown by
'onecli status' only.`,
		Example: `  onecli whoami
  onecli whoami --fields email
  onecli whoami --fields identity`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return f.whoami(cmd.Context()) },
	}
}

// whoami asks the keys this run holds who they are: the person, and the
// device or the machine.
func (f *Factory) whoami(ctx context.Context) error {
	in := f.SignIn()
	if in.Empty() {
		return f.notSignedIn()
	}
	res := whoamiResult{API: f.APIHost()}
	signup, err := f.signupInFull(ctx)
	if err != nil {
		return err
	}
	if signup != nil {
		res.Signup = signup.withoutLink()
	}
	// Looking at the sign-up may have stored the key of the kind the
	// person chose at the claim: the rest of the command uses that one.
	in = f.SignIn()
	if in.APIKey != "" || in.DeviceKey != "" {
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		me, err := client.WhoAmI(ctx)
		switch {
		case err == nil:
			res.whoamiPerson = &whoamiPerson{ID: me.User.ID, Email: me.User.Email, Name: me.User.Name}
			for _, o := range me.Organizations {
				if (me.ActiveOrgID != nil && o.ID == *me.ActiveOrgID) || len(me.Organizations) == 1 {
					res.Organization = &orgOut{ID: o.ID, Name: o.Name, Slug: o.Slug, Role: o.Role}
				}
			}
		case in.APIKey == "" && api.IsStatus(err, http.StatusForbidden):
			// A device key that may not read its person: the device
			// below still says who it is.
		default:
			return ownerFail(err)
		}
		if in.APIKey == "" {
			self, err := client.Self(ctx)
			if err != nil {
				return ownerFail(err)
			}
			res.Identity = toIdentityOut(self)
			if res.Organization == nil {
				res.Organization = &orgOut{ID: self.Organization.ID, Name: self.Organization.Name, Slug: self.Organization.Slug}
			}
		}
	}
	if in.AuthKey == "" {
		return f.Printer().Print(res, whoamiPersonView)
	}
	key, err := checkedAuthKey(in.AuthKey)
	if err != nil {
		return err
	}
	client := api.New(f.APIHost(), key)
	self, err := client.Self(ctx)
	if err != nil {
		return ownerFail(err)
	}
	res.Identity = toIdentityOut(self)
	if in.APIKey != "" {
		return f.Printer().Print(res, whoamiPersonView)
	}
	res.Organization = &orgOut{ID: self.Organization.ID, Name: self.Organization.Name, Slug: self.Organization.Slug}
	vaults, err := client.Vaults(ctx)
	if err != nil {
		return ownerFail(err)
	}
	res.Vaults = mapRows(vaults, func(v api.Vault) vaultRefOut { return vaultRefOut{ID: v.ID, Name: v.Name, Slug: v.Slug} })
	return f.Printer().Print(res, whoamiMachineView)
}

func toIdentityOut(self api.Self) *whoamiIdentityOut {
	return &whoamiIdentityOut{ID: self.Identity.ID, Kind: self.Identity.Kind, Name: self.Identity.Name,
		VaultID: self.Identity.VaultID, ExpiresAt: self.Key.ExpiresAt}
}
