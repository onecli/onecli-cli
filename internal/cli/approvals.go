package cli

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/spf13/cobra"
)

// A call that needs a person's approval is kept by OneCLI: the gateway
// answers it at once with 403 approval_pending and an id, and sends the
// kept call itself once the person approves. The approvals commands are how
// the agent that made the call sees what waits, collects an answer and
// takes a call back. They speak for the session alone: only a person
// approves or denies.

// approvalIDPattern is an approval's id as the API makes one, and nothing
// a shell or a terminal acts on: onecli writes an id into a command for an
// agent to run.
const approvalIDPattern = `[A-Za-z0-9_-]{1,64}`

var approvalIDRE = regexp.MustCompile(`^` + approvalIDPattern + `$`)

// actionSeeApprovals is where an approval's id is read.
const actionSeeApprovals = "see the calls that wait and their ids: 'onecli approvals'"

// checkApprovalID refuses an argument that is not an approval's id before
// any call. The argument is not repeated: it may be a secret pasted in
// the wrong place.
func checkApprovalID(id string) error {
	if approvalIDRE.MatchString(id) {
		return nil
	}
	return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
		msg: "invalid approval id: give the approval_id of the call", action: actionSeeApprovals}
}

// approvalWaitCommand is the command that collects the answer of the call
// with this id. vault is the --vault the call was made with, "" for none:
// the wait has to reach the same session.
func approvalWaitCommand(id, vault string) string {
	command := "onecli approvals wait " + id
	if vault != "" {
		command += " --vault " + shellWord(vault)
	}
	return command
}

// plainShellWordRE is a word every shell takes as it is.
var plainShellWordRE = regexp.MustCompile(`^[A-Za-z0-9_./:@-]+$`)

// shellWord is s as one word of a POSIX shell command line.
func shellWord(s string) string {
	if plainShellWordRE.MatchString(s) {
		return s
	}
	quoted := []byte{'\''}
	for i := range len(s) {
		if s[i] == '\'' {
			quoted = append(quoted, `'\''`...)
			continue
		}
		quoted = append(quoted, s[i])
	}
	return string(append(quoted, '\''))
}

// approvalFail maps an error of the approval routes onto a CLI error. A
// call the session does not have is named with where its calls are listed.
func approvalFail(err error) error {
	failed := sessionFail(err)
	if ce, ok := errors.AsType[*cliError](failed); ok && ce.exit == exitcode.NotFound {
		ce.action = actionSeeApprovals + ". An outcome is kept for 15 minutes"
	}
	return failed
}

// waitingCallOut is one call that waits for approval, as `onecli
// approvals` prints it.
type waitingCallOut struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Kept is false for a call that waits on its command's open
	// connection: there is no answer to collect, the command gets it.
	Kept      bool   `json:"kept"`
	Method    string `json:"method"`
	Host      string `json:"host"`
	Path      string `json:"path"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	// ApproveURL is the page where the session's person answers the call.
	ApproveURL string `json:"approve_url,omitempty"`
}

var waitingCallsView = output.Table(
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "Kept", Key: "kept"},
	output.Column{Title: "Method", Key: "method"},
	output.Column{Title: "Host", Key: "host"},
	output.Column{Title: "Path", Key: "path"},
	output.Column{Title: "Can be approved until", Key: "expires_at", Time: true},
).Empty("No call of this session waits for approval.").Footer(func(v any, st output.Style) string {
	rows, _ := v.([]waitingCallOut)
	text := ""
	if len(rows) > 0 && rows[0].ApproveURL != "" {
		text = "Your person approves or denies at:\n  " + st.Cyan(rows[0].ApproveURL) + "\n"
	}
	return text + st.Dim("The answer of a call OneCLI kept: onecli approvals wait <id>")
})

// listApprovals is `onecli approvals` and `onecli approvals list`.
func (f *Factory) listApprovals(ctx context.Context, vault string) error {
	a, err := f.sessionAccessFor(ctx, vault, false)
	if err != nil {
		return err
	}
	waiting, err := a.client.WaitingCalls(ctx, a.token)
	if err != nil {
		return sessionFail(err)
	}
	link := approveLink(waiting.ApproveURL)
	return f.Printer().Print(mapRows(waiting.Calls, func(c sessionapi.WaitingCall) waitingCallOut {
		return waitingCallOut{ID: c.ID, State: c.State, Kept: c.Kept,
			Method: c.Method, Host: c.Host, Path: c.Path, CreatedAt: c.CreatedAt, ExpiresAt: c.ExpiresAt, ApproveURL: link}
	}), waitingCallsView)
}

// approvalsListExample is shared by the group and its list command: the
// two run the same.
const approvalsListExample = `  onecli approvals
  onecli approvals list --fields id,state,approve_url
  onecli approvals list --vault Production`

func newApprovalsCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "approvals",
		Short: "See, collect and cancel the calls that wait for approval",
		Long: `The calls of this agent session that need your person's approval.

