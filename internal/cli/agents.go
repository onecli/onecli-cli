package cli

import (
	"net/url"

	"github.com/onecli/onecli-cli/v4/internal/output"
	"github.com/spf13/cobra"
)

var agentsTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Last seen", Key: "last_seen_at", Time: true},
).Empty("No agents yet. Connect one: onecli tokens create --vault <vault>")

var agentDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Runtime", Key: "runtime"},
	output.Column{Title: "Provider", Key: "provider"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Made via", Key: "created_by.via"},
	output.Column{Title: "Made by", Key: "created_by.person"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Last seen", Key: "last_seen_at", Time: true},
)

func newAgentsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("agents", "Manage connected agents")
	cmd.Long = "See the agents connected to your vaults, rename them, and disconnect them."
	cmd.Example = `  onecli agents list
  onecli agents list --vault Production --mine
  onecli agents disconnect agt_123`
	cmd.AddCommand(newAgentsListCmd(f), newAgentsGetCmd(f), newAgentsRenameCmd(f), newAgentsDisconnectCmd(f))
	return cmd
}

func newAgentsListCmd(f *Factory) *cobra.Command {
	var vault string
	var mine bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List agents on your vaults",
		Long:    "List the agents on the vaults you can use.\n" + vaultArgHelp,
		Example: `  onecli agents list
  onecli agents list --vault Production
  onecli agents list --mine --fields id,name`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			q := url.Values{}
			if vault != "" {
				id, err := resolveVaultID(cmd.Context(), client, vault)
				if err != nil {
					return err
				}
				q.Set("vault", id)
			}
			if mine {
				q.Set("createdBy", "me")
			}
			agents, err := client.Agents(cmd.Context(), q)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(agents, toAgentRow), agentsTable)
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "Only agents on this `vault` (id, name or slug)")
	cmd.Flags().BoolVar(&mine, "mine", false, "Only agents made with your key, directly or through its connect tokens")
	return cmd
}

func newAgentsGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "get <agent>",
		Short:   "Show one agent",
		Long:    "Show one agent: its vault, who made it and when it was last seen.\nNever its credential.",
		Example: `  onecli agents get agt_123`,
		Args:    exactArgs("<agent>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			a, err := client.Agent(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toAgentRow(a), agentDetail)
		},
	}
}

func newAgentsRenameCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "rename <agent> --name <name>",
		Short:   "Rename an agent",
		Example: `  onecli agents rename agt_123 --name "Release bot"`,
		Args:    exactArgs("<agent>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			if name == "" {
				return validationErr("--name must not be empty")
			}
			if err := validName(name); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would rename the agent", map[string]any{
					"method": "PATCH", "path": "/v2/agents/" + id, "body": map[string]string{"name": name}})
			}
			a, err := client.RenameAgent(cmd.Context(), id, name)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toAgentRow(a), output.Message(func(r agentRow, st output.Style) string {
				return st.Success("Renamed agent "+r.ID+" to "+quote(r.Name)) + "\n"
			}))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The agent's new `name` (1 to 64 characters)")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newAgentsDisconnectCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "disconnect <agent>",
		Short: "Disconnect an agent",
		Long: `Disconnect an agent: its credential stops working at once, and it can no
longer use the vault's items. To connect it again, make a new connect
token. To disconnect the agent you run on, use 'onecli disconnect'.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli agents disconnect agt_123
  onecli agents disconnect agt_123 --yes`,
		Args: exactArgs("<agent>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would disconnect the agent", map[string]any{"method": "DELETE", "path": "/v2/agents/" + id})
			}
			question := "Disconnect agent " + id + "?"
			if f.canPrompt() && !yes {
				if a, err := client.Agent(cmd.Context(), id); err == nil {
					question = "Disconnect " + quote(a.Name) + " (" + id + ")? Its credential stops working at once."
				}
			}
			if err := f.confirm(yes, question); err != nil {
				return err
			}
			if err := client.DisconnectAgent(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Disconnected agent"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
