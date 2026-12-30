package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var sessionServicesView = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "App", Key: "app"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "Allows", Key: "allows"},
	output.Column{Title: "Approval", Key: "needs_approval"},
	output.Column{Title: "State", Key: "state"},
).Empty("This session has no services yet. To add one: onecli request <app>")

func newServicesCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "services",
		Short: "List the services this session can use",
		Long: `List the services this agent session can use, the apps and keys picked
when it started, and the hosts each one is for. Never a value: the
gateway adds it to the call. The id is the one 'onecli exec --service-id'
takes. Two accounts of one app are two rows with the same app: the name
says which account each is, and its id picks it. To add a different
account of an app listed here, use 'onecli request <app> --another'.

For an app that is not listed, 'onecli request <app>' gives the one
line to send your person to add it.

Signed in with 'onecli login', it lists what your sign-in's session can use.`,
		Example: `  onecli services
  onecli services --vault Production
  onecli services --fields name,hosts`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := f.sessionAccessFor(cmd.Context(), vault, true)
			if err != nil {
				return err
			}
			services, err := a.client.Services(cmd.Context(), a.token)
			if err != nil {
				return sessionFail(err)
			}
			return f.Printer().Print(mapRows(services, toUsableServiceOut), sessionServicesView)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	return cmd
}