A call that needs approval is answered at once with 403 approval_pending:
nothing is broken and nothing was sent. OneCLI kept the call. Give your
person the answer's url and say what the call does. When they approve,
OneCLI sends the kept call itself, once, and keeps the answer for you for
15 minutes. Collect it with 'onecli approvals wait <approval_id>'.

Do not send the call again in another form: a changed call is a new
approval. To change it, cancel the old one first.

Alone, 'onecli approvals' lists what waits, as 'onecli approvals list'
does. Only a person approves or denies: no command here does.`,
		Example: approvalsListExample + `
  onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44
  onecli approvals cancel 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44`,
		Args: noSuchCommand,
		RunE: func(cmd *cobra.Command, _ []string) error { return f.listApprovals(cmd.Context(), vault) },
	}
	addSessionVaultFlag(cmd, &vault)
	cmd.AddCommand(newApprovalsListCmd(f), newApprovalsWaitCmd(f), newApprovalsCancelCmd(f))
	return cmd
}

func newApprovalsListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the calls of this session that wait for approval",
		Long: `List the calls of this agent session that wait for your person, and the
page where they approve or deny (approve_url). Lost an id? It is here.

kept says OneCLI stored the call and sends it once approved: its answer
is collected with 'onecli approvals wait <id>'. A call that is not kept
waits on the open connection of the command that made it, and that
command gets the answer. state is waiting, or sending once your person
approved and the call is on its way.

A call that has its outcome is no longer listed: 'onecli approvals wait
<id>' still answers for it, for 15 minutes.`,
		Example: approvalsListExample,
		Args:    exactArgs(),
		RunE:    func(cmd *cobra.Command, _ []string) error { return f.listApprovals(cmd.Context(), vault) },
	}
	addSessionVaultFlag(cmd, &vault)
	return cmd
}

// approvalOut is one call with its outcome, as `onecli approvals wait
// --json` prints it.
type approvalOut struct {
	ID         string             `json:"id"`
	State      string             `json:"state"`
	Method     string             `json:"method"`
	Host       string             `json:"host"`
	Path       string             `json:"path"`
	CreatedAt  string             `json:"created_at"`
	ExpiresAt  string             `json:"expires_at"`
	ApproveURL string             `json:"approve_url,omitempty"`
	Answer     *approvalAnswerOut `json:"answer"`
}

// approvalAnswerOut is the answer of a kept call. Body is text, or base64
// when BodyEncoding says so.
type approvalAnswerOut struct {
	Status       int               `json:"status"`
	Headers      map[string]string `json:"headers"`
	Body         string            `json:"body"`
	BodyEncoding string            `json:"body_encoding"`
	BodyKept     bool              `json:"body_kept"`
}

