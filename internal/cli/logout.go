package cli

import (
	"context"
	"errors"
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
		Short: "Remove the stored key and end your sign-in's sessions",
		Long: `Remove the API key from this machine, and end the agent sessions your
sign-in's commands shared here ('onecli exec' and the like). Sessions you
started for other places with 'onecli start' or 'onecli sessions create'
go on. The key itself stays valid until it expires or is revoked: to turn
it off for good, run 'onecli keys revoke <key>' first.`,
		Example: `  onecli logout`,
		Args:    exactArgs(),
		RunE:    func(cmd *cobra.Command, _ []string) error { return f.logout(cmd.Context()) },
	}
}

// logout ends the sessions the sign-in's commands shared, while the key
// can still end them, then deletes the stored key. None stored is not an
// error.
func (f *Factory) logout(ctx context.Context) error {
	store, err := auth.Default()
	if err != nil {
		return err
	}
	// The stored key, also when another API is named for this run: its
	// sessions are ended at the APIs that started them.
	key := f.PersonKey()
	if stored, _ := store.Stored(); key == "" {
		key = stored
	}
	notEnded := f.endStoredSessions(ctx, key)
	if err := store.Delete(); err != nil && !errors.Is(err, auth.ErrAPIKeyNotFound) {
		return err
	}
	if notEnded == nil {
		notEnded = []string{}
	}
	return f.Printer().Print(logoutOut{Status: "ok", SessionsNotEnded: notEnded}, output.Message(func(r logoutOut, st output.Style) string {
		if len(r.SessionsNotEnded) == 0 {
			return st.Success("Signed out: the key was removed from this machine, and your sign-in's agent sessions ended") + "\n"
		}
		return st.Success("Signed out: the key was removed from this machine") + "\n" +
			st.Yellow("Not ended: "+plural(len(r.SessionsNotEnded), "agent session")+" of your sign-in ("+strings.Join(r.SessionsNotEnded, ", ")+
				"). OneCLI did not confirm the end. They end by themselves within the hour. To end them now, sign in again and run 'onecli sessions end <session>'.") + "\n"
	}))
}
