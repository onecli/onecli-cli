package cli

import (
	"strconv"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var keysTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Made via", Key: "created_via"},
	output.Column{Title: "Auth keys", Key: "auth_key_count"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No API keys. Make one in the dashboard, in Settings > API keys")

var keyDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Permissions", Key: "permissions"},
	output.Column{Title: "Made via", Key: "created_via"},
	output.Column{Title: "Auth keys", Key: "auth_key_count"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Expires", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

// keysLong says why there is no `keys create`.
const keysLong = `See and revoke your API keys: the keys that manage OneCLI as you. Never
a key's value: it is shown once, when the key is made, and never again.
API keys are made in the dashboard, in Settings > API keys. 'onecli login'
makes none: it stores a device key (see 'onecli devices').

An auth key (oc_auth_...) is another thing: it belongs to a machine
identity and only starts agent sessions. See 'onecli machines keys'.`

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
		Long: `List your API keys. Auth keys (auth_key_count) is how many live auth keys
of machines each one made: they keep working when the key is revoked,
unless 'onecli keys revoke' is told --revoke-auth-keys.`,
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
	var yes, dryRun, revokeAuthKeys bool
	cmd := &cobra.Command{
		Use:   "revoke <key>",
		Short: "Revoke an API key",
		Long: `Revoke an API key for good: every call made with it fails from now on,
and the agent sessions it started end. Use it to cut off a leaked key.
A device key is not an API key: sign a device out with 'onecli devices
sign-out'.

The auth keys the key made for machines ('onecli machines
create', 'onecli machines keys create') are left on: they keep starting agent
sessions. --revoke-auth-keys revokes them with it, which is what to do
for a leaked key. The agent sessions those auth keys started go on either
way: end them with 'onecli sessions end', or pause the machine. The
answer counts both: auth_keys_revoked and auth_keys_left_on.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli keys revoke <key>
  onecli keys revoke <key> --revoke-auth-keys --yes
  onecli keys revoke <key> --dry-run`,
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
				return f.Printer().DryRun("Would revoke the key", map[string]any{"method": "DELETE", "path": api.RevokeKeyPath(id, revokeAuthKeys)})
			}
			// Read first: the count of the auth keys it made is gone
			// with the key.
			key, err := client.Key(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			outcome := "Every call made with it fails from now on."
			switch {
			case key.AuthKeyCount > 0 && revokeAuthKeys:
				outcome += " " + authKeysItMade(key.AuthKeyCount) + " revoked too."
			case key.AuthKeyCount > 0:
				outcome += " " + authKeysItMade(key.AuthKeyCount) + " left on (--revoke-auth-keys revokes them too)."
			}
			if err := f.confirmNamed(yes, "Revoke", "key", id, outcome, func() (string, error) { return key.Name, nil }); err != nil {
				return err
			}
			if err := client.RevokeKey(cmd.Context(), id, revokeAuthKeys); err != nil {
				return ownerFail(err)
			}
			res := revokedKeyOut{deletedOut: deletedOut{ID: id, Deleted: true}}
			if revokeAuthKeys {
				res.AuthKeysRevoked = key.AuthKeyCount
			} else {
				res.AuthKeysLeftOn = key.AuthKeyCount
			}
			return f.Printer().Print(res, revokedKeyView)
		},
	}
	cmd.Flags().BoolVar(&revokeAuthKeys, "revoke-auth-keys", false, "Also revoke the auth keys this key made for machines")
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// authKeysItMade says "The 2 auth keys it made are", for a sentence
// that goes on with what happens to them.
func authKeysItMade(n int) string {
	if n == 1 {
		return "The 1 auth key it made is"
	}
	return "The " + strconv.Itoa(n) + " auth keys it made are"
}

var revokedKeyView = output.Message(func(r revokedKeyOut, st output.Style) string {
	text := st.Success("Revoked key "+r.ID) + "\n"
	switch {
	case r.AuthKeysRevoked > 0:
		text += st.Dim(authKeysItMade(r.AuthKeysRevoked)+" revoked too. The agent sessions they started go on: see 'onecli sessions list'.") + "\n"
	case r.AuthKeysLeftOn > 0:
		text += st.Yellow(authKeysItMade(r.AuthKeysLeftOn)+" left on, and keep starting agent sessions. To revoke one: find its machine with "+
			"'onecli machines list --vault <vault>', then 'onecli machines keys list <machine>' and "+
			"'onecli machines keys revoke <machine> <key>'.") + "\n"
	}
	return text
})

// makeKeyAction is the next step wherever the CLI cannot make a key itself.
const makeKeyAction = "run 'onecli login' (a device key for this device), or make an API key in the dashboard, in Settings > API keys"

// makeAuthKeyAction is that step for a machine's auth key.
const makeAuthKeyAction = "make a new auth key for the machine: onecli machines keys create <machine> --name <name>, " +
	"or in the dashboard, on the vault's machines"
