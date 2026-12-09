package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/onecli/onecli-cli/v3/internal/api"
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
}

func (e *cliError) Error() string { return e.msg }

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

const actionConnect = "connect first: 'onecli connect' asks your person to start an agent session here"

// actionRunAgain is the next step where a session is over inside an
// `onecli run`: connect is refused there, and the run's session is the
// person's to start.
const actionRunAgain = "tell your person: they start the agent again with onecli run"

// connectAction is the next step when there is no live session here:
// connect, but for a command inside an `onecli run`.
func connectAction() string {
	if insideRun() {
		return actionRunAgain
	}
	return actionConnect
}

// insideRun reports whether this command was started by an `onecli run`.
// The one reader of the run's variable: what refuses connect there and
// what names the next step must never disagree.
func insideRun() bool { return os.Getenv(runSessionVar) != "" }

func notConnected(msg string) error {
	return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: msg, action: connectAction()}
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
	return answerFail(e.StatusCode, e.Message, e.RetryAfter, connectAction())
}

// sessionPausedCode is the code of the 401 a paused session's own token
// gets: the session is not over, and a new one is not the answer.
const sessionPausedCode = "session_paused"

// sessionOverCode is the code of the 401 the token of an ended or run-out
// session gets. It is the one refusal that says a session is over.
const sessionOverCode = "session_over"

// actionPaused is the next step for a paused session. The server's
// sentence says why and whom to tell. This adds only what not to do.
const actionPaused = "tell your person. This session is not over: the same token works again by itself. Do not run 'onecli connect' for a new one"

// isPaused reports whether err is the refusal of a paused session's token.
func isPaused(err error) bool {
	e, ok := errors.AsType[*sessionapi.Error](err)
	return ok && e.StatusCode == http.StatusUnauthorized && e.Code == sessionPausedCode
}

// ownerFail maps an error from a person's calls onto a CLI error: a 401
// means signing in again.
func ownerFail(err error) error {
	if e, ok := errors.AsType[*sessionapi.Error](err); ok {
		return answerFail(e.StatusCode, e.Message, e.RetryAfter, actionSignIn)
	}
	if apiErr, ok := errors.AsType[*api.APIError](err); ok {
		return apiFail(apiErr)
	}
	return err
}

// apiFail maps an answer to a person's call onto a CLI error: a 401 means
// signing in again.
func apiFail(e *api.APIError) error {
	return answerFail(e.StatusCode, e.Message, e.RetryAfter, actionSignIn)
}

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
// gave, in seconds up to two minutes and in whole minutes from there, else
// fallback.
func waitAction(retryAfter int, fallback string) string {
	switch {
	case retryAfter >= 120:
		return "wait " + plural((retryAfter+59)/60, "minute")
	case retryAfter > 0:
		return fmt.Sprintf("wait %d seconds", retryAfter)
	}
	return fallback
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
			ce = answerFail(e.StatusCode, e.Message, e.RetryAfter, connectAction())
		} else if e, ok := errors.AsType[*api.APIError](err); ok {
			ce = answerFail(e.StatusCode, e.Message, e.RetryAfter, actionSignIn)
		}
		if ce != nil {
			// Keep the context the error was wrapped in.
			ce.msg = err.Error()
		}
	}
	if ce == nil {
		ce = &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error()}
	}
	p.Error(ce.code, ce.msg, ce.action)
	return ce.exit
}
