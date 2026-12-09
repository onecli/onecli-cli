package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// `onecli demo` is the signed-in person's free hosted demo sandbox, over
// /v2/demo-sandbox: a box that already holds an agent session on a vault of
// theirs. It is a showcase for a first run, not a way to manage sandboxes:
// a preview that may change or be removed, listed as one.

// demoCommandMax is the longest command `demo run` sends, in characters.
const demoCommandMax = 4000

// The codes of a refused demo call, beyond the shared ones.
const (
	codeDemoLimit         = "DEMO_SANDBOX_LIMIT"
	codeDemoStarting      = "DEMO_SANDBOX_STARTING"
	codeDemoNoVault       = "DEMO_SANDBOX_NO_VAULT"
	codeDemoFull          = "DEMO_SANDBOX_FULL"
	codeDemoNotConfigured = "DEMO_SANDBOX_NOT_CONFIGURED"
	codeDemoProvider      = "DEMO_SANDBOX_PROVIDER"
	codeDemoNotOffered    = "DEMO_SANDBOX_NOT_OFFERED"
	codeNoDemo            = "NO_DEMO_SANDBOX"
)

// actionOwnSandbox is the way on when no demo sandbox can be had: a
// sandbox of the person's own, given the token of an agent session. Never
// this machine: the one running the demo holds the person's key.
const actionOwnSandbox = "use a sandbox of their own instead: 'onecli vaults list', then " +
	"'onecli sessions create --vault <vault> --services all' and run 'ONECLI_API_HOST=<api> onecli connect --token -' inside that sandbox with the token and the API it prints"

// demoOut is a demo sandbox as the CLI prints it.
type demoOut struct {
	SandboxID   string `json:"sandbox_id"`
	State       string `json:"state"`
	SessionID   string `json:"session_id"`
	SessionName string `json:"session_name"`
	VaultID     string `json:"vault_id"`
	Provider    string `json:"provider"`
	CreatedAt   string `json:"created_at"`
	EndsAt      string `json:"ends_at"`
}

func toDemoOut(s api.DemoSandbox) demoOut {
	return demoOut{SandboxID: s.ID, State: s.State, SessionID: s.SessionID, SessionName: s.SessionName,
		VaultID: s.VaultID, Provider: s.Provider, CreatedAt: s.CreatedAt, EndsAt: s.EndsAt}
}

// demoRunOut is what `demo run` prints as JSON.
type demoRunOut struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

// demoOpenOut is what `demo open` prints as JSON. DesktopURL signs its
// holder in to the sandbox's desktop until ExpiresAt, so it is printed
// only when no browser opened it.
type demoOpenOut struct {
	DesktopURL string `json:"desktop_url,omitempty"`
	ExpiresAt  string `json:"expires_at"`
	Opened     bool   `json:"opened"`
}

// demoEndedOut is what `demo end` prints as JSON.
type demoEndedOut struct {
	Deleted bool `json:"deleted"`
}

var demoView = output.Detail(
	output.Column{Title: "Sandbox", Key: "sandbox_id"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "Session", Key: "session_name"},
	output.Column{Title: "Session id", Key: "session_id"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Provider", Key: "provider"},
	output.Column{Title: "Started", Key: "created_at", Time: true},
	output.Column{Title: "Ends", Key: "ends_at", Time: true},
).Footer(func(_ any, st output.Style) string {
	return "Open its desktop:    " + st.Cyan("onecli demo open") + "\n" +
		"Run a command in it: " + st.Cyan("onecli demo run -- <command>") + "\n" +
		"End it:              " + st.Cyan("onecli demo end") + "\n"
})

var demoOpenView = output.Message(func(o demoOpenOut, st output.Style) string {
	if o.Opened {
		return st.Success("Opened your demo sandbox's desktop in your browser") + "\n" +
			st.Dim("Nothing opened? Print a link instead: ") + st.Cyan("onecli demo open --no-open") + "\n"
	}
	return "Open this link in your browser within 10 minutes:\n\n" + o.DesktopURL + "\n\n" +
		st.Dim("It signs you in to the sandbox. Do not share it.") + "\n"
})

var demoEndedView = output.Message(func(_ demoEndedOut, st output.Style) string {
	return st.Success("Ended your demo sandbox") + "\n"
})

func newDemoCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("demo", "Try OneCLI in a free hosted demo sandbox (preview)",
		newDemoStartCmd(f), newDemoStatusCmd(f), newDemoOpenCmd(f), newDemoRunCmd(f), newDemoEndCmd(f))
	cmd.Long = `Your free hosted demo sandbox, where this OneCLI offers one: a box that is
already holds an agent session on a vault of yours, to try OneCLI in.
Each person gets one, once. It uses the key 'onecli login' saved.

This is a preview: it may change or be removed.`
	cmd.Example = `  onecli demo start
  onecli demo open
  onecli demo run -- curl -s https://httpbin.org/bearer
  onecli demo end`
	return cmd
}

func newDemoStartCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start your demo sandbox, or show the one running",
		Long: `Start your free demo sandbox, and wait until it is connected: it takes
some seconds. When one is running already, it shows that one and starts
nothing. Each person gets one demo sandbox.`,
		Example: `  onecli demo start
  onecli demo start --fields sandbox_id,ends_at`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would start your demo sandbox, or show the one running",
					map[string]any{"method": http.MethodPost, "path": "/v2/demo-sandbox"})
			}
			if f.Streams.StderrIsTerminal() && !f.Printer().ForcedJSON() {
				f.Printer().Stderr(f.Streams.ErrStyle().Dim("Starting your demo sandbox. This takes some seconds..."))
			}
			sb, err := client.StartDemoSandbox(cmd.Context())
			if err != nil {
				return demoFail(err, demoStart)
			}
			return f.Printer().Print(toDemoOut(sb), demoView)
		},
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newDemoStatusCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show your running demo sandbox",
		Long:  "Show your running demo sandbox: its agent session, and when it ends.",
		Example: `  onecli demo status
  onecli demo status --fields state,ends_at`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			sb, err := client.DemoSandbox(cmd.Context())
			if err != nil {
				return demoFail(err, demoRead)
			}
			return f.Printer().Print(toDemoOut(sb), demoView)
		},
	}
}

func newDemoOpenCmd(f *Factory) *cobra.Command {
	var noOpen, dryRun bool
	cmd := &cobra.Command{
		Use:   "open",
		Short: "Open your demo sandbox's desktop in your browser",
		Long: `Open the desktop of your demo sandbox in your browser, signed in already.

Each run makes a fresh link that works for 10 minutes. The link signs its
holder in to the sandbox, so it is printed only when it was not opened:
with --no-open, or where no browser opens. Do not share it.

As JSON it has opened, expires_at, and desktop_url when the link was not
opened.`,
		Example: `  onecli demo open
  onecli demo open --no-open`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would make a link to your demo sandbox's desktop",
					map[string]any{"method": http.MethodPost, "path": "/v2/demo-sandbox/desktop"})
			}
			link, err := client.OpenDemoSandboxDesktop(cmd.Context())
			if err != nil {
				return demoFail(err, demoOpen)
			}
			// The system's opener gets the link as one argument: https only, so
			// it names no local file, other program or flag. The error never
			// repeats the link: it holds a sign-in token.
			if validate.URL(link.URL) != nil || !strings.HasPrefix(link.URL, "https://") {
				return errors.New("the server sent a desktop link that is not https, so it was not opened")
			}
			out := demoOpenOut{ExpiresAt: link.ExpiresAt}
			if !noOpen {
				out.Opened = f.OpenBrowser(link.URL) == nil
			}
			if !out.Opened {
				out.DesktopURL = link.URL
			}
			return f.Printer().Print(out, demoOpenView)
		},
	}
	cmd.Flags().BoolVar(&noOpen, "no-open", false, "Print the link without opening a browser")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newDemoRunCmd(f *Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run [flags] -- <command>",
		Short: "Run one shell command in your demo sandbox",
		Long: `Run one shell command in your demo sandbox: the words after -- joined
with spaces, or one quoted string, at most 4,000 characters. A command
still running after 45 seconds is stopped, and exits 124.

At a terminal it prints the command's output. Otherwise it prints JSON:
exit_code, stdout, stderr and truncated (true when the output was cut at
64 KB). Either way, onecli demo run ends with the command's own exit
code. A refused call prints nothing on stdout, and the error on stderr.`,
		Example: `  onecli demo run -- curl -s https://httpbin.org/bearer
  onecli demo run -- 'echo one && echo two'
  onecli demo run --fields exit_code,stdout -- ls`,
		RunE: func(cmd *cobra.Command, args []string) error {
			command, err := demoCommand(args)
			if err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			res, err := client.RunInDemoSandbox(cmd.Context(), command)
			if err != nil {
				return demoFail(err, demoRun)
			}
			if err := f.printDemoRun(demoRunOut(res)); err != nil {
				return err
			}
			if res.ExitCode != 0 {
				return &exitStatus{code: res.ExitCode}
			}
			return nil
		},
	}
	// Flags after the command belong to the command.
	cmd.Flags().SetInterspersed(false)
	return cmd
}

// demoCommand joins what follows -- into the one command sent. Errors
// never repeat the command: it may hold a secret.
func demoCommand(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	command := strings.Join(args, " ")
	if strings.TrimSpace(command) == "" {
		return "", validationErr("no command given: use 'onecli demo run -- <command>'")
	}
	if strings.ContainsRune(command, 0) {
		return "", validationErr("the command must not contain a NUL byte")
	}
	if n := utf8.RuneCountInString(command); n > demoCommandMax {
		return "", validationErr(fmt.Sprintf("the command is %d characters; the limit is %d. Split it into shorter commands", n, demoCommandMax))
	}
	return command, nil
}

