package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// whoamiResult is the signed-in person and their organization.
type whoamiResult struct {
	ID           string  `json:"id"`
	Email        string  `json:"email"`
	Name         *string `json:"name"`
	Organization *orgOut `json:"organization"`
	API          string  `json:"api"`
}

type orgOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Role string `json:"role"`
}

var whoamiView = output.Detail(
	output.Column{Title: "Email", Key: "email"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Organization", Key: "organization.name"},
	output.Column{Title: "Role", Key: "organization.role"},
	output.Column{Title: "API", Key: "api"},
)

func newWhoamiCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who you are signed in as",
		Example: `  onecli whoami
  onecli whoami --fields email`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			me, err := client.WhoAmI(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			res := whoamiResult{ID: me.User.ID, Email: me.User.Email, Name: me.User.Name, API: client.BaseURL()}
			for _, o := range me.Organizations {
				if (me.ActiveOrgID != nil && o.ID == *me.ActiveOrgID) || len(me.Organizations) == 1 {
					res.Organization = &orgOut{ID: o.ID, Name: o.Name, Slug: o.Slug, Role: o.Role}
				}
			}
			return f.Printer().Print(res, whoamiView)
		},
	}
}
