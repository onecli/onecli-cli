package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// disconnectOptions are `onecli disconnect`: end this agent session with
// its own token, then delete agent.env.
type disconnectOptions struct {
	f *Factory

	KeepRemote bool
	DryRun     bool
}

func newDisconnectCmd(f *Factory) *cobra.Command {
	o := &disconnectOptions{f: f}
	cmd := &cobra.Command{
		Use:   "disconnect",
		Short: "End this agent session",
		Long: `End this agent session: its token stops working for good. It also takes
the proxy settings out of Claude Code's settings.json, the proxy lines
'onecli run' wrote out of Cursor's settings.json, and the one older
versions wrote out of Codex's config.toml. It deletes agent.env and the
profile line that reads it, and the stand-in logins 'onecli connect' and
'onecli run' gave Claude Code, Codex and jcode, also where no session is
held any more. A login of an agent's own is left. The OneCLI skill stays
installed.

The session ended is the one agent.env holds. When ONECLI_AGENT_TOKEN in
this shell is another session's token, that session is ended too, and the
answer names each by its own id. If that other session could not be ended,
the answer still says what was done and the exit code is 1.

An ended session never comes back: 'onecli connect' starts a new one.

To end another session, as its owner: onecli sessions end <session>.`,
		Example: `  onecli disconnect
  onecli disconnect --local-only
  onecli disconnect --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return o.run(cmd.Context()) },
	}
	cmd.Flags().BoolVar(&o.KeepRemote, "local-only", false, "Only delete agent.env and the profile line; the session itself is not ended")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show what would be ended and removed, without doing it")
	return cmd
}

var disconnectView = output.Message(func(r disconnectResult, st output.Style) string {
	var b strings.Builder
	what := strings.TrimSpace("agent session " + r.SessionID)
	switch {
	case r.Ended:
		b.WriteString(st.Success("Ended "+what) + "\n")
	case r.unknown:
		b.WriteString(st.Warning("Removed the settings on this machine. "+"T"+strings.TrimPrefix(r.Reason, "t")) + "\n")
	default:
		b.WriteString(st.Warning("The "+what+" was not ended: "+r.Reason) + "\n")
	}
	if s := r.ShellSession; s != nil {
		what := strings.TrimSpace("agent session " + s.SessionID)
		if s.Ended {
			b.WriteString(st.Success("Ended the "+what+" of ONECLI_AGENT_TOKEN in this shell, which was another one") + "\n")
		} else {
			b.WriteString(st.Warning("The "+what+" of ONECLI_AGENT_TOKEN in this shell, another one, was not ended: "+s.Reason) + "\n")
		}
	}
	if r.AgentEnvDeleted {
		b.WriteString(st.Success("Deleted agent.env") + "\n")
	}
	if r.ProfileUpdated {
		b.WriteString(st.Success("Removed the line that reads it from your shell profile") + "\n")
	}
	for _, d := range r.Detached {
		b.WriteString(st.Success("Removed proxy settings from "+d) + "\n")
	}
	for _, d := range r.LoginsRemoved {
		b.WriteString(st.Success("Took the stand-in login out of "+d) + "\n")
	}
	if r.Next != "" {
		b.WriteString("\n" + r.Next + "\n")
	}
	return b.String()
})

// loginsLeftWarning says which stand-in logins are still there, and how to
// try again. It never says to remove a file: a person's own logins and
// settings can be in it.
func loginsLeftWarning(left []string) string {
	return "could not remove the stand-in login " + strings.Join(left, ", ") +
		". An agent that reads it will not be signed in. Run 'onecli disconnect' again, or take only the stand-in out of the file: " +
		"what else is in it is yours"
}

type disconnectResult struct {
	SessionID       string   `json:"session_id"`
	Ended           bool     `json:"ended"`
	Reason          string   `json:"reason,omitempty"`
	AgentEnvDeleted bool     `json:"agent_env_deleted"`
	ProfileUpdated  bool     `json:"profile_updated"`
	Detached        []string `json:"detached,omitempty"`
	// LoginsRemoved are the stand-in logins taken out again: the files of
	// the agents connect or run gave one (see undoAgentLogins).
	LoginsRemoved []string `json:"agent_logins_removed,omitempty"`
	// LoginsLeft are the stand-in logins that could not be taken out,
	// each with why. 'onecli disconnect' again tries them again, also
	// with no session here any more.
	LoginsLeft []string `json:"agent_logins_left,omitempty"`
	// ShellSession is set when ONECLI_AGENT_TOKEN in this shell is the
	// token of another session than the one agent.env holds: that one is
	// ended too, and said apart, by its own id.
	ShellSession *shellSessionResult `json:"shell_session,omitempty"`
	Next         string              `json:"next,omitempty"`
	// unknown: the server refused the token without saying its session is
	// over, so whether it ended is not known (see Reason).
	unknown bool
}

// shellSessionResult is what became of the session of the shell's token.
type shellSessionResult struct {
	SessionID string `json:"session_id"`
	Ended     bool   `json:"ended"`
	Reason    string `json:"reason,omitempty"`
}

// endOutcome is what the server answered to a session ending itself.
type endOutcome struct {
	ended, unknown bool
	reason         string
}

// endSession ends the session of token at client. An error means the
// session still lives (paused, or the server could not be asked).
func endSession(ctx context.Context, client *sessionapi.Client, token string) (endOutcome, error) {
	err := client.End(ctx, token)
	e, refused := errors.AsType[*sessionapi.Error](err)
	switch {
	case err == nil:
		return endOutcome{ended: true}, nil
	case isPaused(err):
		// Not over, and its token is refused now: it cannot end itself.
		return endOutcome{}, &cliError{code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired, msg: e.Message,
			action: "tell whoever can manage your session. The session was not ended and nothing was removed: it works again by itself, so do not " +
				"start a new one. They can end it with 'onecli sessions end <session>'. To remove only what is here, " +
				"run 'onecli disconnect --local-only'"}
	case refused && e.StatusCode == http.StatusUnauthorized && e.Code == sessionOverCode:
		// The server knows the token and says its session is over.
		return endOutcome{ended: true, reason: "the session had ended already"}, nil
	case refused && (e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusNotFound):
		// Any other refusal says only that this server does not know
		// the token: it may be another server's, or something between
		// answered. The session is not called ended.
		return endOutcome{unknown: true, reason: "the server at " + output.Clean(client.BaseURL()) +
			" does not know this token, so OneCLI cannot tell that the agent session ended"}, nil
	default:
		return endOutcome{}, sessionFail(err)
	}
}

// endShellSession ends the session of the shell's token, which is not
// the one agent.env holds, and says what became of it by its own id. It
// never fails the command: the session of this place is ended already.
func (o *disconnectOptions) endShellSession(ctx context.Context, token string) *shellSessionResult {
	out := &shellSessionResult{}
	client := o.f.SessionAPI()
	if self, err := client.Me(ctx, token); err == nil && validate.ResourceID(self.ID) == nil {
		out.SessionID = self.ID
	}
	got, err := endSession(ctx, client, token)
	switch {
	case err != nil:
		out.Reason = err.Error()
	default:
		out.Ended, out.Reason = got.ended, got.reason
	}
	return out
}

// runWithNoSession is a disconnect where no session is held. A stand-in
// login or a proxy line may be here all the same: one 'onecli run' left, or
// one an earlier disconnect could not take out. It is taken out, and that is
// this command's answer. With none there is nothing to disconnect.
func (o *disconnectOptions) runWithNoSession() error {
	f := o.f
	res := disconnectResult{Reason: "this place holds none"}
	// Not inside a run: its agent is using the stand-in it was given, and
	// the run's session is not this command's to end either.
	if home, err := os.UserHomeDir(); err == nil && !insideRun() {
		res.Detached = undoRunConfig(home, o.DryRun)
		res.LoginsRemoved, res.LoginsLeft = undoAgentLogins(home, f.Getenv, o.DryRun)
	}
	if len(res.Detached)+len(res.LoginsRemoved)+len(res.LoginsLeft) == 0 {
		return notConnected("nothing to disconnect: no agent.env and no ONECLI_AGENT_TOKEN")
	}
	if o.DryRun {
		return f.Printer().DryRun("Would remove the stand-in logins and proxy settings. No agent session is held here",
			disconnectFiles{ProxySettings: res.Detached, Logins: res.LoginsRemoved, LoginsLeft: res.LoginsLeft})
	}
	if len(res.LoginsLeft) > 0 {
		f.Printer().Warn(loginsLeftWarning(res.LoginsLeft))
	}
	return f.Printer().Print(res, disconnectView)
}

// disconnectPreview is what a dry run shows of a place that holds a
// session.
type disconnectPreview struct {
	AgentEnv  string `json:"agent_env"`
	SessionID string `json:"session_id"`
	// Request ends the session: not set when the server is not asked.
	Request      *disconnectRequest `json:"request,omitempty"`
	ShellSession string             `json:"shell_session,omitempty"`
	disconnectFiles
}

// disconnectRequest is the call a disconnect would make.
type disconnectRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// disconnectFiles are the agents' files a disconnect would change, and in
// LoginsLeft the ones it could not read.
type disconnectFiles struct {
	ProxySettings []string `json:"proxy_settings,omitempty"`
	Logins        []string `json:"agent_logins,omitempty"`
	LoginsLeft    []string `json:"agent_logins_left,omitempty"`
}

func (o *disconnectOptions) run(ctx context.Context) error {
	f := o.f
	dir, err := sessionenv.Dir()
	if err != nil {
		return err
	}
	envPath := filepath.Join(dir, sessionenv.FileName)
	vals, readErr := sessionenv.Read(envPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", envPath, readErr)
	}
	// The session of this place is the one agent.env holds: its file is
	// what is deleted, so its session is the one ended, with the file's
	// token at the file's API. ONECLI_AGENT_TOKEN in the shell may be
	// another session's (an older one, or one set by hand): that one is
	// ended too, and said apart. With no token in the file, the shell's
	// is all there is.
	token, client := sessionenv.HeldToken(dir), f.fileSessionAPI(dir)
	shellToken := ""
	if inUse, src := sessionenv.Token(dir); src == sessionenv.SourceEnv && inUse != token {
		shellToken = inUse
	}
	if token == "" && shellToken != "" {
		token, client, shellToken = shellToken, f.SessionAPI(), ""
	}
	if readErr != nil && token == "" {
		return o.runWithNoSession()
	}
	sessionID := vals[sessionenv.SessionIDVar]
	if sessionID != "" && validate.ResourceID(sessionID) != nil {
		sessionID = ""
	}

	if o.DryRun {
		preview := disconnectPreview{AgentEnv: envPath, SessionID: sessionID}
		if !o.KeepRemote && token != "" {
			preview.Request = &disconnectRequest{Method: http.MethodDelete, Path: "/v2/agent-sessions/me"}
			if shellToken != "" {
				preview.ShellSession = "ONECLI_AGENT_TOKEN in this shell is another session's token: that session would be ended too"
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			preview.ProxySettings = undoRunConfig(home, true)
			preview.Logins, preview.LoginsLeft = undoAgentLogins(home, f.Getenv, true)
		}
		return f.Printer().DryRun("Would end this agent session and delete agent.env", preview)
	}

	res := disconnectResult{SessionID: sessionID}
	switch {
	case o.KeepRemote:
		res.Reason = "--local-only"
	case token == "":
		// An agent.env with no token: nothing to end, only files to remove.
		res.Reason = "agent.env holds no session token"
	default:
		// Its failure keeps agent.env: the session still lives, and its
		// file is how a retry finds it. Whatever else the server says,
		// what is here is removed, as the person asked.
		got, err := endSession(ctx, client, token)
		if err != nil {
			return err
		}
		res.Ended, res.unknown, res.Reason = got.ended, got.unknown, got.reason
		if shellToken != "" {
			res.ShellSession = o.endShellSession(ctx, shellToken)
		}
	}

	// Undo the settings first, while agent.env still names their values.
	if home, err := os.UserHomeDir(); err == nil {
		pairs := make([][2]string, 0, len(vals))
		for k, v := range vals {
			pairs = append(pairs, [2]string{k, v})
		}
		res.Detached = undoAgentSettings(home, pairs)
		res.LoginsRemoved, res.LoginsLeft = undoAgentLogins(home, f.Getenv, false)
	}
	if len(res.LoginsLeft) > 0 {
		f.Printer().Warn(loginsLeftWarning(res.LoginsLeft))
	}
	if err := os.Remove(envPath); err == nil {
		res.AgentEnvDeleted = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("deleting %s: %w", envPath, err)
	}
	if profiles, err := sessionenv.EveryProfilePath(); err == nil {
		for _, profile := range profiles {
			if changed, err := sessionenv.RemoveProfileLine(profile, envPath); err == nil && changed {
				res.ProfileUpdated = true
			}
		}
	}
	var next []string
	if res.unknown {
		next = append(next, "If the session is still live, end it in the dashboard or with 'onecli sessions end <session>'")
	}
	if f.Getenv(sessionenv.TokenVar) != "" {
		next = append(next, "ONECLI_AGENT_TOKEN is still set in this shell: unset it, or open a new shell")
	}
	res.Next = strings.Join(next, ". ")
	if err := f.Printer().Print(res, disconnectView); err != nil {
		return err
	}
	if res.ShellSession != nil && !res.ShellSession.Ended {
		// The answer above says what was done. The exit code says not
		// every session asked about is ended: a script that reads only
		// the code must not take the shell's session for ended.
		return &exitStatus{code: exitcode.Error}
	}
	return nil
}
