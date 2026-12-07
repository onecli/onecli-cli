package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/onecli/onecli-cli/v3/internal/vaultsession"
	"github.com/spf13/cobra"
)

// statusResult is what `onecli status` prints.
type statusResult struct {
	Connected  bool    `json:"connected"`
	AgentID    string  `json:"agent_id"`
	Name       string  `json:"name"`
	VaultID    string  `json:"vault_id"`
	VaultName  string  `json:"vault_name"`
	Runtime    *string `json:"runtime"`
	ExpiresAt  *string `json:"expires_at"`
	Gateway    string  `json:"gateway"`
	Credential string  `json:"credential_source"`
}

var statusView = output.Detail(
	output.Column{Title: "Agent", Key: "name"},
	output.Column{Title: "Agent id", Key: "agent_id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Gateway", Key: "gateway"},
	output.Column{Title: "Runtime", Key: "runtime"},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Credential", Key: "credential_source"},
)

// sessionStatusView is how status reads in a vault session.
var sessionStatusView = statusView.Footer(func(v any, st output.Style) string {
	r, _ := v.(statusResult)
	until := ""
	if r.ExpiresAt != nil {
		until = *r.ExpiresAt
		if t, err := time.Parse(time.RFC3339, until); err == nil {
			until = t.Local().Format("15:04 on Jan 2")
		}
	}
	return st.Dim("This is your sign-in, using vault "+quote(output.Clean(r.VaultName))+" until "+until+".") + "\n"
})

// sessionCredentialSource is status's credential_source in a session.
const sessionCredentialSource = "sign-in"

func newStatusCmd(f *Factory) *cobra.Command {
	var quiet, vault string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show this agent's connection",
		Long: `Show whether this agent is connected, as which agent, and to which vault.
It reads the credential from ONECLI_AGENT_CREDENTIAL, else agent.env.

Signed in with 'onecli login' and no agent credential here (or with
--vault or ONECLI_VAULT), it shows the vault session your sign-in uses
and until when.`,
		Example: `  onecli status
  onecli status --vault Production
  onecli status --fields vault_id`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runStatus(cmd.Context(), f, vault, quiet)
		},
	}
	addQuietFlag(cmd, &quiet)
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

// agentAccess is what an agent command calls the agent routes with: this
// agent's own credential, or a vault session's.
type agentAccess struct {
	client *agentapi.Client
	cred   string
	// source says where an agent credential was read; "" in a session.
	source agentenv.Source
	// session is set in a vault session.
	session *vaultsession.Session
}

// agentAccessFor resolves how an agent command calls the agent routes
// (see useSession).
func (f *Factory) agentAccessFor(ctx context.Context, vaultFlag string) (agentAccess, error) {
	session, err := f.useSession(vaultFlag)
	if err != nil {
		return agentAccess{}, err
	}
	if session {
		_, sess, err := f.openSession(ctx, vaultFlag)
		if err != nil {
			return agentAccess{}, err
		}
		return agentAccess{client: agentapi.New(f.APIHost()), cred: sess.Credential, session: &sess}, nil
	}
	cred, _, src, err := agentCredentialFrom()
	if err != nil {
		return agentAccess{}, err
	}
	return agentAccess{client: f.AgentAPI(), cred: cred, source: src}, nil
}

func runStatus(ctx context.Context, f *Factory, vault, quiet string) error {
	a, err := f.agentAccessFor(ctx, vault)
	if err != nil {
		return err
	}
	self, err := a.client.Me(ctx, a.cred)
	if err != nil {
		return agentFail(err)
	}
	view, src := statusView, string(a.source)
	if a.session != nil {
		expires := a.session.ExpiresAt.UTC().Format(time.RFC3339)
		self.ExpiresAt, view, src = &expires, sessionStatusView, sessionCredentialSource
	}
	return f.print(statusResult{
		Connected:  true,
		AgentID:    self.ID,
		Name:       self.Name,
		VaultID:    self.Vault.ID,
		VaultName:  self.Vault.Name,
		Runtime:    self.Runtime,
		ExpiresAt:  self.ExpiresAt,
		Gateway:    self.Gateway.Scheme + "://" + self.Gateway.Address,
		Credential: src,
	}, view, quiet)
}

