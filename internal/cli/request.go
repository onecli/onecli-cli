package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// requestOptions are `onecli request`: ask a person for one more service,
// or for more time, and wait for the answer.
type requestOptions struct {
	f *Factory

	MoreTime string
	Reason   string
	Timeout  time.Duration
	NoWait   bool
	DryRun   bool
}

func newRequestCmd(f *Factory) *cobra.Command {
	o := &requestOptions{f: f}
	cmd := &cobra.Command{
		Use:   "request (<service> | --more-time <long>)",
		Short: "Ask your person for a service, or for more time",
		Long: `Ask your person for something this agent session lacks, and wait for
their answer:

  a service      its id (from a refused call's request_command), an app
                 (github, gmail) or a host (api.example.com)
  more time      --more-time 2h moves the session's end date that far on

It prints the link your person opens, then waits until they allow or deny
it (--timeout, 15 minutes). With --no-wait it returns at once: asking for
the same thing again answers the same request, so run it again to see how
it went. Never ask your person for the key itself.

Exit code 0 means allowed. Denied is ACCESS_DENIED (5), and a request
nobody answered in time is EXPIRED (1).`,
		Example: `  onecli request github
  onecli request api.example.com --reason "to read the open invoices"
  onecli request --more-time 2h
  onecli request github --no-wait --fields status,url`,
		Args: optionalArg("service"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseEmpty(cmd, "more-time", "reason"); err != nil {
				return err
			}
			service := ""
			if len(args) == 1 {
				service = args[0]
			}
			return o.run(cmd.Context(), service)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.MoreTime, "more-time", "", "Ask for this much `longer`, not for a service: 30m, 2h, 7d")
	fl.StringVar(&o.Reason, "reason", "", "Why you ask, in a few `words` your person reads (at most 500 characters)")
	fl.DurationVar(&o.Timeout, "timeout", 15*time.Minute, "How long to wait for the answer")
	fl.BoolVar(&o.NoWait, "no-wait", false, "Print the request and its link, and do not wait for the answer")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show the request that would be sent, without sending it")
	return cmd
}

// wantedRE is what a session may ask for by word: a service id, an app
// id or a host.
var wantedRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// requestResult is what `onecli request` prints.
type requestResult struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Status      string  `json:"status"`
	Service     string  `json:"service,omitempty"`
	MoreSeconds int     `json:"more_seconds,omitempty"`
	Reason      *string `json:"reason"`
	URL         string  `json:"url"`
	ExpiresAt   string  `json:"expires_at"`
	Message     string  `json:"message"`
}

var requestView = output.Message(func(r requestResult, st output.Style) string {
	switch r.Status {
	case "allowed":
		return st.Success("Allowed: "+r.Message) + "\n"
	case "pending":
		return "Waiting for your person. They answer here:\n  " + st.Cyan(r.URL) + "\n" + st.Dim(r.Message) + "\n"
	}
	return st.Warning(r.Message) + "\n"
})

// requestPollEvery is how often a waiting request is read again.
const requestPollEvery = 5 * time.Second

func toRequestResult(r sessionapi.AccessRequest, asked string) requestResult {
	res := requestResult{ID: r.ID, Kind: r.Kind, Status: r.Status, Reason: r.Reason, URL: r.URL, ExpiresAt: r.ExpiresAt}
	what := "more time"
	if r.MoreSeconds != nil {
		res.MoreSeconds = *r.MoreSeconds
	}
	if r.Kind == "service" {
		switch {
		case r.Service != nil:
			res.Service = r.Service.ID
			what = quote(output.Clean(r.Service.Name))
		case r.Wanted != nil:
			res.Service = *r.Wanted
			what = *r.Wanted
		default:
			res.Service = asked
			what = asked
		}
	}
	switch r.Status {
	case "allowed":
		res.Message = "this session can now use " + what
		if r.Kind == "time" {
			res.Message = "this session's end date moved forward: see 'onecli status'"
		}
	case "denied":
		res.Message = "your person did not allow " + what
	case "expired":
		res.Message = "nobody answered the request for " + what + " in time"
	default:
		res.Message = "Show your person the url, exactly as printed, and wait for their answer. Do not ask for a key."
	}
	return res
}

