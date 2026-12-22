package cli

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

const (
	// waitEvery is how often `wait` asks how the sign-up stands. A person
	// takes a minute to claim, so nothing is lost by seconds, and the
	// server gets one small call from each waiting agent.
	waitEvery = 5 * time.Second
	// waitDefault is how long `wait` waits when --timeout says nothing.
	// It is under the two minutes most agents give one command, so the
	// wait ends by itself, with the state, before the agent's own limit
	// kills it with nothing. An agent that wants longer says so.
	waitDefault = 100 * time.Second
)

// waitResult is what `onecli wait` prints: the sign-up now, and what
// changed since the agent was last told. No change means time ran out.
type waitResult struct {
	*signupOut
	// Changes are opened, claimed, expired, ends_soon and
	// connected:<service>, in that order.
	Changes []string `json:"changes"`
}

var waitView = output.Message(func(r waitResult, st output.Style) string {
	head := st.Dim("Nothing changed yet.")
	if len(r.Changes) > 0 {
		head = st.Success("Changed: " + output.Clean(strings.Join(r.Changes, ", ")))
	}
	return head + "\n" + r.text(st)
})

func newWaitCmd(f *Factory) *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Wait until the account you signed up for changes",
		Long: `Wait for news of the account 'onecli signup' made, and print how it
stands. It returns on each change: your person opened the claim link,
claimed the account, or connected a service you asked for. Run it again
for the next one. A change that happened before it started is news too,
and it returns at once. An account nobody claimed in its 7 days reads
expired: 'onecli signup' starts again.

When time runs out it prints the same state with no change, and still
succeeds. Nothing needs it: you may end your turn and look again later
with 'onecli status'.

Once a service is connected, the session your commands share takes it
on, so your next 'onecli exec' uses it.`,
		Example: `  onecli wait
  onecli wait --timeout 10m
  onecli wait --fields status,changes`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if timeout <= 0 {
				return validationErr("--timeout must be positive")
			}
			h, ok := f.signupHere()
			if !ok {
				if f.storedSignIn().err != nil {
					return f.notSignedIn()
				}
				return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
					msg: "this machine has no sign-up to wait for", action: "start one: 'onecli signup'"}
			}
			look, err := h.waitForChange(cmd.Context(), timeout)
			if err != nil {
				return err
			}
			h.tell(look, true)
			return f.Printer().Print(waitResult{signupOut: look.out.withoutLink(), Changes: append([]string{}, look.changes...)}, waitView)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", waitDefault, "The longest to wait for a change")
	return cmd
}

// waitForChange asks how the sign-up stands every waitEvery until
// something changed since the agent was last told, nothing can change
// any more, or timeout passed. A server that does not answer, or asks
// for a pause, is asked again while time is left. timeout is the longest
// it takes: an answer is waited for only as long as time is left, a
// pause that would use up what is left is not started, and what the
// sessions take on at the end has what is left too. It then returns
// the last answer it got, or with none the failure of the last ask.
// Once the account is claimed, the sessions this machine's commands
// share take on what their vaults gained.
func (h *signupHere) waitForChange(ctx context.Context, timeout time.Duration) (*signupLook, error) {
	// Time waited is the pauses and the time each answer took. The pauses
	// are counted, not measured, so a test's sleep ends too.
	var waited time.Duration
	var last *signupLook
	for {
		asked := time.Now()
		inTime, cancel := context.WithTimeout(ctx, timeout-waited)
		look, err := h.look(inTime)
		cancel()
		waited += time.Since(asked)
		answered, _ := errors.AsType[*api.APIError](err)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case look == nil && err == nil:
			return nil, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
				msg: "the sign-up of this machine is over: it is signed in like any other now", action: "see 'onecli whoami'"}
		case answered != nil && answered.StatusCode != http.StatusTooManyRequests:
			return nil, ownerFail(err)
		case err == nil:
			last = look
		}
		pause := waitEvery
		if answered != nil {
			pause = max(pause, time.Duration(answered.RetryAfter)*time.Second)
		}
		news := err == nil && (len(look.changes) > 0 || look.out.settled())
		if news || pause >= timeout-waited {
			if last == nil {
				return nil, err
			}
			if last.out.claimed() {
				inTime, cancel := context.WithTimeout(ctx, timeout-waited)
				h.f.followStoredVaults(inTime)
				cancel()
			}
			return last, nil
		}
		if err := h.f.sleep(ctx, pause); err != nil {
			return nil, err
		}
		waited += pause
	}
}

// sleep waits d as f.Sleep does, and ends at once with the context's
// error when ctx ends first: an interrupt is not kept waiting.
func (f *Factory) sleep(ctx context.Context, d time.Duration) error {
	done := make(chan struct{})
	go func() {
		f.Sleep(d)
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
