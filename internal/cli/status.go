package cli

import (
	"context"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/output"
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
	// Signup is the account this machine signed up for, with the claim
	// link for its person while it is unclaimed.
	Signup *signupOut `json:"signup,omitempty"`
}

var statusView = output.Detail(
	output.Column{Title: "Session", Key: "name"},
	output.Column{Title: "Session id", Key: "session_id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Gateway", Key: "gateway"},
	output.Column{Title: "Ends", Key: "expires_at", Time: true},
	output.Column{Title: "Token", Key: "token_source"},
)

// heldStatusView is how status reads with a session token held here.
var heldStatusView = statusView.Footer(func(v any, st output.Style) string {
	r, _ := v.(statusResult)
	return r.Signup.text(st)
})

// sessionStatusView is how status reads with a sign-in.
var sessionStatusView = statusView.Footer(func(v any, st output.Style) string {
	r, _ := v.(statusResult)
	until := ""
	if r.ExpiresAt != nil {
		until = *r.ExpiresAt
		if t, err := time.Parse(time.RFC3339, until); err == nil {
			until = t.Local().Format("15:04 on Jan 2")
		}
	}
	return st.Dim("This is your sign-in, using vault "+quote(output.Clean(r.VaultName))+" until "+until+".") + "\n" + r.Signup.text(st)
})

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
	view, src := heldStatusView, string(a.source)
	if a.session != nil {
		expires := a.session.ExpiresAt.UTC().Format(time.RFC3339)
		self.ExpiresAt, view, src = &expires, sessionStatusView, signInTokenSource
	}
	return f.Printer().Print(statusResult{
		Connected: true,
		SessionID: self.ID,
		Name:      self.Name,
		VaultID:   self.Vault.ID,
		VaultName: self.Vault.Name,
		ExpiresAt: self.ExpiresAt,
		Gateway:   self.Gateway.Scheme + "://" + self.Gateway.Address,
		Token:     src,
		Signup:    signup,
	}, view)
}
