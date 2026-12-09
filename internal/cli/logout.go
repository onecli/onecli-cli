package cli

import (
	"context"
	"maps"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// logoutOut is the answer of logout. SessionsNotEnded are the sign-in's
// agent sessions whose end OneCLI did not confirm (it could not be
// reached, say): they are not over yet.
type logoutOut struct {
	Status           string   `json:"status"`
	SessionsNotEnded []string `json:"sessions_not_ended"`
	// KeysNotRevoked names the stored keys OneCLI did not confirm it
	// turned off (api_key, auth_key): they were removed from this
	// computer and may still work. A key the server refuses to turn off
	// (one stored by hand, or one already off) is not listed.
	KeysNotRevoked []string `json:"keys_not_revoked"`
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
in the dashboard (Settings > API keys, under Your computers) until you
remove it there. Sessions started with an API key that is turned off end
with that key.

A key in ONECLI_AUTH_KEY or ONECLI_API_KEY is not stored, so it is not
turned off: unset the variable.

The keys are removed from this computer also when OneCLI cannot be
reached. The answer then names what was not confirmed: keys_not_revoked
(api_key, auth_key), keys that may still work, and sessions_not_ended.
Both are empty when all went well. An API key left on is revoked in the
dashboard, in Settings > API keys. This computer's auth key has no
button of its own: remove the computer there, under Your computers.`,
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
	notRevoked := []string{}
	if host := store.StoredAPIHost(); host != "" {
		_, failed := f.retireKeys(ctx, host, stored)
		notRevoked = append(notRevoked, failed...)
	}
	// Only the sign-in that was just turned off is removed. One stored
	// meanwhile, by a sign-in that finished in another terminal, is live
	// and stays.
	removed, err := store.Remove(stored)
	if err != nil {
		return err
	}
	if !removed {
		was := "The sign-in before it was turned off"
		if len(notRevoked) > 0 {
			was = "The sign-in before it is no longer stored, and OneCLI did not confirm that its keys are off (" +
				strings.Join(notRevoked, ", ") + "): " + turnOffInDashboard(notRevoked)
		}
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg:    "this computer was signed in again while it signed out, so it is still signed in. " + was,
			action: "run 'onecli logout' again"}
	}
	if notEnded == nil {
		notEnded = []string{}
	}
	return f.Printer().Print(logoutOut{Status: "ok", SessionsNotEnded: notEnded, KeysNotRevoked: notRevoked}, output.Message(func(r logoutOut, st output.Style) string {
		var notOff string
		if len(r.KeysNotRevoked) > 0 {
			notOff = st.Yellow("Not revoked: "+strings.Join(r.KeysNotRevoked, ", ")+
				". OneCLI did not confirm it. A copy of such a key may still work: "+turnOffInDashboard(r.KeysNotRevoked)+".") + "\n"
		}
		if len(r.SessionsNotEnded) == 0 {
			return st.Success("Signed out: the keys were removed from this computer, and your sign-in's agent sessions ended") + "\n" + notOff
		}
		return st.Success("Signed out: the keys were removed from this computer") + "\n" + notOff +
			st.Yellow("Not ended: "+plural(len(r.SessionsNotEnded), "agent session")+" of your sign-in ("+strings.Join(r.SessionsNotEnded, ", ")+
				"). OneCLI did not confirm the end. They end by themselves within the hour. To end them now, sign in again and run 'onecli sessions end <session>'.") + "\n"
	}))
}
