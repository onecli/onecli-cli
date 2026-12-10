package cli

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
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
	// for good (one stored by hand, or one already off) is not listed. The
	// key of a paused identity is: it works again when that is turned on.
	KeysNotRevoked []string `json:"keys_not_revoked"`
}

func newLogoutCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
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
Both are empty when all went well. A key is also named there when its
identity is paused (it works again when the identity is turned on), and
when an older onecli stored it with no API beside it. An API key left on
is revoked in the dashboard, in Settings > API keys. This computer's auth
key has no button of its own: remove the computer there, under Your
computers.`,
		Example: `  onecli logout
  onecli logout --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return f.logout(cmd.Context(), dryRun) },
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// logout ends the sessions the sign-in's commands shared, while the keys
// can still end them, turns off the stored keys onecli login made, then
// deletes what is stored. Nothing stored is not an error.
func (f *Factory) logout(ctx context.Context, dryRun bool) error {
	store, err := auth.Default()
	if err != nil {
		return err
	}
	// The stored sign-in, also when another API is named for this run:
	// its sessions are ended and its keys turned off at the API that made
	// them, and nowhere else.
	stored, host, err := store.Read()
	if err != nil && !errors.Is(err, auth.ErrNotSignedIn) {
		return err
	}
	enders := sessionEnders(stored, host)
	// A key the environment holds started shared sessions too.
	maps.Copy(enders, sessionEnders(f.SignIn(), f.APIHost()))
	if dryRun {
		return f.logoutDryRun(stored, host, enders)
	}
	notEnded := f.endStoredSessions(ctx, enders)
	// A key the server refuses to turn off was not made by onecli login,
	// or is off already: it is removed all the same.
	notRevoked := []string{}
	switch {
	case stored.Empty():
	case host == "":
		// Nothing says which API made them: they were sent nowhere.
		notRevoked = keyNames(stored)
		f.Printer().Warn(storedWithNoAPI(stored))
	default:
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

// logoutDryRun shows what a sign-out would do, and does none of it: the
// shared sessions it would end, the stored keys it would ask the API to
// turn off, and that they would be removed from this computer.
func (f *Factory) logoutDryRun(stored auth.SignIn, host string, enders map[string]sessionEnder) error {
	sessions := []string{}
	if dir, err := config.CredentialsDir(); err == nil {
		toEnd, _ := sharedSessions(sessionstore.NewStore(dir), enders)
		for _, sess := range toEnd {
			sessions = append(sessions, sess.SessionID)
		}
	}
	requests := []map[string]string{}
	for _, id := range sessions {
		requests = append(requests, map[string]string{"method": "DELETE", "path": "/v2/agent-sessions/" + id})
	}
	if host != "" {
		for name, path := range map[string]string{apiKeyName: "/v2/me/key", authKeyName: "/v2/identity/auth-key"} {
			if slices.Contains(keyNames(stored), name) {
				requests = append(requests, map[string]string{"method": "DELETE", "path": path})
			}
		}
	}
	slices.SortFunc(requests, func(a, b map[string]string) int { return strings.Compare(a["path"], b["path"]) })
	keys := keyNames(stored)
	if keys == nil {
		keys = []string{}
	}
	return f.Printer().DryRun("Would end the shared agent sessions, turn off the stored keys onecli login made, and remove them from this computer",
		map[string]any{"api": host, "sessions": sessions, "keys": keys, "requests": requests})
}
