package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/spf13/cobra"
)

// cliError is an error that carries its string code, its exit code and
// the next step, written to stderr as it is.
type cliError struct {
	code   string
	exit   int
	msg    string
	action string
	// actionFor, when set, words the next step for the place the command
	// ran in, in place of action: report asks it. What 'onecli connect'
	// does depends on whether this computer has a sign-in, and a session's
	// refusal is mapped where no Factory is at hand.
	actionFor func(*Factory) string
	// cause is the API's answer the error was made from, when it was.
	cause error
}

func (e *cliError) Error() string { return e.msg }

func (e *cliError) Unwrap() error { return e.cause }

// exitStatus ends the CLI with a child's exit code and writes nothing.
type exitStatus struct{ code int }

func (e *exitStatus) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func validationErr(msg string) error {
	return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, msg: msg}
}

// usageErr is a command line that does not parse. cmd names the help to read.
func usageErr(cmd *cobra.Command, msg string) error {
	return &cliError{code: exitcode.CodeUsage, exit: exitcode.Error, msg: msg,
		action: "see '" + cmd.CommandPath() + " --help'"}
}

// actionConnectSignIn is the next step when there is no agent session
// here and a sign-in can start one. With no sign-in it is actionSignIn.
const actionConnectSignIn = "connect first: 'onecli connect' starts an agent session here with your sign-in. Nobody is asked"

// actionRunAgain is the next step where a session is over inside an
// `onecli run`: connect is refused there, and the run's session is for
// whoever started the run to start again.
const actionRunAgain = "tell whoever can manage your session: they start the agent again with onecli run"

// connectAction is the next step when there is no live session here:
// connect, but for a command inside an `onecli run`.
func (f *Factory) connectAction() string {
	switch {
	case insideRun():
		return actionRunAgain
	case f.hasSignIn():
		return actionConnectSignIn
	}
	return actionSignIn
}

// insideRun reports whether this command was started by an `onecli run`.
// The one reader of the run's variable: what refuses connect there and
// what names the next step must never disagree.
func insideRun() bool { return os.Getenv(runSessionVar) != "" }

func notConnected(msg string) error {
	return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: msg, actionFor: (*Factory).connectAction}
}

// sessionFail maps an error from the agent routes onto a CLI error: a 401
// means there is no live session here.
func sessionFail(err error) error {
	if errors.Is(err, sessionapi.ErrRunEnded) {
		return errRunEnded()
	}
	e, ok := errors.AsType[*sessionapi.Error](err)
	if !ok {
		return err
	}
	if isPaused(err) {
		return &cliError{code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired, msg: e.Message, action: actionPaused}
	}
	return sessionAnswerFail(e)
}

// sessionAnswerFail is answerFail for a session's own call: a caller that
// was not known (401) holds no live session, and the next step is to
// connect.
func sessionAnswerFail(e *sessionapi.Error) *cliError {
	ce := answerFail(e.StatusCode, e.Message, e.RetryAfter, "")
	if e.StatusCode == http.StatusUnauthorized {
		ce.actionFor = (*Factory).connectAction
		if e.Code == sessionOverCode {
			ce.actionFor = (*Factory).sessionOverAction
		}
	}
	return ce
}

// sessionOverAction is not the step for no session at all: the old token
// will never work again, and agent.env still sets the proxy for new shells.
func (f *Factory) sessionOverAction() string {
	if insideRun() {
		return actionRunAgain
	}
	action := "'onecli connect' starts a new session with your sign-in. Nobody is asked"
	if !f.hasSignIn() {
		action = "ask whoever manages your session for a new token, then run 'onecli connect --from-env' " +
			"with ONECLI_AGENT_TOKEN set to it (or 'onecli connect --token -' from standard input). " +
			"With nobody managing it, 'onecli connect' asks a person"
	}
	return action + ". 'onecli disconnect' takes the proxy settings out of new shells"
}

// sessionPausedCode is the code of the 401 a paused session's own token
// gets: the session is not over, and a new one is not the answer.
const sessionPausedCode = "session_paused"

// sessionOverCode is the code of the 401 the token of an ended or run-out
// session gets. It is the one refusal that says a session is over.
const sessionOverCode = "session_over"

// actionPaused is the next step for a paused session. The server's
// sentence says why and whom to tell. This adds only what not to do.
const actionPaused = "tell whoever can manage your session. This session is not over: the same token works again by itself. Do not run 'onecli connect' for a new one"

// isPaused reports whether err is the refusal of a paused session's token.
func isPaused(err error) bool {
	e, ok := errors.AsType[*sessionapi.Error](err)
	return ok && e.StatusCode == http.StatusUnauthorized && e.Code == sessionPausedCode
}

// ownerFail maps an error from a call made with a key (a person's or an
// identity's) onto a CLI error: a 401 means the key no longer works.
func ownerFail(err error) error {
	if e, ok := errors.AsType[*sessionapi.Error](err); ok {
		return answerFail(e.StatusCode, e.Message, e.RetryAfter, actionSignIn)
	}
	if apiErr, ok := errors.AsType[*api.APIError](err); ok {
		return apiFail(apiErr)
	}
	return err
}

// The reasons the API names when it refuses a machine's auth key or a
// device key (403).
const (
	// issueIdentityPaused: the machine is paused. Not for good:
	// the same key works again when it is turned on.
	issueIdentityPaused = "identity_paused"
	// issueIdentityNotAllowed: the call is one only a person may make.
	issueIdentityNotAllowed = "identity_not_allowed"
	// codeKeyPermission: the key lacks the right the call needs, as a
	// use-only device key on a call that manages.
	codeKeyPermission = "key_permission"
)

