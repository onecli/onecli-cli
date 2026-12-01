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

// ManagerSandboxCmd is `onecli manager sandbox`: the free hosted demo
// sandbox of the signed-in person, over /v2/demo-sandbox.
type ManagerSandboxCmd struct {
	Create ManagerSandboxCreateCmd `cmd:"" help:"Start your free demo sandbox, or return the one already running. Can take about a minute."`
	Status ManagerSandboxStatusCmd `cmd:"" help:"Show your live demo sandbox."`
	Exec   ManagerSandboxExecCmd   `cmd:"" help:"Run one shell command in your demo sandbox. Exits with that command's exit code."`
	Delete ManagerSandboxDeleteCmd `cmd:"" help:"End your demo sandbox."`
}

const (
	// The server may hold create open for about a minute, and exec for 60 s.
	sandboxCreateTimeout = 120 * time.Second
	sandboxExecTimeout   = 90 * time.Second
	sandboxCommandMax    = 4000

	codeSandboxLimit         = "DEMO_SANDBOX_LIMIT"
	codeSandboxFull          = "DEMO_SANDBOX_FULL"
	codeSandboxNotConfigured = "DEMO_SANDBOX_NOT_CONFIGURED"
	codeSandboxProvider      = "DEMO_SANDBOX_PROVIDER"
	codeSandboxNotOffered    = "DEMO_SANDBOX_NOT_OFFERED"
	codeSandboxNone          = "NO_DEMO_SANDBOX"

	actionOwnSandbox = "connect a sandbox of their own instead: 'onecli manager vaults list', then 'onecli manager tokens create --vault <id>' and run its install_command inside that sandbox"
)

type managerSandbox struct {
	SandboxID string  `json:"sandbox_id"`
	State     string  `json:"state"`
	AgentID   *string `json:"agent_id"`
	AgentName *string `json:"agent_name"`
	VaultID   string  `json:"vault_id"`
	Provider  string  `json:"provider"`
	CreatedAt string  `json:"created_at"`
	EndsAt    *string `json:"ends_at"`
}

