package cli

// `onecli start`: the quick form of `onecli sessions create`.

import "github.com/spf13/cobra"

func newStartCmd(f *Factory) *cobra.Command {
	o := &createSessionOptions{f: f, pickVault: true}
	cmd := &cobra.Command{
		Use:   "start --services <services>",
		Short: "Start an agent session for another place and print its token",
		Long: `The quick way to start an agent session for another place (a sandbox,
a server, CI): it prints the session's token once, and the lines to run
there. It is 'onecli sessions create' with the vault you use.

The vault is --vault, else ONECLI_VAULT, the nearest .onecli.json, the
default from 'onecli vaults use', or the only vault your key can use.
With several, a person at a terminal picks one, and anyone else is told
to name one. It says on stderr which vault it took.

--services says what the session can use, and there is no default:
  --services all              every service the vault has now
  --services github,Stripe    these ones

The session lasts one hour unless --for or --no-expiry says otherwise.
Running the command twice starts two sessions. Its other flags are the
ones of 'onecli sessions create'.

On your own computer you need no token: 'onecli run -- claude' starts a
session for that run and ends it when the command exits.
` + vaultArgHelp + "\n" + serviceArgHelp,
		Example: `  onecli start --services all
  onecli start --services github,Stripe --for 7d --name "Release bot"
  onecli start --vault Production --services github

  # Only the token, for a script
  onecli start --services all --fields token`,
		Args: exactArgs(),
		RunE: o.runE,
	}
	cmd.Flags().StringVar(&o.Vault, "vault", "", "The `vault` the session is on (id, name or slug; unset: the vault you use)")
	o.addFlags(cmd)
	return cmd
}