func toApprovalOut(a sessionapi.Approval) approvalOut {
	out := approvalOut{ID: a.ID, State: a.State, Method: a.Method, Host: a.Host, Path: a.Path,
		CreatedAt: a.CreatedAt, ExpiresAt: a.ExpiresAt, ApproveURL: approveLink(a.ApproveURL)}
	if a.Answer != nil {
		out.Answer = &approvalAnswerOut{Status: a.Answer.Status, Headers: a.Answer.Headers, Body: a.Answer.Body,
			BodyEncoding: a.Answer.BodyEncoding, BodyKept: a.Answer.BodyKept}
	}
	return out
}

const (
	// approvalWaitDefault is how long `approvals wait` waits when --timeout
	// says nothing: as long as a call can be approved.
	approvalWaitDefault = 15 * time.Minute
	// approvalAskGap is the least time from one read to the next. The API
	// holds a read open, so the gap is only waited out for an answer that
	// came at once.
	approvalAskGap = time.Second
	// approvalRetryGap is the wait before the next read after one that
	// failed.
	approvalRetryGap = 5 * time.Second
	// approvalAnswerTime is how long before the wait's end the API is asked
	// to answer a read it holds, so its answer is back in time.
	approvalAnswerTime = 5 * time.Second
)

// approvalWaitOptions are `onecli approvals wait <id>`.
type approvalWaitOptions struct {
	f *Factory

	Vault   string
	Timeout time.Duration
}

func newApprovalsWaitCmd(f *Factory) *cobra.Command {
	o := &approvalWaitOptions{f: f}
	cmd := &cobra.Command{
		Use:   "wait <id>",
		Short: "Wait for a call's approval and print the service's answer",
		Long: `Wait until your person answered the call with this approval id, and print
what the service answered. <id> is the approval_id of the 403
approval_pending answer. 'onecli approvals' lists the ids too.

It sends nothing: run it as often as you like. Once your person approves,
OneCLI sends the kept call itself, once. The answer stays for 15 minutes
and reads the same each time. Once you have the answer, do not send the
call again: sent again, it is a new call for your person to approve.

stdout gets the answer's body and nothing else, byte for byte as the
service sent it, so it pipes. The status goes to stderr. With --json,
stdout gets one object instead: the call, its state, and the answer's
status, headers and body (base64 when body_encoding says so).

Exit 0 means the answer was printed, whatever its status, as with curl:
a service's 500 is an answer, and so is OneCLI's own refusal when it
refused the approved call as it sent it. Read the status. stderr says
which of the two it is.

The exit code says how the wait ended:

  0   answered: the answer was printed, whatever its status
  3   no such call for this session, or its 15 minutes are over
  10  denied by your person. Nothing was sent
  11  expired: nobody answered in 15 minutes. Nothing was sent
  12  cancelled. Nothing was sent
  13  unknown: approved and sent, and no answer came back. It may have
      run: check before sending it again
  14  still waiting when --timeout passed. Run it again

An agent's own limit on one command is often shorter than 15 minutes:
give a shorter --timeout and run it again on exit 14.`,
		Example: `  onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44
  onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44 --timeout 90s
  onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44 | jq .id
  onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44 --json`,
		Args: exactArgs("<id>"),
		RunE: func(cmd *cobra.Command, args []string) error { return o.run(cmd.Context(), args[0]) },
	}
	cmd.Flags().DurationVar(&o.Timeout, "timeout", approvalWaitDefault, "The longest to wait for the call's outcome")
	addSessionVaultFlag(cmd, &o.Vault)
	return cmd
}

// gatewayErrorHeader names the error of an answer OneCLI wrote itself. Only
// OneCLI sets it: a service's header of that name is never passed on, so
// an answer that carries it is not the service's.
const gatewayErrorHeader = "x-onecli-error"

