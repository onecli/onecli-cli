package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/internal/api"
	"github.com/onecli/onecli-cli/pkg/exitcode"
	"github.com/onecli/onecli-cli/pkg/output"
)

// DemoCmd is `onecli demo`: the free hosted demo sandbox of the signed-in
// person, over /v2/demo-sandbox. It is a showcase for a first run, not a
// way to manage sandboxes: a preview that may change or be removed, hidden
// from the command list. It uses the key `onecli login` saved.
type DemoCmd struct {
	Start  DemoStartCmd  `cmd:"" help:"Preview. Start your free demo sandbox, or return the one already running."`
	Status DemoStatusCmd `cmd:"" help:"Preview. Show your live demo sandbox."`
	Run    DemoRunCmd    `cmd:"" help:"Preview. Run one shell command in your demo sandbox. Exits with that command's exit code."`
	End    DemoEndCmd    `cmd:"" help:"Preview. End your demo sandbox."`
}

const (
	// The server answers start and run within a minute, the hosted edge's
	// limit: a command stops after 45 seconds.
	sandboxCallTimeout = 75 * time.Second
	sandboxCommandMax  = 4000

	codeSandboxLimit         = "DEMO_SANDBOX_LIMIT"
	codeSandboxStarting      = "DEMO_SANDBOX_STARTING"
	codeSandboxNoVault       = "DEMO_SANDBOX_NO_VAULT"
	codeSandboxFull          = "DEMO_SANDBOX_FULL"
	codeSandboxNotConfigured = "DEMO_SANDBOX_NOT_CONFIGURED"
	codeSandboxProvider      = "DEMO_SANDBOX_PROVIDER"
	codeSandboxNotOffered    = "DEMO_SANDBOX_NOT_OFFERED"
	codeSandboxNone          = "NO_DEMO_SANDBOX"

	actionOwnSandbox = "connect a sandbox of their own instead: 'onecli manager vaults list', then 'onecli manager tokens create --vault <id>' and run its install_command inside that sandbox"
)

type demoSandbox struct {
	SandboxID string `json:"sandbox_id"`
	State     string `json:"state"`
	AgentID   string `json:"agent_id"`
	AgentName string `json:"agent_name"`
	VaultID   string `json:"vault_id"`
	Provider  string `json:"provider"`
	CreatedAt string `json:"created_at"`
	EndsAt    string `json:"ends_at"`
}

type demoRunResult struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

type demoEnded struct {
	Deleted bool `json:"deleted"`
}

func demoSandboxOutput(s api.DemoSandbox) demoSandbox {
	return demoSandbox{SandboxID: s.ID, State: s.State, AgentID: s.AgentID, AgentName: s.AgentName, VaultID: s.VaultID, Provider: s.Provider, CreatedAt: s.CreatedAt, EndsAt: s.EndsAt}
}

// demoCall is the /v2/demo-sandbox call a refusal answered.
type demoCall int

const (
	demoStart demoCall = iota
	demoRead
	demoRun
)

