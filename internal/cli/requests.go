package cli

import (
	"errors"
	"net/url"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var requestsTable = output.Table(
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Session", Key: "session_name"},
	output.Column{Title: "Asks for", Key: "asks"},
	output.Column{Title: "Reason", Key: "reason"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Asked", Key: "created_at", Time: true},
	output.Column{Title: "Open until", Key: "expires_at", Time: true},
).Empty("Nothing waits for your answer.")

func newRequestsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("requests", "Answer what agent sessions ask for")
	cmd.Long = `See and answer access requests. A live agent session asks a person for one
more service, or for more time ('onecli request', where the agent runs).
Allowing adds the service to the session, or moves its end date forward.
Denying changes nothing.

An API key lists and answers requests only when it has the approve
permission. The key 'onecli login' stores does not: answer in the
dashboard, or set ONECLI_API_KEY to a key that has it.`
	cmd.Example = `  onecli requests list
  onecli requests allow <request>
  onecli requests deny <request>`
	cmd.AddCommand(newRequestsListCmd(f), newRequestsDecideCmd(f, true), newRequestsDecideCmd(f, false))
	return cmd
}

func newRequestsListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the requests that wait for an answer",
		Long:  "List what agent sessions asked for on the vaults you can use.\n" + vaultArgHelp,
		Example: `  onecli requests list
  onecli requests list --vault Production --fields id,session_name,asks`,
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
			// With no status the server lists answered requests too.
			q.Set("status", "pending")
			requests, err := client.AccessRequests(cmd.Context(), q)
			if err != nil {
				return needsApprove(ownerFail(err))
			}
			return f.Printer().Print(mapRows(requests, toAccessRequestOut), requestsTable)
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "Only requests on this `vault` (id, name or slug)")
	return cmd
}

// actionApprove is the next step when a key may not see or answer what
// waits on a person. A key that manages cannot answer for one.
const actionApprove = "access requests are read and answered by a person: answer in the dashboard, " +
	"or set ONECLI_API_KEY to an API key that has the approve permission"

// needsApprove adds that step to a 403 on an access request.
func needsApprove(err error) error {
	if ce, ok := errors.AsType[*cliError](err); ok && ce.code == exitcode.CodeForbidden && ce.action == "" {
		ce.action = actionApprove
	}
	return err
}

// answeredOnce adds the next step to the refusal of a second answer: a
// request is answered once, and one that ran out or whose session is over
// cannot be answered at all.
func answeredOnce(err error) error {
	if ce, ok := errors.AsType[*cliError](err); ok && ce.code == exitcode.CodeConflict && ce.action == "" {
		ce.action = "it was answered already, it ran out, or its session is over: see 'onecli requests list'"
	}
	return err
}

// newRequestsDecideCmd is `requests allow` (allow) or `requests deny`.
func newRequestsDecideCmd(f *Factory, allow bool) *cobra.Command {
	var service string
	var dryRun bool
	use, decision, done := "deny", "deny", "Denied"
	short := "Deny an access request"
	long := "Deny an access request: nothing changes for the session, and its agent\nis told."
	example := "  onecli requests deny <request>"
	if allow {
		use, decision, done = "allow", "allow", "Allowed"
		short = "Allow an access request"
		long = `Allow an access request: the service is added to the session, or its end
date moves forward by the time asked for.

When the session asked for an app or a host the vault has no service for,
add the service to the vault first, then name it with --service.
` + serviceArgHelp
		example = "  onecli requests allow <request>\n  onecli requests allow <request> --service github"
	}
	cmd := &cobra.Command{
		Use:     use + " <request>",
		Short:   short,
		Long:    long,
		Example: example,
		Args:    exactArgs("<request>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			if err := refuseEmpty(cmd, "service"); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			d := api.Decision{Decision: decision}
			if service != "" {
				req, err := client.AccessRequest(cmd.Context(), id)
				if err != nil {
					return needsApprove(ownerFail(err))
				}
				sv, err := resolveService(cmd.Context(), client, req.VaultID, service)
				if err != nil {
					return err
				}
				d.ServiceID = sv.ID
			}
			if dryRun {
				return f.Printer().DryRun("Would answer the access request", map[string]any{
					"method": "PATCH", "path": "/v2/access-requests/" + id, "body": d})
			}
			req, err := client.DecideAccessRequest(cmd.Context(), id, d)
			if err != nil {
				return answeredOnce(needsApprove(ownerFail(err)))
			}
			return f.Printer().Print(toAccessRequestOut(req), output.Message(func(r accessRequestOut, st output.Style) string {
				return st.Success(done+" request "+r.ID+" of session "+quote(output.Clean(r.SessionName))+": "+output.Clean(r.Asks)) + "\n"
			}))
		},
	}
	if allow {
		cmd.Flags().StringVar(&service, "service", "", "The `service` to add, when the request named an app or a host")
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
