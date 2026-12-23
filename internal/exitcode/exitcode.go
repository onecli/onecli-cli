// Package exitcode holds the CLI's exit codes and the string codes of its
// JSON errors. Both are a contract with scripts and agents: never renumber
// or rename one.
package exitcode

// Exit codes.
const (
	Success      = 0
	Error        = 1
	AuthRequired = 2
	NotFound     = 3
	Conflict     = 4
	Forbidden    = 5
	// Interrupted is 128 + SIGINT, as shells report it.
	Interrupted = 130
)

// The exit codes of 'onecli approvals wait' for a call it has no answer
// of: one for each way the wait can end.
const (
	ApprovalDenied    = 10
	ApprovalExpired   = 11
	ApprovalCancelled = 12
	// ApprovalUnknown: the call was sent, and may have run.
	ApprovalUnknown = 13
	// ApprovalPending: the wait's time ran out, and the call still waits.
	ApprovalPending = 14
	// ApprovalCommandApproved: the person approved the whole command, and
	// the call was not sent: the command is run again.
	ApprovalCommandApproved = 15
)

// String codes, the "code" of a JSON error.
const (
	CodeError        = "ERROR"
	CodeAuthRequired = "AUTH_REQUIRED"
	// CodeSessionPaused marks an agent session that is paused, not over:
	// its token works again by itself, so nothing is to be connected.
	CodeSessionPaused = "SESSION_PAUSED"
	CodeNotFound      = "NOT_FOUND"
	CodeConflict      = "CONFLICT"
	CodeForbidden     = "FORBIDDEN"
	// CodeClaimRequired marks a command that waits for a person to claim
	// the account this machine signed up for.
	CodeClaimRequired = "CLAIM_REQUIRED"
	// CodeValidation marks input the CLI or the server refused (422).
	CodeValidation = "VALIDATION_ERROR"
	// CodeUsage marks a command line that does not parse: an unknown
	// command or flag, or a missing argument.
	CodeUsage = "USAGE_ERROR"
	// CodeConfirmationRequired marks a change that cannot be undone, asked
	// for with nobody to confirm it: run it again with --yes.
	CodeConfirmationRequired = "CONFIRMATION_REQUIRED"
	// CodeCancelled marks a change a person declined at the prompt.
	CodeCancelled = "CANCELLED"
	// CodeUnavailable marks an answer the server could not give (503).
	CodeUnavailable = "UNAVAILABLE"
	// CodeRateLimited marks a 429.
	CodeRateLimited = "RATE_LIMITED"
	// CodeInterrupted marks a command stopped by Ctrl+C or SIGTERM.
	CodeInterrupted = "INTERRUPTED"
	// The codes of 'onecli approvals wait', beside its exit codes.
	CodeApprovalDenied    = "APPROVAL_DENIED"
	CodeApprovalExpired   = "APPROVAL_EXPIRED"
	CodeApprovalCancelled = "APPROVAL_CANCELLED"
	CodeApprovalUnknown   = "APPROVAL_UNKNOWN"
	CodeApprovalPending   = "APPROVAL_PENDING"
	// CodeApprovalCommandApproved goes with ApprovalCommandApproved.
	CodeApprovalCommandApproved = "APPROVAL_COMMAND_APPROVED"
)
