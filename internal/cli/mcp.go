package cli

import (
	"errors"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// mcpAppIDs are the chat apps the API knows, and "other" for the rest.
var mcpAppIDs = []string{"chatgpt", "claude", "claude-code", "codex", "vscode", "other"}

// mcpAppArgHelp is how every app argument reads in help.
var mcpAppArgHelp = "An <app> is one of: " + strings.Join(mcpAppIDs, ", ") + ".\n" +
	"other is every app OneCLI does not know."

var mcpAppsTable = output.Table(
	output.Column{Title: "App", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "May connect", Key: "allowed"},
)

var mcpAppChangedView = output.Message(func(r mcpAppChangeOut, st output.Style) string {
	app := quote(r.Name) + " (" + r.ID + ")"
	if r.Allowed {
		return st.Success("Allowed "+app+" to connect") + "\n"
	}
	return st.Success("Blocked "+app) + "\n" +
		st.Dim("Ended "+plural(r.EndedSessionCount, "agent session")+" it had started.") + "\n"
})

func newMcpCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("mcp", "Manage the chat apps that connect over MCP", newMcpAppsCmd(f))
	cmd.Long = `Manage how chat apps reach OneCLI over MCP. A person adds OneCLI to a
chat app as a remote MCP server, signs in, and approves a vault, its
services and an end date. The app then holds an agent session of that
vault: see it and end it with 'onecli sessions'.

A vault's own MCP address: onecli vaults get <vault>.`
	cmd.Example = `  onecli mcp apps list
  onecli mcp apps block chatgpt`
	return cmd
}

func newMcpAppsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("apps", "See and change which chat apps may connect",
		newMcpAppsListCmd(f), newMcpAppsSetCmd(f, true), newMcpAppsSetCmd(f, false))
	cmd.Long = `See and change which chat apps may connect to your organization's
vaults over MCP. Every member can list them. Only an admin can change one.

` + mcpAppArgHelp
	cmd.Example = `  onecli mcp apps list
  onecli mcp apps allow other
  onecli mcp apps block chatgpt`
	return cmd
}

func newMcpAppsListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List every chat app with whether it may connect",
		Example: `  onecli mcp apps list
  onecli mcp apps list --fields id,allowed`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			apps, err := client.McpApps(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(apps, toMcpAppOut), mcpAppsTable)
		},
	}
}

// newMcpAppsSetCmd is `mcp apps allow` (allowed true) or `mcp apps block`:
// one switch, said two ways. Only block ends sessions, so only it asks.
func newMcpAppsSetCmd(f *Factory, allowed bool) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "block <app>",
		Short: "Stop a chat app, and end the agent sessions it started",
		Long: `Stop a chat app from connecting to your organization's vaults, at once:
every agent session it started in the organization ends, and the ended
sessions never come back. After 'onecli mcp apps allow', each person
connects the app again. Only an admin can do this.

It asks first. Where no one can be asked, it needs --yes.

` + mcpAppArgHelp,
		Example: `  onecli mcp apps block chatgpt
  onecli mcp apps block other --yes`,
		Args: exactArgs("<app>"),
	}
	if allowed {
		cmd.Use, cmd.Short = "allow <app>", "Let a chat app connect"
		cmd.Long = `Let a chat app connect to your organization's vaults. Each person still
signs in and approves a vault for it. Only an admin can do this.

` + mcpAppArgHelp
		cmd.Example = `  onecli mcp apps allow claude
  onecli mcp apps allow other --dry-run`
	} else {
		addYesFlag(cmd, &yes)
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		id := args[0]
		if !slices.Contains(mcpAppIDs, id) {
			return usageErr(cmd, "unknown app "+shownWord(id)+": use one of "+strings.Join(mcpAppIDs, ", "))
		}
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		if dryRun {
			summary := "Would stop the app and end the agent sessions it started"
			if allowed {
				summary = "Would let the app connect"
			}
			return f.Printer().DryRun(summary, map[string]any{
				"method": "PATCH", "path": "/v2/org/mcp-apps/" + id, "body": map[string]bool{"allowed": allowed}})
		}
		if !allowed {
			if err := f.confirm(yes, "Block "+id+"? Every agent session it started in your organization ends at once."); err != nil {
				return err
			}
		}
		changed, err := client.SetMcpAppAllowed(cmd.Context(), id, allowed)
		if err != nil {
			return mcpAppFail(err)
		}
		return f.Printer().Print(toMcpAppChangeOut(changed), mcpAppChangedView)
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// mcpAppFail is ownerFail for the switch of a chat app. A 403 that is not
// about the key is about the person: they are no admin.
func mcpAppFail(err error) error {
	fail := ownerFail(err)
	if ce, ok := errors.AsType[*cliError](fail); ok && ce.exit == exitcode.Forbidden && ce.action == "" {
		ce.msg = "only an admin can change this"
		ce.action = "ask an admin of your organization, or change it in the dashboard, in Settings > MCP"
	}
	return fail
}
