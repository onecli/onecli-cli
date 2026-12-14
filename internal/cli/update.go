package cli

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/update"
	"github.com/spf13/cobra"
)

// updateCheckArg runs this binary as the background update check. Main
// handles it before the command tree, so it never shows in help.
const updateCheckArg = "__update-check"

// installCommand is the install script's command line, for when onecli
// cannot update itself: it installs release version, or the newest with "".
func installCommand(version string) string {
	if version != "" {
		version = "ONECLI_VERSION=" + version + " "
	}
	return "curl -fsSL https://onecli.sh/cli/install | " + version + "sh"
}

// updateResult is what `onecli update` prints.
type updateResult struct {
	// Status is "updated", or "current" when there was nothing to do.
	Status  string `json:"status"`
	Version string `json:"version"`
	// Previous is the version replaced, when one was.
	Previous string `json:"previous,omitempty"`
	// Path is the binary written.
	Path string `json:"path,omitempty"`
}

func newUpdateCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "update [<version>]",
		Short: "Update onecli to the newest release",
		Long: `Replace this onecli with the newest release, or with the release named,
older ones included. A release is installed only when it is signed by a
OneCLI release key, matches its checksum, and runs.

onecli also checks for releases once a day in the background, and installs
one once it has been out a day. To be told instead, run
'onecli config set update notify'; to do neither, 'off'. The ONECLI_UPDATE
variable overrides the setting. In CI, onecli never updates on its own.`,
		Example: `  onecli update
  onecli update --dry-run
  onecli update 3.6.0`,
		Args: optionalArg("<version>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			want := ""
			if len(args) == 1 {
				want = args[0]
			}
			return f.runUpdate(cmd.Context(), want, dryRun)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Check the release that would be installed, without installing it")
	return cmd
}

// runUpdate installs release want, or the newest with want "".
func (f *Factory) runUpdate(ctx context.Context, want string, dryRun bool) error {
	u, err := f.Updater()
	if err != nil {
		return updateFail(err, want, "")
	}
	var v update.Version
	if want != "" {
		if v, err = update.ParseVersion(want); err != nil {
			return validationErr(shownWord(want) + " is not a version like 3.6.0")
		}
	} else {
		newest, err := u.Newest(ctx)
		if err != nil {
			return updateFail(err, want, "")
		}
		v = newest.Version
	}
	if c := v.Compare(u.Current); c == 0 || (want == "" && c < 0) {
		return f.Printer().Print(updateResult{Status: "current", Version: u.Current.String()},
			output.Message(func(r updateResult, _ output.Style) string {
				return "onecli " + r.Version + " is up to date\n"
			}))
	}
	next := updateResult{Status: "updated", Version: v.String(), Previous: u.Current.String(), Path: u.Target}
	if dryRun {
		if err := u.Verify(ctx, v); err != nil {
			return updateFail(err, want, v.String())
		}
		return f.Printer().DryRun("update onecli from "+next.Previous+" to "+next.Version, next)
	}
	if err := u.Install(ctx, v); err != nil {
		return updateFail(err, want, v.String())
	}
	return f.Printer().Print(next, output.Message(func(r updateResult, st output.Style) string {
		return st.Success("Updated onecli "+r.Previous+" → "+r.Version) + "\n"
	}))
}

// updateFail says why an update failed and what to do about it. want is
// the release asked for ("" for the newest) and version the one being
// installed, once known.
func updateFail(err error, want, version string) error {
	retry := strings.TrimSpace("onecli update " + want)
	switch {
	case errors.Is(err, context.Canceled):
		return err // Ctrl-C: report says so
	case errors.Is(err, update.ErrNotRelease):
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error(),
			action: "install a release: " + installCommand("")}
	case errors.Is(err, update.ErrNotFound):
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound, msg: err.Error(),
			action: "see the releases: https://github.com/onecli/onecli-cli/releases"}
	case errors.Is(err, update.ErrUnsigned):
		// Releases before signing began: the install script still installs
		// them, checked against their checksums only.
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error(),
			action: "install it with the install script: " + installCommand(version)}
	case errors.Is(err, update.ErrVerify):
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error(),
			action: "nothing was installed; try again later"}
	case errors.Is(err, fs.ErrPermission):
		return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: err.Error(),
			action: "sudo " + retry}
	case errors.Is(err, update.ErrUnreachable):
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: err.Error(),
			action: "check the network, then run '" + retry + "' again"}
	}
	if rl, ok := errors.AsType[*update.RateLimitError](err); ok {
		return &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: rl.Error(),
			action: "wait, or name the release: onecli update <version>"}
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error(),
		action: "run '" + retry + "' again, or reinstall: " + installCommand("")}
}

// newUpdater is the updater of this binary: its releases are read and
// downloaded the way a person's API calls go (api.Transport), never through
// an agent's gateway.
func newUpdater(version string) (*update.Updater, error) {
	dir, err := config.UpdateDir()
	if err != nil {
		return nil, err
	}
	return update.New(version, dir, &http.Client{Transport: api.Transport()})
}

// startUpdateCheck starts the background update check when one is due, as
// a detached `onecli __update-check`, so no command waits on the network.
// It also keeps what the notice after the command needs.
func (f *Factory) startUpdateCheck(cmd *cobra.Command) {
	mode := config.UpdateMode()
	if mode == update.Off || f.Getenv("CI") != "" || !checksUpdates(cmd) {
		return
	}
	u, err := f.Updater()
	if err != nil {
		return
	}
	f.updates, f.updateMode = u, mode
	if u.ClaimCheck() && f.StartDetached(updateCheckArg) != nil {
		u.ReleaseCheck()
	}
}

// checksUpdates reports whether cmd may start the update check: not
// `onecli update` itself, and not a shell's completion request.
func checksUpdates(cmd *cobra.Command) bool {
	return topCommand(cmd).Name() != "update" && !completes(cmd)
}

// topCommand is the command under the root that cmd is, or is part of.
func topCommand(cmd *cobra.Command) *cobra.Command {
	top := cmd
	for top.HasParent() && top.Parent().HasParent() {
		top = top.Parent()
	}
	return top
}

// completes reports whether cmd is a shell's completion request, which
// runs on every Tab and so starts no background work.
func completes(cmd *cobra.Command) bool {
	switch topCommand(cmd).Name() {
	case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd:
		return true
	}
	return false
}

// noticeUpdate tells a person at the terminal, after a command's answer,
// about a release they should install themselves (update.Updater.Notice).
func (f *Factory) noticeUpdate() {
	u := f.updates
	if u == nil || !f.personWatches() {
		return
	}
	v, ok := u.Notice(f.updateMode)
	if !ok {
		return
	}
	f.Printer().Warn("onecli " + v.String() + " is out (you have " + u.Current.String() + "): run 'onecli update'")
	u.Noticed()
}

// runUpdateCheck is the background check this binary runs as
// `onecli __update-check`, started by startUpdateCheck. It writes nothing:
// what it finds is kept for the next runs.
func runUpdateCheck(version string) {
	u, err := newUpdater(version)
	if err != nil {
		return
	}
	_ = u.Check(context.Background(), config.UpdateMode())
}

// startDetached starts this binary again with args, detached from this
// process and its terminal, its output discarded.
func startDetached(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, args...)
	cmd.SysProcAttr = detachedSysProcAttr()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
