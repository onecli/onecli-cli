package cli

import (
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// confirm asks before a change that cannot be undone. With --yes it does
// not ask. When no one can be asked (a pipe, an agent, CI, --json) it
// refuses until --yes is given, so nothing is deleted by surprise.
func (f *Factory) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if !f.canPrompt() {
		return &cliError{code: exitcode.CodeConfirmationRequired, exit: exitcode.Error,
			msg:    "this cannot be undone, and there is no one here to confirm it",
			action: "run it again with --yes"}
	}
	ok, err := f.Streams.Confirm(question)
	if err != nil {
		return err
	}
	if !ok {
		return &cliError{code: exitcode.CodeCancelled, exit: exitcode.Error, msg: "cancelled: nothing was changed"}
	}
	return nil
}

// confirmNamed asks "<verb> <what>? <outcome>" before a change that cannot
// be undone. When a person will be asked, <what> is the resource's name
// read with name, so they see what they are about to lose; else, or when
// it cannot be read, it is "<kind> <id>".
func (f *Factory) confirmNamed(yes bool, verb, kind, id, outcome string, name func() (string, error)) error {
	what := kind + " " + id
	if f.canPrompt() && !yes {
		if n, err := name(); err == nil {
			what = quote(n) + " (" + id + ")"
		}
	}
	return f.confirm(yes, verb+" "+what+"? "+outcome)
}
