package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var keysTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Made via", Key: "created_via"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No API keys. Sign in to get one for this computer: onecli login")

var keyDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Permissions", Key: "permissions"},
	output.Column{Title: "Made via", Key: "created_via"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

// keysLong says why there is no `keys create`.
const keysLong = `See and revoke your API keys: the keys that manage OneCLI as you. Never
a key's value: it is shown once, when the key is made, and never again.
'onecli login' makes one for this computer. Other keys are made in the
dashboard, in Settings > API keys.

An auth key (oc_auth_...) is another thing: it belongs to an identity and
only starts agent sessions. See 'onecli identities keys'.`

func newKeysCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("keys", "See and revoke your API keys")
	cmd.Long = keysLong
	cmd.Example = `  onecli keys list
  onecli keys revoke <key>`
	cmd.AddCommand(newKeysListCmd(f), newKeysGetCmd(f), newKeysRevokeCmd(f))
	return cmd
}

func newKeysListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List your API keys",
		Example: `  onecli keys list
  onecli keys list --fields id,name,last_used_at`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			keys, err := client.Keys(cmd.Context())
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(keys, toKeyOut), keysTable)
		},
	}
}

func newKeysGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "get <key>",
		Short:   "Show one API key",
		Example: `  onecli keys get <key>`,
		Args:    exactArgs("<key>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			k, err := client.Key(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toKeyOut(k), keyDetail)
		},
	}
}

func newKeysRevokeCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "revoke <key>",
		Short: "Revoke an API key",
		Long: `Revoke an API key for good: every call made with it fails from now on.
Use it to cut off a leaked key. Revoking the key this computer uses stops
it managing: 'onecli login' gets a new one.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli keys revoke <key>
  onecli keys revoke <key> --yes`,
		Args: exactArgs("<key>"),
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
				return f.Printer().DryRun("Would revoke the key", map[string]any{"method": "DELETE", "path": "/v2/keys/" + id})
			}
			if err := f.confirmNamed(yes, "Revoke", "key", id, "Every call made with it fails from now on.", func() (string, error) {
				k, err := client.Key(cmd.Context(), id)
				return k.Name, err
			}); err != nil {
				return err
			}
			if err := client.RevokeKey(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Revoked key"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// makeKeyAction is the next step wherever the CLI cannot make a key itself.
const makeKeyAction = "run 'onecli login' (keys for this computer), or make an API key in the dashboard, in Settings > API keys"

// makeAuthKeyAction is that step for an identity's auth key.
const makeAuthKeyAction = "make a new auth key for the identity: onecli identities keys create <identity> --name <name>, " +
	"or in the dashboard, on the vault's Identities page"