func (o *approvalWaitOptions) run(ctx context.Context, id string) error {
	f := o.f
	if err := checkApprovalID(id); err != nil {
		return err
	}
	if o.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	a, err := f.sessionAccessFor(ctx, o.Vault, false)
	if err != nil {
		return err
	}
	call, err := o.await(ctx, a, id)
	if err != nil {
		return err
	}
	if call.State != sessionapi.StateAnswered {
		return o.outcome(call, id)
	}
	if call.Answer == nil {
		return errors.New("the server said the call was answered and sent no answer")
	}
	p := f.Printer()
	if p.ForcedJSON() {
		return p.Print(toApprovalOut(call), nil)
	}
	body, err := call.Answer.Bytes()
	if err != nil {
		return err
	}
	status := strconv.Itoa(call.Answer.Status)
	if code := call.Answer.Headers[gatewayErrorHeader]; code != "" {
		p.Stderr("onecli: the call was approved, and OneCLI answered it with its own error, " +
			output.Clean(code) + ", status " + status + ". This is not the service's answer")
	} else {
		p.Stderr("onecli: the call was approved and sent. Its answer has status " + status)
	}
	if !call.Answer.BodyKept {
		p.Stderr("onecli: the answer's body was not kept: it was larger than 1 MiB, or your organization's kept calls were at their size limit. --json gives what was kept")
	}
	_, err = f.Streams.Out.Write(body)
	return err
}

// await reads the call until it has its outcome or the timeout passed, and
// returns the last it read. The API holds each read open while the call
// waits, so this asks seldom and still returns the moment a person
// answers. A read that failed for now (no answer, a 5xx, a 408, a 429) is
// made again while time is left. With no answer at all it returns the
// last failure. Every read and pause takes no longer than the time that
// is left, so the wait ends when --timeout says.
func (o *approvalWaitOptions) await(ctx context.Context, a sessionAccess, id string) (sessionapi.Approval, error) {
	// Time waited is the time each read took and the pauses. The pauses
	// are counted, not measured, so a test's sleep ends too.
	var waited time.Duration
	var last *sessionapi.Approval
	var failure error
	var notExtended bool
	for waited < o.Timeout {
		left := o.Timeout - waited
		asked := time.Now()
		inTime, cancel := context.WithTimeout(ctx, left)
		// A session whose end could not be moved still lasts the time it
		// had, so the wait goes on, and says once why it may end early.
		// Running out of the wait's own time is not such a failure.
		if err := a.keepAlive(inTime); err != nil && inTime.Err() == nil && !notExtended {
			notExtended = true
			o.f.Printer().Warn("could not move this session's end forward (" + err.Error() +
				"), so the wait lasts only while the session does")
		}
		call, err := a.client.Approval(inTime, a.token, id, left-approvalAnswerTime)
		cancel()
		took := time.Since(asked)
		waited += took
		pause := max(0, approvalAskGap-took)
		refused, _ := errors.AsType[*sessionapi.Error](err)
		switch {
		case ctx.Err() != nil:
			return sessionapi.Approval{}, ctx.Err()
		case err == nil && sessionapi.Settled(call.State):
			return call, nil
		case err == nil:
			if last == nil && call.State == sessionapi.StateWaiting {
				o.tellWaiting(call)
			}
			last = &call
		case errors.Is(err, sessionapi.ErrRunEnded) || refused != nil && refusedForGood(refused):
			return sessionapi.Approval{}, approvalFail(err)
		case refused != nil:
			failure, pause = err, max(approvalRetryGap, time.Duration(refused.RetryAfter)*time.Second)
		default:
			failure, pause = err, approvalRetryGap
		}
		// The last pause is cut to the time left: the wait ends when
		// --timeout says, and not before.
		if pause = min(pause, o.Timeout-waited); pause > 0 {
			if err := o.f.sleep(ctx, pause); err != nil {
				return sessionapi.Approval{}, err
			}
			waited += pause
		}
	}
	if last == nil {
		return sessionapi.Approval{}, approvalFail(failure)
	}
	return *last, nil
}

// tellWaiting says once, on stderr, where the call's person answers it.
func (o *approvalWaitOptions) tellWaiting(call sessionapi.Approval) {
	line := "onecli: waiting for your person to approve or deny"
	if link := approveLink(call.ApproveURL); link != "" {
		line += " at: " + link
	}
	o.f.Printer().Stderr(line)
}