// apiFail maps an answer to a call made with a key onto a CLI error. A
// 401 means the key no longer works: the next step depends on where the
// key came from. A refusal of a machine, or of a use-only device, says
// what it can do about it.
func apiFail(e *api.APIError) error {
	ce := answerFail(e.StatusCode, e.Message, e.RetryAfter, refusedKeyAction(e.AuthKey))
	ce.cause = e
	if a := sourceIssueAction(e); a != "" {
		ce.action = a
	}
	switch {
	case e.StatusCode != http.StatusForbidden:
	case e.DeviceKey && e.HasCode(codeKeyPermission):
		ce.msg = "this device only starts agent sessions: it signed in with --use-only"
		ce.action = "run 'onecli login' without --use-only"
	case e.HasIssue(issueIdentityPaused):
		ce.action = "it works again when the machine is turned on: 'onecli machines resume <machine>', or Turn on in the dashboard"
	case e.HasIssue(issueIdentityNotAllowed):
		ce.action = actionManageAsPerson
	}
	return ce
}

// actionManageAsPerson is the next step when a machine's auth key was
// used for what only a person may do.
const actionManageAsPerson = "a machine only starts agent sessions. To manage, sign in as a person: 'onecli login'"

// identityPaused reports whether err is the API refusing the auth key of
// a paused machine.
func identityPaused(err error) bool {
	e, ok := errors.AsType[*api.APIError](err)
	return ok && e.StatusCode == http.StatusForbidden && e.HasIssue(issueIdentityPaused)
}

// refusedKeyAction is the next step after the API refused as unknown
// (401) the key a call was made with: an auth key, or an API key. A key
// the environment holds is the whole sign-in of the run, and signing in
// does not replace it: the step then names the variable of the key that
// was refused, never the other one. A saved auth key is a machine's: it
// stops when revoked or unused for 90 days, and a new sign-up is the way
// back in without a person at the keyboard.
func refusedKeyAction(authKey bool) string {
	env := auth.FromEnv()
	switch {
	case authKey && env.AuthKey != "":
		return deadKeyAction(config.AuthKeyVar)
	case !authKey && env.APIKey != "":
		return deadKeyAction(config.APIKeyVar)
	case authKey:
		return actionDeadMachineKey
	}
	return "your saved sign-in no longer works: run 'onecli login' to sign in again"
}

// actionDeadMachineKey is the next step when the auth key saved here no
// longer works.
const actionDeadMachineKey = "this machine's auth key stopped working (revoked, or unused for 90 days): " +
	"run 'onecli logout' to remove it, then 'onecli signup --computer agent', and send your person the new claim link"

// answerFail maps a call the server refused onto its code, its exit code
// and the next step. The message is the server's. on401 is what to do when
// the caller was not known: sign in, or connect.
func answerFail(status int, msg string, retryAfter int, on401 string) *cliError {
	switch status {
	case http.StatusUnauthorized:
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: msg, action: on401}
	case http.StatusForbidden:
		return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: msg}
	case http.StatusNotFound:
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound, msg: msg}
	case http.StatusConflict:
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict, msg: msg}
	case http.StatusUnprocessableEntity, http.StatusBadRequest:
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, msg: msg}
	case http.StatusTooManyRequests:
		return &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: msg,
			action: waitAction(retryAfter, "wait") + ", then try again"}
	case http.StatusServiceUnavailable:
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: msg,
			action: "the server could not answer: try again in a moment"}
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: msg}
}

// waitAction is how long to wait after a 429: the Retry-After the server
// gave, in seconds, and from two minutes on in whole minutes with the
// seconds beside them, else fallback. The CLI never waits it out itself.
func waitAction(retryAfter int, fallback string) string {
	switch {
	case retryAfter >= 120:
		return fmt.Sprintf("wait %s (%d seconds)", plural((retryAfter+59)/60, "minute"), retryAfter)
	case retryAfter > 0:
		return fmt.Sprintf("wait %d seconds", retryAfter)
	}
	return fallback
}

// credentialsDirFail is the failure of a command that needs the folder
// ONECLI_CREDENTIALS_DIR names and cannot use it (config.ErrCredentialsDir).
// Signing in is not the next step: it could not store a key there either.
func credentialsDirFail(err error) *cliError {
	return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, cause: err, msg: err.Error(),
		action: "set " + config.CredentialsDirVar + " to the absolute path of a folder you can write to, or unset it to use your own sign-in"}
}

// report writes err to stderr and returns the exit code to end with.
func (f *Factory) report(ctx context.Context, err error) int {
	if err == nil {
		return exitcode.Success
	}
	p := f.Printer()
	if child, ok := errors.AsType[*exitStatus](err); ok {
		return child.code
	}
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		p.Error(exitcode.CodeInterrupted, "interrupted", "")
		return exitcode.Interrupted
	}
	ce, ok := errors.AsType[*cliError](err)
	if !ok {
		if e, ok := errors.AsType[*sessionapi.Error](err); ok {
			ce = sessionAnswerFail(e)
		} else if e, ok := errors.AsType[*api.APIError](err); ok {
			ce = answerFail(e.StatusCode, e.Message, e.RetryAfter, actionSignIn)
		} else if errors.Is(err, config.ErrCredentialsDir) {
			ce = credentialsDirFail(err)
		}
		if ce != nil {
			// Keep the context the error was wrapped in.
			ce.msg = err.Error()
		}
	}
	if ce == nil {
		ce = &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error()}
	}
	action := ce.action
	if ce.actionFor != nil {
		action = ce.actionFor(f)
	}
	p.Error(ce.code, ce.msg, action)
	return ce.exit
}
