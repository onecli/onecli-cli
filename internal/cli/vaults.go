package cli

import (
	"fmt"
	"strconv"

	"github.com/onecli/onecli-cli/v4/internal/output"
	"github.com/spf13/cobra"
)

// vaultArgHelp is how every vault argument reads in help.
const vaultArgHelp = "A <vault> is its id, or its exact name or slug."

var vaultsTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Items", Key: "item_count"},
	output.Column{Title: "Agents", Key: "agent_count"},
	output.Column{Title: "Personal", Key: "personal"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No vaults yet. Make one: onecli vaults create --name <name>")

var vaultDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Slug", Key: "slug"},
	output.Column{Title: "Personal", Key: "personal"},
	output.Column{Title: "Items", Key: "item_count"},
	output.Column{Title: "Agents", Key: "agent_count"},
	output.Column{Title: "People", Key: "member_count"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

// changedVault is how a made or renamed vault reads.
func changedVault(verb string) output.View {
	return output.Message(func(v vaultRow, st output.Style) string {
		return st.Success(verb+" vault "+quote(v.Name)+" ("+v.ID+")") + "\n"
	})
}

// deletedView is how a delete, a revoke or a disconnect reads.
func deletedView(what string) output.View {
	return output.Message(func(d deletedOut, st output.Style) string {
		return st.Success(what+" "+d.ID) + "\n"
	})
}

func newVaultsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("vaults", "Manage vaults and their items")
	cmd.Long = "Manage the vaults you can use, and the apps and keys in them.\n" + vaultArgHelp
	cmd.Example = `  onecli vaults list
  onecli vaults create --name Production
  onecli vaults items list --vault Production`
	cmd.AddCommand(
		newVaultsListCmd(f),
		newVaultsGetCmd(f),
		newVaultsCreateCmd(f),
		newVaultsRenameCmd(f),
		newVaultsDeleteCmd(f),
		newVaultItemsCmd(f),
	)
	return cmd
}

func newVaultsListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List every vault you can use",
		Example: `  onecli vaults list
  onecli vaults list --fields id,name`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaults, err := client.Vaults(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(vaults, toVaultRow), vaultsTable)
		},
	}
}

func newVaultsGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <vault>",
		Short: "Show one vault",
		Long:  "Show one vault: how many items, agents and people it has.\n" + vaultArgHelp,
		Example: `  onecli vaults get Production
  onecli vaults get vlt_123 --json`,
		Args: exactArgs("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			v, err := resolveVault(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			return f.Printer().Print(toVaultRow(v), vaultDetail)
		},
	}
}

// checkVaultName applies the server's rule early: 1 to 255 characters and
// no control character.
func checkVaultName(name string) error {
	if name == "" || len([]rune(name)) > 255 {
		return validationErr("invalid name: use 1 to 255 characters")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return validationErr("invalid name: no control characters")
		}
	}
	return nil
}

func newVaultsCreateCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "create --name <name>",
		Short:   "Make a vault",
		Example: `  onecli vaults create --name Production`,
		Args:    exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkVaultName(name); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would make a vault", map[string]any{
					"method": "POST", "path": "/v2/vaults", "body": map[string]string{"name": name}})
			}
			v, err := client.CreateVault(cmd.Context(), name)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toVaultRow(v), changedVault("Created"))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The vault's `name`")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newVaultsRenameCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "rename <vault> --name <name>",
		Short: "Rename a vault",
		Long:  "Give a vault a new name. Your personal vault cannot be renamed.\n" + vaultArgHelp,
		Example: `  onecli vaults rename Staging --name Production
  onecli vaults rename vlt_123 --name "Team keys"`,
		Args: exactArgs("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkVaultName(name); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			id, err := resolveVaultID(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would rename the vault", map[string]any{
					"method": "PATCH", "path": "/v2/vaults/" + id, "body": map[string]string{"name": name}})
			}
			v, err := client.RenameVault(cmd.Context(), id, name)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toVaultRow(v), changedVault("Renamed"))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The vault's new `name`")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newVaultsDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <vault>",
		Short: "Delete a vault, its items and its agents",
		Long: `Delete a vault with every item in it, and disconnect its agents. This
cannot be undone. Your personal vault cannot be deleted.

It asks first. Where no one can be asked, it needs --yes.
` + vaultArgHelp,
		Example: `  onecli vaults delete Staging
  onecli vaults delete vlt_123 --yes`,
		Args: exactArgs("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			v, err := resolveVault(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would delete the vault with its "+plural(v.ItemCount, "item")+
					" and disconnect its "+plural(v.AgentCount, "agent"),
					map[string]any{"method": "DELETE", "path": "/v2/vaults/" + v.ID})
			}
			question := fmt.Sprintf("Delete vault %s with its %s, and disconnect its %s?",
				quote(v.Name), plural(v.ItemCount, "item"), plural(v.AgentCount, "agent"))
			if err := f.confirm(yes, question); err != nil {
				return err
			}
			if err := client.DeleteVault(cmd.Context(), v.ID); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: v.ID, Deleted: true}, deletedView("Deleted vault"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// plural is "1 item" or "3 items".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
