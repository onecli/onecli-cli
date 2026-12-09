package cli

import (
	"context"
	"maps"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// logoutOut is the answer of logout. SessionsNotEnded are the sign-in's
// agent sessions whose end OneCLI did not confirm (it could not be
// reached, say): they are not over yet.
type logoutOut struct {
	Status           string   `json:"status"`
	SessionsNotEnded []string `json:"sessions_not_ended"`
}

func newLogoutCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign this computer out and turn off the keys login made",
		Long: `Sign this computer out, in three steps:

  1. End the agent sessions your sign-in's commands shared here
     ('onecli exec' and the like).
  2. Turn off the stored keys that 'onecli login' made, at the API that
     made them, so a copy of them works nowhere. A key you stored
     yourself (--auth-key -, --api-key -) may be in use somewhere else:
     it is only removed from this computer, and stays valid.
  3. Remove the keys and the identity's id from this computer.

Agent sessions this computer's identity started for other places with
'onecli sessions create' go on: they belong to the identity, which stays
in the dashboard until you remove it there. Sessions started with an API
key that is turned off end with that key.

A key in ONECLI_AUTH_KEY or ONECLI_API_KEY is not stored, so it is not
turned off: unset the variable.`,
		Example: `  onecli logout`,
		Args:    exactArgs(),
		RunE:    func(cmd *cobra.Command, _ []string) error { return f.logout(cmd.Context()) },
	}
}

// logout ends the sessions the sign-in's commands shared, while the keys
// can still end them, turns off the stored keys onecli login made, then
// deletes what is stored. Nothing stored is not an error.
func (f *Factory) logout(ctx context.Context) error {
	store, err := auth.Default()
	if err != nil {
		return err
	}
	// The stored sign-in, also when another API is named for this run:
	// its sessions are ended at the APIs that started them, and its keys
	// turned off at the API that made them.
	stored, _ := store.Stored()
	enders := sessionEnders(stored)
	// A key the environment holds started shared sessions too.
	maps.Copy(enders, sessionEnders(f.SignIn()))
	notEnded := f.endStoredSessions(ctx, enders)
	// A key the server refuses to turn off was not made by onecli login,
	// or is off already: it is removed all the same.
	if host := store.StoredAPIHost(); host != "" {
		f.retireKeys(ctx, host, stored)
	}
	// Only the sign-in that was just turned off is removed. One stored
	// meanwhile, by a sign-in that finished in another terminal, is live
	// and stays.
	removed, err := store.Remove(stored)
	if err != nil {
		return err
	}
	if !removed {
		f.Printer().Warn("this computer was signed in again while it signed out: that sign-in was left as it is. Run 'onecli logout' again to remove it.")
	}
	if notEnded == nil {
		notEnded = []string{}
	}
	return f.Printer().Print(logoutOut{Status: "ok", SessionsNotEnded: notEnded}, output.Message(func(r logoutOut, st output.Style) string {
		if len(r.SessionsNotEnded) == 0 {
			return st.Success("Signed out: the keys were removed from this computer, and your sign-in's agent sessions ended") + "\n"
		}
		return st.Success("Signed out: the keys were removed from this computer") + "\n" +
			st.Yellow("Not ended: "+plural(len(r.SessionsNotEnded), "agent session")+" of your sign-in ("+strings.Join(r.SessionsNotEnded, ", ")+
				"). OneCLI did not confirm the end. They end by themselves within the hour. To end them now, sign in again and run 'onecli sessions end <session>'.") + "\n"
	}))
}
