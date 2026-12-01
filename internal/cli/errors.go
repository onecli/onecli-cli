package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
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

const actionConnect = "connect first: 'onecli connect <connect-token>', or 'onecli connect' to ask your person to approve"

func notConnected(msg string) error {
	return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: msg, action: actionConnect}
}

// agentFail maps an error from the agent routes onto a CLI error.
func agentFail(err error) error {
	var e *agentapi.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return notConnected(e.Message)
	case http.StatusForbidden:
		return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: e.Message}
	case http.StatusNotFound:
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound, msg: e.Message}
	case http.StatusConflict:
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict, msg: e.Message}
	case http.StatusUnprocessableEntity:
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, msg: e.Message}
	case http.StatusTooManyRequests:
		return &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: e.Message,
			action: waitAction(e.RetryAfter, "wait") + ", then try again"}
	case http.StatusServiceUnavailable:
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: e.Message}
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: e.Message}
}

// ownerFail maps an error from a person's calls onto a CLI error: a 401
// means signing in again.
func ownerFail(err error) error {
	if ae, ok := errors.AsType[*agentapi.Error](err); ok {
		if ae.StatusCode == http.StatusUnauthorized {
			return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: ae.Message, action: "onecli login"}
		}
		return agentFail(err)
	}
	if apiErr, ok := errors.AsType[*api.APIError](err); ok {
		return apiFail(apiErr)
	}
	if errors.Is(err, api.ErrKeysUnsupported) {
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error(),
			action: "this CLI needs OneCLI 3.0 or later; for an older server, install CLI 3.2"}
	}
	return err
}

// apiFail maps an API answer onto its code and exit code.
func apiFail(e *api.APIError) error {
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: e.Message, action: "onecli login"}
	case http.StatusForbidden:
		return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: e.Message}
	case http.StatusNotFound:
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound, msg: e.Message}
	case http.StatusConflict:
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict, msg: e.Message}
	case http.StatusGone:
		return &cliError{code: exitcode.CodeGone, exit: exitcode.Error, msg: e.Message,
			action: "this server no longer has this; see 'onecli --help'"}
	case http.StatusUnprocessableEntity, http.StatusBadRequest:
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, msg: e.Message}
	case http.StatusTooManyRequests:
		return &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: e.Message, action: waitAction(e.RetryAfter, "wait") + ", then try again"}
	case http.StatusServiceUnavailable:
		return &cliError{code: exitcode.CodeUnavailable, exit: exitcode.Error, msg: e.Message}
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: e.Message}
}

// waitAction is how long to wait after a 429: the Retry-After seconds when
// the server gave them, else fallback.
func waitAction(retryAfter int, fallback string) string {
	if retryAfter > 0 {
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
	var ce *cliError
	if !errors.As(err, &ce) {
		var apiErr *api.APIError
		var agentErr *agentapi.Error
		switch {
		case errors.As(err, &agentErr):
			ce, _ = agentFail(agentErr).(*cliError)
		case errors.As(err, &apiErr):
			ce, _ = apiFail(apiErr).(*cliError)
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
