package cli

import (
	"context"
	"regexp"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// statusResult is what `onecli status` prints.
type statusResult struct {
	Connected bool    `json:"connected"`
	SessionID string  `json:"session_id"`
	Name      string  `json:"name"`
	VaultID   string  `json:"vault_id"`
	VaultName string  `json:"vault_name"`
	ExpiresAt *string `json:"expires_at"`
	Gateway   string  `json:"gateway"`
	Token     string  `json:"token_source"`
	// ApproveURL is the page where the session's person approves or denies
	// a call the gateway holds. An older API sends none.
	ApproveURL string `json:"approve_url,omitempty"`
	// Signup is the account this machine signed up for, with the claim
	// link for its person while it is unclaimed.
	Signup *signupOut `json:"signup,omitempty"`
}

// statusView is how status reads at a terminal. The approve row is there
// only when the API sent the link: an older API sends none.
func statusView(r statusResult) output.DetailView {
	lines := []output.Column{
		{Title: "Session", Key: "name"},
		{Title: "Session id", Key: "session_id"},
		{Title: "Vault", Key: "vault_name"},
		{Title: "Vault id", Key: "vault_id"},
		{Title: "Gateway", Key: "gateway"},
		{Title: "Ends", Key: "expires_at", Time: true},
		{Title: "Token", Key: "token_source"},
	}
	if r.ApproveURL != "" {
		lines = append(lines, output.Column{Title: "Approve at", Key: "approve_url"})
	}
	return output.Detail(lines...)
}

// approveLinkShape is a link a person can open and an agent can hand to a
// command as it is: http or https, a host with or without a port, then a
// path and a query of letters, digits and / ? = . _ - alone. The API builds
// the link from its own address and two ids, which need nothing more. A
// character a shell acts on ($, a backtick, a quote, &, %, a space) is
// not in it, nor a name before the host, nor a character a terminal hides
// or reorders. Which page the path names is the API's to say: it is not
// checked here, so the page can move without a new CLI.
var approveLinkShape = regexp.MustCompile(
	`^(?i:https?)://([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?/[A-Za-z0-9/?=._-]*$`)

// approveLink is the approve link the API sent, when it has that shape.
// Anything else is not shown, in JSON or at a terminal: the skill has an
// agent open this link in its person's browser.
func approveLink(sent string) string {
	if !approveLinkShape.MatchString(sent) || validate.URL(sent) != nil {
		return ""
	}
	return sent
}

// heldStatusFooter ends status with a session token held here.
func heldStatusFooter(v any, st output.Style) string {
	r, _ := v.(statusResult)
	return r.Signup.text(st)
}

// sessionStatusFooter ends status with a sign-in.
func sessionStatusFooter(v any, st output.Style) string {
	r, _ := v.(statusResult)
	until := ""
	if r.ExpiresAt != nil {
		until = *r.ExpiresAt
		if t, err := time.Parse(time.RFC3339, until); err == nil {
			until = t.Local().Format("15:04 on Jan 2")
		}
	}
	return st.Dim("This is your sign-in, using vault "+quote(output.Clean(r.VaultName))+" until "+until+".") + "\n" + r.Signup.text(st)
}

// signInTokenSource is status's token_source with a sign-in.
const signInTokenSource = "sign-in"

func newStatusCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show this agent session",
		Long: `Show the agent session this place holds: its name, its vault and when it
ends. It reads the token from ONECLI_AGENT_TOKEN, else agent.env.

Signed in with 'onecli login' and no session token here (or with
--vault or ONECLI_VAULT), it shows the session your sign-in uses
and until when.

approve_url is the page where your person approves or denies a call the
gateway holds.

After 'onecli signup' it also shows how the account stands: unclaimed
with the claim link and the code for your person, opened once they
opened the link, or claimed, by whom, and each service you asked for as
connected or waiting.`,
		Example: `  onecli status
  onecli status --vault Production
  onecli status --fields vault_id`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runStatus(cmd.Context(), f, vault)
		},
	}
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

func runStatus(ctx context.Context, f *Factory, vault string) error {
	signup, ended := f.signupInFull(ctx)
	if ended != nil {
		// An account that ended fails status when its key is the way to
		// the session. A session held here comes first, as on any machine:
		// it is shown, and the line on stderr says the account ended.
		if way, _ := f.sessionWayFor(vault); way == waySignIn {
			return ended
		}
	}
	a, err := f.sessionAccessFor(ctx, vault, true)
	if err != nil {
		return err
	}
	self, err := a.client.Me(ctx, a.token)
	if err != nil {
		return sessionFail(err)
	}
	footer, src := heldStatusFooter, string(a.source)
	if a.session != nil {
		expires := a.session.ExpiresAt.UTC().Format(time.RFC3339)
		self.ExpiresAt, footer, src = &expires, sessionStatusFooter, signInTokenSource
	}
	res := statusResult{
		Connected:  true,
		SessionID:  self.ID,
		Name:       self.Name,
		VaultID:    self.Vault.ID,
		VaultName:  self.Vault.Name,
		ExpiresAt:  self.ExpiresAt,
		Gateway:    self.Gateway.Scheme + "://" + self.Gateway.Address,
		Token:      src,
		ApproveURL: approveLink(self.ApproveURL),
		Signup:     signup,
	}
	return f.Printer().Print(res, statusView(res).Footer(footer))
}