// outcome is how a wait ends for a call that has no answer to print: the
// error, with its own exit code, that says what became of the call.
func (o *approvalWaitOptions) outcome(call sessionapi.Approval, id string) error {
	switch call.State {
	case sessionapi.StateDenied:
		return &cliError{code: exitcode.CodeApprovalDenied, exit: exitcode.ApprovalDenied,
			msg:    "your person denied this call: nothing was sent",
			action: "do not send it again on your own, and do not look for another way round"}
	case sessionapi.StateExpired:
		return &cliError{code: exitcode.CodeApprovalExpired, exit: exitcode.ApprovalExpired,
			msg:    "nobody answered this call in 15 minutes: nothing was sent",
			action: "when your person is there, send the call again: it gets a new approval id"}
	case sessionapi.StateCancelled:
		return &cliError{code: exitcode.CodeApprovalCancelled, exit: exitcode.ApprovalCancelled,
			msg:    "this call was cancelled: nothing was sent",
			action: "send the call again if it is still wanted: it gets a new approval id"}
	case sessionapi.StateUnknown:
		return &cliError{code: exitcode.CodeApprovalUnknown, exit: exitcode.ApprovalUnknown,
			msg:    "the call was approved and sent, and no answer came back: it may have run",
			action: "check whether it took effect before sending it again"}
	case sessionapi.StateWaiting, sessionapi.StateSending:
		action := "run it again, it sends nothing: '" + approvalWaitCommand(id, o.Vault) + "'"
		if link := approveLink(call.ApproveURL); link != "" && call.State == sessionapi.StateWaiting {
			action += ". Your person approves or denies at: " + link
		}
		return &cliError{code: exitcode.CodeApprovalPending, exit: exitcode.ApprovalPending,
			msg: "the call still has no outcome after " + o.Timeout.String() + ": it is " + call.State, action: action}
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error,
		msg: "the call is in a state this onecli does not know", action: "update onecli: 'onecli update'"}
}

// approvalCancelledOut is what `onecli approvals cancel` prints.
type approvalCancelledOut struct {
	ID        string `json:"id"`
	Cancelled bool   `json:"cancelled"`
}

var approvalCancelledView = output.Message(func(r approvalCancelledOut, st output.Style) string {
	return st.Success("Cancelled the call " + r.ID + ". Nothing was sent.")
})

func newApprovalsCancelCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "cancel <id>",
		Short: "Take back a call that waits for approval",
		Long: `Cancel a call OneCLI kept for this session while it still waits for your
person. Nothing is sent, and the call leaves their approve page. <id> is
its approval id.

Cancel a call before you send it again in a changed form: a changed call
is a new approval, and the old one would still wait to be approved.
(Sending the new call with the header 'X-OneCLI-Replaces: <id>' does the
same in one step.)

Cancelling a cancelled call succeeds. A call that is being sent, or has
its outcome, cannot be cancelled (CONFLICT, exit 4): 'onecli approvals
wait <id>' says what became of it.`,
		Example: `  onecli approvals cancel 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44
  onecli approvals cancel 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44 --dry-run`,
		Args: exactArgs("<id>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkApprovalID(id); err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would cancel the call",
					map[string]any{"method": "DELETE", "path": "/v2/agent-sessions/me/approvals/" + id})
			}
			a, err := f.sessionAccessFor(cmd.Context(), vault, false)
			if err != nil {
				return err
			}
			if err := a.client.CancelApproval(cmd.Context(), a.token, id); err != nil {
				failed := approvalFail(err)
				if ce, ok := errors.AsType[*cliError](failed); ok && ce.exit == exitcode.Conflict {
					ce.action = "it is being sent or has its outcome: '" + approvalWaitCommand(id, vault) + "' says which"
				}
				return failed
			}
			return f.Printer().Print(approvalCancelledOut{ID: id, Cancelled: true}, approvalCancelledView)
		},
	}
	addDryRunFlag(cmd, &dryRun)
	addSessionVaultFlag(cmd, &vault)
	return cmd
}
