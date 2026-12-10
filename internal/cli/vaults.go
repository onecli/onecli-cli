package cli

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// vaultArgHelp is how every vault argument reads in help.
const vaultArgHelp = "A <vault> is its id, or its exact name or slug."

var vaultsTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Services", Key: "service_count"},
	output.Column{Title: "Sessions", Key: "session_count"},
	output.Column{Title: "You manage", Key: "can_manage"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No vaults yet. Make one: onecli vaults create --name <name>")

var vaultDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Slug", Key: "slug"},
	output.Column{Title: "Services", Key: "service_count"},
	output.Column{Title: "Sessions", Key: "session_count"},
	output.Column{Title: "People", Key: "member_count"},
	output.Column{Title: "You manage", Key: "can_manage"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Footer(func(v any, st output.Style) string {
	r, _ := v.(vaultDetailOut)
	if len(r.Sources) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(st.Bold("Password managers") + "\n")
	listable, forAll := false, false
	for _, s := range r.Sources {
		label := s.Provider
		if s.Name != nil && *s.Name != "" {
			label = *s.Name
		}
		// Who it works for is said only when the API said it.
		how := ""
		switch {
		case s.SessionsCanList == nil:
		case *s.SessionsCanList:
			how, listable = ", for the agent sessions given it", true
		default:
			how, forAll = ", for every agent session that has a key that points at it", true
		}
		b.WriteString("  " + output.Clean(label) + " " + st.Dim("("+s.ID+", "+output.Clean(s.Provider)+", "+output.Clean(s.Status)+how+")") + "\n")
	}
	if listable {
		b.WriteString(st.Dim("An agent session reads from one only when it is given it: --sources <id>.") + "\n")
	}
	if forAll {
		b.WriteString(st.Dim("One that works for every agent session cannot be listed with --sources.") + "\n")
	}
	return b.String()
})

// changedVault is how a made or renamed vault reads.
func changedVault(verb string) output.View {
	return output.Message(func(v vaultOut, st output.Style) string {
		return st.Success(verb+" vault "+quote(v.Name)+" ("+v.ID+")") + "\n"
	})
}

// deletedView is how a delete or a revoke reads.
func deletedView(what string) output.View {
	return output.Message(func(d deletedOut, st output.Style) string {
		return st.Success(what+" "+d.ID) + "\n"
	})
}

func newVaultsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("vaults", "Manage vaults and their services")
	cmd.Long = "Manage the vaults you can use, and the services in them: apps and keys.\n" + vaultArgHelp
	cmd.Example = `  onecli vaults list
  onecli vaults create --name Production
  onecli vaults services list --vault Production`
	cmd.AddCommand(
		newVaultsListCmd(f),
		newVaultsGetCmd(f),
		newVaultsUseCmd(f),
		newVaultsCreateCmd(f),
		newVaultsRenameCmd(f),
		newVaultsDeleteCmd(f),
		newVaultServicesCmd(f),
	)
	return cmd
}

func newVaultsListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List every vault you can use",
		Example: `  onecli vaults list
  onecli vaults list --fields id,name`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			vaults, err := client.Vaults(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(vaults, toVaultOut), vaultsTable)
		},
	}
}

func newVaultsGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <vault>",
		Short: "Show one vault",
		Long: "Show one vault: how many services, live agent sessions and people it has,\n" +
			"and the password managers paired with it, each with its id.\n" + vaultArgHelp,
		Example: `  onecli vaults get Production
  onecli vaults get <vault> --json`,
		Args: exactArgs("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			v, err := resolveVault(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			sources, err := client.Sources(cmd.Context(), v.ID)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(vaultDetailOut{vaultOut: toVaultOut(v), Sources: mapRows(sources, toSourceOut)}, vaultDetail)
		},
	}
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
			if err := checkName(name); err != nil {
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
			return f.Printer().Print(toVaultOut(v), changedVault("Created"))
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
		Long:  "Give a vault a new name.\n" + vaultArgHelp,
		Example: `  onecli vaults rename Staging --name Production
  onecli vaults rename <vault> --name "Team keys"`,
		Args: exactArgs("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkName(name); err != nil {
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
				return vaultChangeFail(cmd.Context(), client, id, err)
			}
			return f.Printer().Print(toVaultOut(v), changedVault("Renamed"))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The vault's new `name`")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// vaultChangeFail is ownerFail for a rename or a delete of vault id. A 403
// on a vault the person can use and not manage says who can do it.
func vaultChangeFail(ctx context.Context, client *api.Client, id string, err error) error {
	if api.IsStatus(err, http.StatusForbidden) {
		if v, verr := client.Vault(ctx, id); verr == nil && !v.CanManage {
			return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: err.Error(),
				action: "you can use this vault and its services, and not change it: ask a person who manages it " +
					"(the vault's page in the dashboard lists them)"}
		}
	}
	return ownerFail(err)
}

func newVaultsDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <vault>",
		Short: "Delete a vault, its services and its agent sessions",
		Long: `Delete a vault with every service in it, and end its agent sessions.
This cannot be undone.

It asks first. Where no one can be asked, it needs --yes.
` + vaultArgHelp,
		Example: `  onecli vaults delete Staging
  onecli vaults delete <vault> --yes`,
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
				return f.Printer().DryRun("Would delete the vault with its "+plural(v.ServiceCount, "service")+
					" and end its "+plural(v.SessionCount, "agent session"),
					map[string]any{"method": "DELETE", "path": "/v2/vaults/" + v.ID})
			}
			question := fmt.Sprintf("Delete vault %s with its %s, and end its %s?",
				quote(v.Name), plural(v.ServiceCount, "service"), plural(v.SessionCount, "agent session"))
			if err := f.confirm(yes, question); err != nil {
				return err
			}
			if err := client.DeleteVault(cmd.Context(), v.ID); err != nil {
				return vaultChangeFail(cmd.Context(), client, v.ID, err)
			}
			return f.Printer().Print(deletedOut{ID: v.ID, Deleted: true}, deletedView("Deleted vault"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// plural is "1 service" or "3 services".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