type managerSandboxExec struct {
	ExitCode  int    `json:"exit_code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

type managerSandboxDeleted struct {
	Deleted bool `json:"deleted"`
}

func managerSandboxOutput(s api.DemoSandbox) managerSandbox {
	return managerSandbox{SandboxID: s.ID, State: s.State, AgentID: s.AgentID, AgentName: s.AgentName, VaultID: s.VaultID, Provider: s.Provider, CreatedAt: s.CreatedAt, EndsAt: s.EndsAt}
}

// sandboxFail turns a refusal from /v2/demo-sandbox into an error with a
// code and a next step. create is true for POST /v2/demo-sandbox, where a
// 404 can only mean the install has no demo sandboxes.
func sandboxFail(err error, create bool) error {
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
		if create {
			return fail(codeSandboxNotOffered, exitcode.NotFound, "this OneCLI does not offer a demo sandbox", "tell the person, then "+actionOwnSandbox)
		}
		return fail(codeSandboxNone, exitcode.NotFound, "you have no live demo sandbox", "start one with 'onecli manager sandbox create'; if that answers "+codeSandboxNotOffered+", this OneCLI does not offer demo sandboxes")
	case http.StatusConflict:
		if e.HasIssue("demo_sandbox_limit") {
			return fail(codeSandboxLimit, exitcode.Conflict, e.Message, "tell the person their free demo sandbox was used up, then offer to "+actionOwnSandbox)
		}
		return fail(exitcode.CodeConflict, exitcode.Conflict, e.Message, "check 'onecli manager sandbox status', then try again")
	case http.StatusUnprocessableEntity:
		return fail(exitcode.CodeValidation, exitcode.Error, e.Message, fmt.Sprintf("send one non-empty command of at most %d characters after --", sandboxCommandMax))
	case http.StatusTooManyRequests:
		action := "wait a minute, then try again: exec allows 30 calls a minute"
		if e.RetryAfter > 0 {
			action = fmt.Sprintf("wait %d seconds, then try again: exec allows 30 calls a minute", e.RetryAfter)
		}
		return fail(codeRateLimited, exitcode.Error, e.Message, action)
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

// ManagerSandboxCreateCmd is `onecli manager sandbox create`.
type ManagerSandboxCreateCmd struct {
	ManagerOutput `embed:""`
	DryRun        bool `name:"dry-run" help:"Preview without starting a sandbox."`
}

func (c *ManagerSandboxCreateCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	if c.DryRun {
		return out.WriteDryRun("Would start your demo sandbox, or return the one already running", map[string]any{"method": "POST", "path": "/v2/demo-sandbox"})
	}
	client.SetTimeout(sandboxCreateTimeout)
	sb, err := client.CreateDemoSandbox(newContext())
	if err != nil {
		return sandboxFail(err, true)
	}
	return writeShaped(out, managerSandboxOutput(sb), c.Fields, c.Quiet)
}

// ManagerSandboxStatusCmd is `onecli manager sandbox status`.
type ManagerSandboxStatusCmd struct {
	ManagerOutput `embed:""`
}

func (c *ManagerSandboxStatusCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	sb, err := client.GetDemoSandbox(newContext())
	if err != nil {
		return sandboxFail(err, false)
	}
	return writeShaped(out, managerSandboxOutput(sb), c.Fields, c.Quiet)
}

// ManagerSandboxExecCmd is `onecli manager sandbox exec -- <command>`.
//
// When the call itself worked, the CLI exits with the command's own exit
// code and stdout holds the result JSON. When the call was refused, stdout
// is empty and stderr holds the error JSON.
type ManagerSandboxExecCmd struct {
	ManagerOutput `embed:""`
	Command       []string `arg:"" optional:"" passthrough:"" name:"command" help:"The shell command, after --: several words (joined with spaces) or one quoted string, at most 4,000 characters. The CLI exits with this command's exit code; stdout then holds exit_code, stdout, stderr and truncated. A refused call prints nothing on stdout and an error with code and action on stderr."`
}

// sandboxCommand joins what follows -- into the one command text.
func sandboxCommand(args []string) (string, error) {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	command := strings.Join(args, " ")
	if strings.TrimSpace(command) == "" {
		return "", validationErr("a command is required: onecli manager sandbox exec -- <command>")
	}
	if strings.ContainsRune(command, 0) {
		return "", validationErr("the command must not contain a NUL byte")
	}
	if n := utf8.RuneCountInString(command); n > sandboxCommandMax {
		return "", validationErr(fmt.Sprintf("the command is %d characters; the limit is %d. Split it into shorter commands", n, sandboxCommandMax))
	}
	return command, nil
}

func (c *ManagerSandboxExecCmd) Run(out *output.Writer) error {
	command, err := sandboxCommand(c.Command)
	if err != nil {
		return err
	}
	client, err := managerClient()
	if err != nil {
		return err
	}
	client.SetTimeout(sandboxExecTimeout)
	res, err := client.ExecDemoSandbox(newContext(), command)
	if err != nil {
		return sandboxFail(err, false)
	}
	result := managerSandboxExec{ExitCode: res.ExitCode, Stdout: res.Stdout, Stderr: res.Stderr, Truncated: res.Truncated}
	if err := writeShaped(out, result, c.Fields, c.Quiet); err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return &exitStatus{code: res.ExitCode}
	}
	return nil
}

// ManagerSandboxDeleteCmd is `onecli manager sandbox delete`.
type ManagerSandboxDeleteCmd struct {
	ManagerOutput `embed:""`
	DryRun        bool `name:"dry-run" help:"Preview without ending the sandbox."`
}

func (c *ManagerSandboxDeleteCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	if c.DryRun {
		return out.WriteDryRun("Would end your demo sandbox", map[string]any{"method": "DELETE", "path": "/v2/demo-sandbox"})
	}
	if err := client.DeleteDemoSandbox(newContext()); err != nil {
		return sandboxFail(err, false)
	}
	return writeShaped(out, managerSandboxDeleted{Deleted: true}, c.Fields, c.Quiet)
}