// sandboxFail turns a refusal from /v2/demo-sandbox into an error with a
// code and a next step. On start a 404 can only mean the install has no
// demo sandboxes.
func sandboxFail(err error, call demoCall) error {
	var e *api.APIError
	if !errors.As(err, &e) {
		return err
	}
	fail := func(code string, exit int, msg, action string) error {
		return &agentError{code: code, exit: exit, msg: msg, action: action}
	}
	switch e.StatusCode {
	case http.StatusUnauthorized:
		return fail(exitcode.CodeAuthRequired, exitcode.AuthRequired, e.Message, "onecli login")
	case http.StatusForbidden:
		return fail(exitcode.CodeForbidden, exitcode.Forbidden, e.Message, "")
	case http.StatusNotFound:
		if call == demoStart {
			return fail(codeSandboxNotOffered, exitcode.NotFound, "this OneCLI does not offer a demo sandbox", "tell the person, then "+actionOwnSandbox)
		}
		return fail(codeSandboxNone, exitcode.NotFound, "you have no live demo sandbox", "start one with 'onecli demo start'; if that answers "+codeSandboxNotOffered+", this OneCLI does not offer demo sandboxes")
	case http.StatusConflict:
		switch {
		case e.HasIssue("demo_sandbox_limit"):
			return fail(codeSandboxLimit, exitcode.Conflict, e.Message, "tell the person their free demo sandbox was used up, then offer to "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_starting"):
			return fail(codeSandboxStarting, exitcode.Conflict, e.Message, "wait 10 seconds, then run 'onecli demo start' again: it returns the sandbox once it is connected")
		case e.HasIssue("demo_sandbox_no_vault"):
			return fail(codeSandboxNoVault, exitcode.Conflict, e.Message, "tell the person they have no Personal vault here, so no demo sandbox can connect; offer to "+actionOwnSandbox)
		}
		return fail(exitcode.CodeConflict, exitcode.Conflict, e.Message, "check 'onecli demo status', then try again")
	case http.StatusUnprocessableEntity:
		return fail(exitcode.CodeValidation, exitcode.Error, e.Message, fmt.Sprintf("send one non-empty command of at most %d characters after --", sandboxCommandMax))
	case http.StatusTooManyRequests:
		wait, limit := "wait a minute", ""
		switch call {
		case demoStart:
			wait, limit = "wait a few minutes", ": start allows 5 calls in 10 minutes"
		case demoRun:
			limit = ": run allows 30 commands a minute"
		}
		if e.RetryAfter > 0 {
			wait = fmt.Sprintf("wait %d seconds", e.RetryAfter)
		}
		return fail(codeRateLimited, exitcode.Error, e.Message, wait+", then try again"+limit)
	case http.StatusServiceUnavailable:
		switch {
		case e.HasIssue("demo_sandbox_full"):
			return fail(codeSandboxFull, exitcode.Error, e.Message, "every demo sandbox is in use: try again in a few minutes, or "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_not_configured"):
			return fail(codeSandboxNotConfigured, exitcode.Error, e.Message, "demo sandboxes are not set up on this OneCLI, so retrying will not help: tell the person, then "+actionOwnSandbox)
		case e.HasIssue("demo_sandbox_provider"):
			return fail(codeSandboxProvider, exitcode.Error, e.Message, "the sandbox provider failed: try again in a minute; if it keeps failing, "+actionOwnSandbox)
		}
		return fail(codeUnavailable, exitcode.Error, e.Message, "try again in a minute")
	}
	return fail(exitcode.CodeError, exitcode.Error, e.Message, "")
}

// DemoStartCmd is `onecli demo start`.
type DemoStartCmd struct {
	ManagerOutput `embed:""`
	DryRun        bool `name:"dry-run" help:"Preview without starting a sandbox."`
}

func (c *DemoStartCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	if c.DryRun {
		return out.WriteDryRun("Would start your demo sandbox, or return the one already running", map[string]any{"method": "POST", "path": "/v2/demo-sandbox"})
	}
	client.SetTimeout(sandboxCallTimeout)
	sb, err := client.CreateDemoSandbox(newContext())
	if err != nil {
		return sandboxFail(err, demoStart)
	}
	return writeShaped(out, demoSandboxOutput(sb), c.Fields, c.Quiet)
}

// DemoStatusCmd is `onecli demo status`.
type DemoStatusCmd struct {
	ManagerOutput `embed:""`
}

func (c *DemoStatusCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	sb, err := client.GetDemoSandbox(newContext())
	if err != nil {
		return sandboxFail(err, demoRead)
	}
	return writeShaped(out, demoSandboxOutput(sb), c.Fields, c.Quiet)
}

// DemoRunCmd is `onecli demo run -- <command>`.
//
// When the call itself worked, the CLI exits with the command's own exit
// code and stdout holds the result JSON. When the call was refused, stdout
// is empty and stderr holds the error JSON.
type DemoRunCmd struct {
	ManagerOutput `embed:""`
	Command       []string `arg:"" optional:"" passthrough:"" name:"command" help:"The shell command, after --: several words (joined with spaces) or one quoted string, at most 4,000 characters, stopped after 45 seconds (exit code 124). The CLI exits with this command's exit code; stdout then holds exit_code, stdout, stderr and truncated. A refused call prints nothing on stdout and an error with code and action on stderr."`
}

// sandboxCommand joins what follows -- into the one command text.
func sandboxCommand(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	command := strings.Join(args, " ")
	if strings.TrimSpace(command) == "" {
		return "", validationErr("a command is required: onecli demo run -- <command>")
	}
	if strings.ContainsRune(command, 0) {
		return "", validationErr("the command must not contain a NUL byte")
	}
	if n := utf8.RuneCountInString(command); n > sandboxCommandMax {
		return "", validationErr(fmt.Sprintf("the command is %d characters; the limit is %d. Split it into shorter commands", n, sandboxCommandMax))
	}
	return command, nil
}

func (c *DemoRunCmd) Run(out *output.Writer) error {
	command, err := sandboxCommand(c.Command)
	if err != nil {
		return err
	}
	client, err := managerClient()
	if err != nil {
		return err
	}
	client.SetTimeout(sandboxCallTimeout)
	res, err := client.ExecDemoSandbox(newContext(), command)
	if err != nil {
		return sandboxFail(err, demoRun)
	}
	result := demoRunResult{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, Truncated: res.Truncated}
	if err := writeShaped(out, result, c.Fields, c.Quiet); err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &exitStatus{code: res.ExitCode}
	}
	return nil
}

// DemoEndCmd is `onecli demo end`.
type DemoEndCmd struct {
	ManagerOutput `embed:""`
	DryRun        bool `name:"dry-run" help:"Preview without ending the sandbox."`
}

func (c *DemoEndCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	if c.DryRun {
		return out.WriteDryRun("Would end your demo sandbox", map[string]any{"method": "DELETE", "path": "/v2/demo-sandbox"})
	}
	if err := client.DeleteDemoSandbox(newContext()); err != nil {
		return sandboxFail(err, demoRead)
	}
	return writeShaped(out, demoEnded{Deleted: true}, c.Fields, c.Quiet)
}
