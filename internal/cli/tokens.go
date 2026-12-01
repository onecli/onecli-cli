package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var tokensTable = output.Table(
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Provider", Key: "provider"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
).Empty("No live connect tokens. Make one: onecli tokens create --vault <vault>")

// createdTokenView shows the token once, with the two ways to use it.
var createdTokenView = output.Message(func(t createdTokenOut, st output.Style) string {
	var b strings.Builder
	b.WriteString(st.Success("Made a connect token for vault "+t.VaultID) + st.Dim(", used once, expires "+t.ExpiresAt) + "\n\n")
	b.WriteString("Run this where the agent runs:\n  " + st.Cyan(t.ConnectCommand) + "\n\n")
	b.WriteString("Or, where onecli is not installed yet:\n  " + st.Cyan(t.InstallCommand) + "\n\n")
	b.WriteString(st.Dim("The token is shown only now. Anyone who holds it can connect one agent to this vault until it is used or expires.") + "\n")
	return b.String()
})

func newTokensCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("tokens", "Make one-use connect tokens")
	cmd.Long = `Make, list and revoke connect tokens. A connect token lets one agent
connect to a vault, once, before it expires: run 'onecli connect <token>'
where the agent runs.`
	cmd.Example = `  onecli tokens create --vault Production
  onecli tokens list --vault Production`
	cmd.AddCommand(newTokensCreateCmd(f), newTokensListCmd(f), newTokensRevokeCmd(f))
	return cmd
}

// tokenOptions are `tokens create`, and `manager tokens create`.
type tokenOptions struct {
	Vault     string
	Name      string
	Provider  string
	ExpiresIn time.Duration
	DryRun    bool
}

// addTokenFlags adds the flags of `tokens create`.
func addTokenFlags(cmd *cobra.Command, o *tokenOptions, vaultUsage string) {
	fl := cmd.Flags()
	fl.StringVar(&o.Vault, "vault", "", vaultUsage)
	_ = cmd.MarkFlagRequired("vault")
	fl.StringVar(&o.Name, "name", "", "The `name` the agent connecting with it gets")
	fl.StringVar(&o.Provider, "provider", "", "A provider `label` fixed on the token")
	fl.DurationVar(&o.ExpiresIn, "expires-in", 15*time.Minute, "How long the token lasts: whole minutes, 1m to 60m")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show the request that would be sent, without making a token")
}

func newTokensCreateCmd(f *Factory) *cobra.Command {
	o := &tokenOptions{}
	cmd := &cobra.Command{
		Use:   "create --vault <vault>",
		Short: "Make a one-use connect token",
		Long: `Make a connect token for a vault, and print the command that connects an
agent with it. The token is shown only now: it is the one secret this CLI
prints, so share it only with the agent it is for. It works once, and
expires after --expires-in.
` + vaultArgHelp,
		Example: `  onecli tokens create --vault Production
  onecli tokens create --vault Production --name "Release bot" --expires-in 5m
  onecli tokens create --vault Production --fields connect_command`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := f.createToken(cmd.Context(), o, true)
			if err != nil || res == nil {
				return err
			}
			return f.Printer().Print(*res, createdTokenView)
		},
	}
	addTokenFlags(cmd, o, "The `vault` the agent connects to (id, name or slug)")
	return cmd
}

// createToken makes a connect token. With --dry-run it prints the request
// instead, and returns no token. byName lets --vault be a name; the 3.2
// alias takes an id only.
func (f *Factory) createToken(ctx context.Context, o *tokenOptions, byName bool) (*createdTokenOut, error) {
	if !byName {
		if err := checkID(o.Vault); err != nil {
			return nil, err
		}
	}
	if err := checkAgentName(o.Name); err != nil {
		return nil, err
	}
	if err := checkLabel("provider", o.Provider); err != nil {
		return nil, err
	}
	if o.ExpiresIn < time.Minute || o.ExpiresIn > time.Hour || o.ExpiresIn%time.Minute != 0 {
		return nil, validationErr("--expires-in must be a whole number of minutes from 1m to 60m")
	}
	client, err := f.ownerClient()
	if err != nil {
		return nil, err
	}
	vaultID := o.Vault
	if byName {
		if vaultID, err = resolveVaultID(ctx, client, o.Vault); err != nil {
			return nil, err
		}
	}
	in := api.NewConnectToken{ExpiresInMinutes: int(o.ExpiresIn / time.Minute), Name: o.Name, Provider: o.Provider}
	if o.DryRun {
		return nil, f.Printer().DryRun("Would create a one-use connect token", map[string]any{
			"method": "POST", "path": "/v2/vaults/" + vaultID + "/connect-tokens", "body": in})
	}
	// Check where the install command points before a token that is shown
	// once is made.
	host := strings.TrimRight(f.APIHost(), "/")
	if !agentenv.ValidAPIHost(host) {
		return nil, validationErr("invalid API host for an install command")
	}
	res, err := client.CreateConnectToken(ctx, vaultID, in)
	if err != nil {
		return nil, ownerFail(err)
	}
	if !agentenv.ValidConnectToken(res.Token) {
		return nil, errors.New("the server returned an invalid connect token")
	}
	return &createdTokenOut{
		tokenOut:       toTokenOut(res.ConnectToken),
		ConnectToken:   res.Token,
		ConnectCommand: "onecli connect " + res.Token,
		InstallCommand: "curl -fsSL " + host + "/v1/install/connect | sh -s -- " + res.Token,
	}, nil
}

func newTokensListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:     "list --vault <vault>",
		Aliases: []string{"ls"},
		Short:   "List a vault's live connect tokens",
		Long:    "List the connect tokens of a vault that are not used or expired yet.\nNever their values.\n" + vaultArgHelp,
		Example: `  onecli tokens list --vault Production`,
		Args:    exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			id, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			tokens, err := client.ConnectTokens(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(tokens, toTokenOut), tokensTable)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` whose tokens to list")
	return cmd
}

func newTokensRevokeCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "revoke <token> --vault <vault>",
		Short:   "Revoke a connect token",
		Long:    "Revoke a connect token that is not used yet: no agent can connect with it.\n" + vaultArgHelp,
		Example: `  onecli tokens revoke ctk_123 --vault Production`,
		Args:    exactArgs("<token>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaultID, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would revoke the connect token", map[string]any{
					"method": "DELETE", "path": "/v2/vaults/" + vaultID + "/connect-tokens/" + id})
			}
			if err := client.RevokeConnectToken(cmd.Context(), vaultID, id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Revoked connect token"))
		},
	}
	addVaultFlag(cmd, &vault, "The token's `vault`")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
