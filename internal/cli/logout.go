package cli

import (
	"context"
	"errors"
	"maps"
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
	// DeviceSignedOut says OneCLI confirmed the device was signed out:
	// false with no device key stored, or when it could not confirm it.
	DeviceSignedOut bool `json:"device_signed_out"`
	// KeysNotRevoked names the device key when OneCLI did not confirm the
	// device was signed out (device_key): it was removed from this device
	// and may still work. A key the server no longer takes is not listed.
	KeysNotRevoked []string `json:"keys_not_revoked"`
	// KeysRemovedOnly names the pasted keys (api_key, auth_key) that were
	// removed from this device and never turned off: they may be in use
	// somewhere else, and stay valid.
	KeysRemovedOnly []string `json:"keys_removed_only"`
}

func newLogoutCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Sign this device out",
		Long: `Sign this device out, in three steps:

  1. End the agent sessions your sign-in's commands shared here
     ('onecli exec' and the like).
  2. Sign the device out at the API that made its device key: the key is
     revoked, the device's agent sessions end, and the device is removed.
  3. Remove the stored files from this device.

A key you stored yourself (--auth-key -, --api-key -) may be in use
somewhere else: it is only removed from this device, never revoked. The
answer names it in keys_removed_only.

A key in ONECLI_AUTH_KEY or ONECLI_API_KEY is not stored, so it is not
turned off: unset the variable.

The files are removed also when OneCLI cannot be reached. The answer then
names what was not confirmed: keys_not_revoked (device_key), a key that
may still work, and sessions_not_ended. Both are empty when all went well.
A device left signed in is signed out with 'onecli devices sign-out
<device>' from another signed-in device, or in the dashboard under
Account > Devices.`,
		Example: `  onecli logout
  onecli logout --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return f.logout(cmd.Context(), dryRun) },
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// logout ends the sessions the sign-in's commands shared, while the keys
// can still end them, signs the device out, then deletes what is stored.
// Nothing stored is not an error.
func (f *Factory) logout(ctx context.Context, dryRun bool) error {
	store, err := auth.Default()
	if err != nil {
		return err
	}
	// The stored sign-in, also when another API is named for this run:
	// its sessions are ended and its device signed out at the API that
	// made it, and nowhere else.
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
	notRevoked := []string{}
	signedOutHere := false
	switch {
	case stored.DeviceKey == "":
	case host == "":
		// Nothing says which API made it: it was sent nowhere.
		notRevoked = []string{deviceKeyName}
		f.Printer().Warn(storedWithNoAPI())
	default:
		_, failed := f.retireKeys(ctx, host, stored)
		notRevoked = append(notRevoked, failed...)
		// A key the server no longer takes: its device is signed out
		// already.
		signedOutHere = len(failed) == 0
	}
	removedOnly := pastedKeyNames(stored)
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
			was = "The sign-in before it is no longer stored, and OneCLI did not confirm that its device is signed out: " +
				turnOffInDashboard(notRevoked)
		}
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg:    "this device was signed in again while it signed out, so it is still signed in. " + was,
			action: "run 'onecli logout' again"}
	}
	if notEnded == nil {
		notEnded = []string{}
	}
	return f.Printer().Print(logoutOut{Status: "ok", SessionsNotEnded: notEnded, DeviceSignedOut: signedOutHere, KeysNotRevoked: notRevoked, KeysRemovedOnly: removedOnly},
		output.Message(func(r logoutOut, st output.Style) string {
			var notes string
			if len(r.KeysNotRevoked) > 0 {
				notes += st.Yellow("Not signed out at OneCLI: OneCLI did not confirm it. A copy of the device key may still work: "+
					turnOffInDashboard(r.KeysNotRevoked)+".") + "\n"
			}
			if len(r.KeysRemovedOnly) > 0 {
				notes += st.Dim("Removed only, not revoked: "+strings.Join(r.KeysRemovedOnly, ", ")+
					". A key you stored yourself may be in use somewhere else, and stays valid.") + "\n"
			}
			if len(r.SessionsNotEnded) == 0 {
				return st.Success("Signed out: the keys were removed from this device, and your sign-in's agent sessions ended") + "\n" + notes
			}
			return st.Success("Signed out: the keys were removed from this device") + "\n" + notes +
				st.Yellow("Not ended: "+plural(len(r.SessionsNotEnded), "agent session")+" of your sign-in ("+strings.Join(r.SessionsNotEnded, ", ")+
					"). OneCLI did not confirm the end. They end by themselves within the hour. To end them now, sign in again and run 'onecli sessions end <session>'.") + "\n"
		}))
}

// pastedKeyNames names the keys of in a person pasted: they are only ever
// removed, never revoked.
func pastedKeyNames(in auth.SignIn) []string {
	names := []string{}
	if in.APIKey != "" {
		names = append(names, apiKeyName)
	}
	if in.AuthKey != "" {
		names = append(names, authKeyName)
	}
	return names
}

// logoutDryRun shows what a sign-out would do, and does none of it: the
// shared sessions it would end, the device it would sign out, and that
// the keys would be removed from this device.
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
	if host != "" && stored.DeviceKey != "" {
		requests = append(requests, map[string]string{"method": "DELETE", "path": "/v2/me/device"})
	}
	keys := keyNames(stored)
	if keys == nil {
		keys = []string{}
	}
	return f.Printer().DryRun("Would end the shared agent sessions, sign this device out, and remove the stored keys from this device",
		map[string]any{"api": host, "sessions": sessions, "keys": keys, "requests": requests})
}
