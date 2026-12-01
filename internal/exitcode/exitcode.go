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

// String codes, the "code" of a JSON error.
const (
	CodeError        = "ERROR"
	CodeAuthRequired = "AUTH_REQUIRED"
	CodeNotFound     = "NOT_FOUND"
	CodeConflict     = "CONFLICT"
	CodeForbidden    = "FORBIDDEN"
	// CodeGone marks a retired endpoint (HTTP 410): the action names the
	// replacement. Exits with Error.
	CodeGone = "GONE"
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
	// CodeRemoved marks a command this version no longer has: the action
	// names its replacement.
	CodeRemoved = "REMOVED"
	// CodeUnavailable marks an answer the server could not give (503).
	CodeUnavailable = "UNAVAILABLE"
	// CodeRateLimited marks a 429.
	CodeRateLimited = "RATE_LIMITED"
	// CodeExpired marks a sign-up or sign-in that ran out of time.
	CodeExpired = "EXPIRED"
	// CodeAccessDenied marks a sign-up the person did not approve.
	CodeAccessDenied = "ACCESS_DENIED"
	// CodeInterrupted marks a command stopped by Ctrl+C or SIGTERM.
	CodeInterrupted = "INTERRUPTED"
)