func (o *requestOptions) run(ctx context.Context, service string) error {
	f := o.f
	var in sessionapi.Ask
	switch {
	case service != "" && o.MoreTime != "":
		return validationErr("ask for a service or for --more-time, one at a time")
	case o.MoreTime != "":
		d, err := parseLength(o.MoreTime, maxLengthDays)
		if err != nil || d < minMoreTime || d > maxSessionLife {
			return validationErr("invalid --more-time: give a length of time like 30m, 2h or 7d, from 1 minute to 90 days")
		}
		in.MoreSeconds = int(d / time.Second)
	case service == "":
		return validationErr("say what to ask for: a service (its id, an app like github, or a host), or --more-time 2h")
	default:
		service = strings.TrimSpace(service)
		if !wantedRE.MatchString(service) {
			return validationErr("invalid service: use its id, an app like github or a host like api.example.com")
		}
		in.Service = service
	}
	if len([]rune(o.Reason)) > 500 || validate.NoControlChars(o.Reason) != nil {
		return validationErr("invalid --reason: at most 500 characters, and no control characters")
	}
	in.Reason = o.Reason
	if o.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	a, err := f.heldAccess()
	if err != nil {
		return err
	}
	client, token := a.client, a.token
	if o.DryRun {
		return f.Printer().DryRun("Would ask your person, and wait for their answer", map[string]any{
			"method": "POST", "path": "/v2/access-requests", "body": in})
	}
	req, err := client.RequestAccess(ctx, token, in)
	if err != nil {
		return sessionFail(err)
	}
	if err := validate.ResourceID(req.ID); err != nil {
		return fmt.Errorf("the server's request id is not safe to use: %w", err)
	}
	if req.Status == "pending" && !o.NoWait {
		// The person needs the link now, while this waits. It goes to
		// stderr; stdout keeps the one final answer.
		f.announceRequest(toRequestResult(req, service))
		if req, err = o.wait(ctx, client, token, req); err != nil {
			return err
		}
	}
	res := toRequestResult(req, service)
	switch req.Status {
	case "denied":
		return &cliError{code: exitcode.CodeAccessDenied, exit: exitcode.Forbidden, msg: res.Message,
			action: "go on without it, or ask again only if your person wants you to have it"}
	case "expired":
		return &cliError{code: exitcode.CodeExpired, exit: exitcode.Error, msg: res.Message,
			action: "ask again when your person is there to answer"}
	}
	return f.Printer().Print(res, requestView)
}

// announceRequest writes the link a waiting request needs to stderr: plain
// words for a person, one JSON line for a program.
func (f *Factory) announceRequest(r requestResult) {
	if f.Streams.StderrIsTerminal() && !f.Printer().ForcedJSON() {
		st := f.Streams.ErrStyle()
		f.Printer().Stderr("Ask your person to open this link and answer:\n  " + st.Cyan(output.Clean(r.URL)) + "\nWaiting for them...")
		return
	}
	if line, err := json.Marshal(r); err == nil {
		f.Printer().Stderr(string(line))
	}
}

// wait reads the request again until a person answered it, it ran out,
// or the timeout passed.
func (o *requestOptions) wait(ctx context.Context, client *sessionapi.Client, token string, req sessionapi.AccessRequest) (sessionapi.AccessRequest, error) {
	// Time waited is counted from the sleeps, so a test's fake sleep ends too.
	var waited time.Duration
	lost := false
	for req.Status == "pending" {
		if waited >= o.Timeout {
			return req, &cliError{code: exitcode.CodeExpired, exit: exitcode.Error,
				msg:    "stopped waiting: your person has not answered yet",
				action: "the request is still open: run the same command again to wait for it"}
		}
		o.f.Sleep(requestPollEvery)
		if err := ctx.Err(); err != nil {
			return req, err
		}
		waited += requestPollEvery
		got, err := client.AccessRequest(ctx, token, req.ID)
		if err != nil {
			e, answered := errors.AsType[*sessionapi.Error](err)
			if answered && (e.StatusCode == http.StatusTooManyRequests || e.StatusCode >= 500) {
				continue
			}
			if answered || errors.Is(err, sessionapi.ErrRunEnded) || ctx.Err() != nil {
				return req, sessionFail(err)
			}
			// No answer at all (the connection was lost, the machine
			// slept): the request is still open and a person may yet
			// answer it. Keep waiting until the wait's own end.
			if !lost {
				o.f.Printer().Stderr("Lost the connection to OneCLI. Still waiting: trying again")
				lost = true
			}
			continue
		}
		req = got
	}
	return req, nil
}