var agentItemsView = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Service", Key: "service"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "Allows", Key: "allows"},
	output.Column{Title: "Approval", Key: "needsApproval"},
	output.Column{Title: "State", Key: "state"},
).Empty("Nothing to use yet. Ask your person for one: onecli request <service>")

func newItemsCmd(f *Factory) *cobra.Command {
	var quiet, vault string
	cmd := &cobra.Command{
		Use:   "items",
		Short: "List what this agent can use",
		Long: `List the apps and keys in this agent's vault that it may use, and the hosts
each one is for. Never a value: the gateway adds it to the call. The id is
the one 'onecli exec --item' takes.

Signed in with 'onecli login', it lists what your vault session may use.`,
		Example: `  onecli items
  onecli items --vault Production
  onecli items --fields name,hosts`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := f.agentAccessFor(cmd.Context(), vault)
			if err != nil {
				return err
			}
			items, err := a.client.Items(cmd.Context(), a.cred)
			if err != nil {
				return agentFail(err)
			}
			return f.print(items, agentItemsView, quiet)
		},
	}
	addQuietFlag(cmd, &quiet)
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

// checkMethodOK mirrors the server's rule: 1 to 16 letters.
func checkMethodOK(m string) bool {
	if m == "" || len(m) > 16 {
		return false
	}
	for _, r := range m {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') {
			return false
		}
	}
	return true
}

var checkView = output.Message(func(c agentapi.Check, st output.Style) string {
	decision := c.Decision
	switch decision {
	case "allowed":
		decision = st.Green(decision)
	case "needs_approval", "no_item":
		decision = st.Yellow(decision)
	default:
		decision = st.Red(decision)
	}
	var b strings.Builder
	b.WriteString(st.Bold("Decision:") + " " + decision + "\n")
	if c.Reason != "" {
		b.WriteString(st.Dim("Reason:  ") + " " + c.Reason + "\n")
	}
	if c.Item != nil {
		b.WriteString(st.Dim("Item:    ") + " " + c.Item.ID + "\n")
	}
	if c.Rule != nil {
		b.WriteString(st.Dim("Rule:    ") + " " + c.Rule.Name + "\n")
	}
	return b.String()
})

func newCheckCmd(f *Factory) *cobra.Command {
	var quiet, vault string
	cmd := &cobra.Command{
		Use:   "check <method> <url>",
		Short: "Ask what a call would do, without sending it",
		Long: "Ask the gateway what would happen to one call: allowed, held for your\n" +
			"person's approval, or refused, and by which rule. Nothing is sent.\n" +
			"An unknown answer is never an allow: the command then fails.\n\n" +
			"Signed in with 'onecli login', it asks for your vault session.",
		Example: `  onecli check GET https://api.github.com/user
  onecli check GET https://api.github.com/user --vault Production
  onecli check POST https://api.stripe.com/v1/refunds --fields decision,reason`,
		Args: exactArgs("<method>", "<url>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCheck(cmd.Context(), f, args[0], args[1], vault, quiet)
		},
	}
	addQuietFlag(cmd, &quiet)
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

func runCheck(ctx context.Context, f *Factory, method, rawURL, vault, quiet string) error {
	if !checkMethodOK(method) {
		return validationErr("invalid method: use an HTTP method, for example GET")
	}
	if err := validate.URL(rawURL); err != nil {
		return validationErr("invalid url: " + err.Error())
	}
	if len(rawURL) > 8192 {
		return validationErr("invalid url: longer than 8192 characters")
	}
	a, err := f.agentAccessFor(ctx, vault)
	if err != nil {
		return err
	}
	res, err := a.client.CheckCall(ctx, a.cred, strings.ToUpper(method), rawURL)
	if errors.Is(err, agentapi.ErrUnknown) {
		// Print the answer, and still fail: unknown is never allowed.
		_ = f.print(res, checkView, quiet)
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: res.Reason,
			action: "the real call still decides; try the check again later"}
	}
	if err != nil {
		var e *agentapi.Error
		if errors.As(err, &e) && e.StatusCode == http.StatusUnprocessableEntity {
			return validationErr(e.Message)
		}
		return agentFail(err)
	}
	return f.print(res, checkView, quiet)
}
