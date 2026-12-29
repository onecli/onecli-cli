package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// mcpAppArgHelp is how every app argument reads in help.
const mcpAppArgHelp = `An <app> is its id in 'onecli mcp apps list', such as chatgpt or
claude-code. other is every app OneCLI does not know.`

// resolveMcpApp finds a chat app by its id among the ones the API lists.
// The list is the API's own, so an app it learns of later needs no new
// version of this CLI.
func resolveMcpApp(ctx context.Context, client *api.Client, id string) (api.McpApp, error) {
	apps, err := client.McpApps(ctx)
	if err != nil {
		return api.McpApp{}, ownerFail(err)
	}
	ids := make([]string, 0, len(apps))
	for _, a := range apps {
		if a.ID == id {
			return a, nil
		}
		ids = append(ids, a.ID)
	}
	// What was typed is not repeated: it may be a secret pasted into the
	// wrong place.
	return api.McpApp{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
		msg: "no chat app has this id", action: "use one of: " + strings.Join(ids, ", ")}
}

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
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		app, err := resolveMcpApp(cmd.Context(), client, args[0])
		if err != nil {
			return err
		}
		named := quote(app.Name) + " (" + app.ID + ")"
		if dryRun {
			summary := "Would stop " + named + " and end the agent sessions it started"
			if allowed {
				summary = "Would let " + named + " connect"
			}
			return f.Printer().DryRun(summary, mcpAppCall{
				Method: "PATCH", Path: "/v2/org/mcp-apps/" + app.ID, Body: api.McpAppInput{Allowed: allowed}})
		}
		if !allowed {
			if err := f.confirm(yes, "Block "+named+"? Every agent session it started in your organization ends at once."); err != nil {
				return err
			}
		}
		changed, err := client.SetMcpAppAllowed(cmd.Context(), app.ID, allowed)
		if err != nil {
			return mcpAppFail(err)
		}
		return f.Printer().Print(toMcpAppChangeOut(changed), mcpAppChangedView)
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// mcpAppCall is the call a dry run would make.
type mcpAppCall struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   api.McpAppInput `json:"body"`
}

// mcpAppFail is ownerFail for the switch of a chat app. The message stays
// the server's. A 403 with no next step of its own is about the person,
// who is no admin, so it gets one.
func mcpAppFail(err error) error {
	fail := ownerFail(err)
	if ce, ok := errors.AsType[*cliError](fail); ok && ce.exit == exitcode.Forbidden && ce.action == "" {
		ce.action = "only an admin can change which chat apps may connect: ask an admin of your organization"
	}
	return fail
}