// printDemoRun prints what a command run in the demo sandbox answered: as
// JSON, or for a person its output on stdout and its errors on stderr, as
// if it ran here, with escape sequences taken out.
func (f *Factory) printDemoRun(r demoRunOut) error {
	p := f.Printer()
	if p.JSON() {
		return p.Print(r, nil)
	}
	if _, err := io.WriteString(f.Streams.Out, output.CleanText(r.Stdout)); err != nil {
		return err
	}
	_, _ = io.WriteString(f.Streams.Err, output.CleanText(r.Stderr))
	if r.Truncated {
		p.Warn("the output was cut at 64 KB")
	}
	return nil
}

func newDemoEndCmd(f *Factory) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "end",
		Short: "End your demo sandbox",
		Long: `End your demo sandbox at once: the box is deleted and its agent
session ended. You cannot start another one.`,
		Example: `  onecli demo end
  onecli demo end --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would end your demo sandbox",
					map[string]any{"method": http.MethodDelete, "path": "/v2/demo-sandbox"})
			}
			if err := client.EndDemoSandbox(cmd.Context()); err != nil {
				return demoFail(err, demoRead)
			}
			return f.Printer().Print(demoEndedOut{Deleted: true}, demoEndedView)
		},
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// demoCall is the /v2/demo-sandbox call a refusal answered.
type demoCall int

const (
	demoStart demoCall = iota
	demoRead
	demoRun
	demoOpen
)

// demoFail turns a refusal from /v2/demo-sandbox into an error with a code
// and the next step. On start, a 404 can only mean this OneCLI offers no
// demo sandbox (the route is not in its build). A 401 or 403 reads as for
// any owner call.
func demoFail(err error, call demoCall) error {
	e, ok := errors.AsType[*api.APIError](err)
	if !ok {
		return err
	}
	fail := func(code string, exit int, msg, action string) error {
		return &cliError{code: code, exit: exit, msg: msg, action: action}
	}
	switch e.StatusCode {
	case http.StatusNotFound:
		if call == demoStart {
			return fail(codeDemoNotOffered, exitcode.NotFound, "this OneCLI does not offer a demo sandbox",
				"tell the person, then "+actionOwnSandbox)
		}
		return fail(codeNoDemo, exitcode.NotFound, "you have no running demo sandbox",
			"start one with 'onecli demo start'; if that answers "+codeDemoNotOffered+", this OneCLI does not offer demo sandboxes")
	case http.StatusConflict:
		switch {
		case e.HasIssue("demo_sandbox_limit"):
			return fail(codeDemoLimit, exitcode.Conflict, e.Message,
				"tell the person their free demo sandbox was used up, then offer to "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_starting"):
			return fail(codeDemoStarting, exitcode.Conflict, e.Message,
				"wait 10 seconds, then run 'onecli demo start' again: it shows the sandbox once it is connected")
		case e.HasIssue("demo_sandbox_no_vault"):
			return fail(codeDemoNoVault, exitcode.Conflict, e.Message,
				"tell the person they have no vault that only they use, so no demo sandbox can connect; offer to "+actionOwnSandbox)
		}
		return fail(exitcode.CodeConflict, exitcode.Conflict, e.Message, "check 'onecli demo status', then try again")
	case http.StatusUnprocessableEntity:
		return fail(exitcode.CodeValidation, exitcode.Error, e.Message,
			fmt.Sprintf("send one non-empty command of at most %d characters after --", demoCommandMax))
	case http.StatusTooManyRequests:
		wait, limit := "wait a minute", ""
		switch call {
		case demoStart:
			wait, limit = "wait a few minutes", ": start allows 5 calls in 10 minutes"
		case demoRun:
			limit = ": run allows 30 commands a minute"
		case demoOpen:
			limit = ": open allows 10 links a minute"
		}
		return fail(exitcode.CodeRateLimited, exitcode.Error, e.Message, waitAction(e.RetryAfter, wait)+", then try again"+limit)
	case http.StatusServiceUnavailable:
		switch {
		case e.HasIssue("demo_sandbox_full"):
			return fail(codeDemoFull, exitcode.Error, e.Message,
				"every demo sandbox is in use: try again in a few minutes, or "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_not_configured"):
			return fail(codeDemoNotConfigured, exitcode.Error, e.Message,
				"demo sandboxes are not set up on this OneCLI, so retrying will not help: tell the person, then "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_provider") && call == demoRun:
			return fail(codeDemoProvider, exitcode.Error, e.Message,
				"the sandbox did not answer, and the command may have run: check before you try again in a minute")
		case e.HasIssue("demo_sandbox_provider") && call == demoOpen:
			return fail(codeDemoProvider, exitcode.Error, e.Message,
				"the sandbox's desktop did not answer: try 'onecli demo open' again in a minute")
		case e.HasIssue("demo_sandbox_provider"):
			return fail(codeDemoProvider, exitcode.Error, e.Message,
				"the sandbox provider failed: try again in a minute; if it keeps failing, "+actionOwnSandbox)
		}
		return fail(exitcode.CodeUnavailable, exitcode.Error, e.Message, "try again in a minute")
	}
	return apiFail(e)
}
