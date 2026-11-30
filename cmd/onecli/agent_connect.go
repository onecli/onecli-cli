package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/alecthomas/kong"
	"github.com/onecli/onecli-cli/internal/agentapi"
	"github.com/onecli/onecli-cli/internal/agentenv"
	"github.com/onecli/onecli-cli/internal/config"
	"github.com/onecli/onecli-cli/pkg/exitcode"
	"github.com/onecli/onecli-cli/pkg/output"
	"github.com/onecli/onecli-cli/pkg/validate"
)

// stdin is where a connect token given as "-" is read from.
var stdin io.Reader = os.Stdin

// ConnectCmd is `onecli connect <connect-token>`: the connect script's
// trade, in Go. The token is sent once and never written to disk.
type ConnectCmd struct {
	Token         string        `arg:"" optional:"" name:"connect-token" help:"The vault's connect token (oc_connect_...). Use - to read it from standard input."`
	Credential    string        `optional:"" name:"credential" help:"Write agent.env for an agent credential you already hold, with no trade. Use - to read it from standard input. A value given here shows in ps and shell history: deprecated."`
	FromEnv       bool          `optional:"" name:"from-env" help:"Like --credential, with the credential taken from ONECLI_AGENT_CREDENTIAL."`
	Name          string        `optional:"" name:"name" help:"The agent's name. Unset: the server picks one."`
	Replace       bool          `optional:"" name:"replace" help:"This place holds an agent on another vault: disconnect it and connect here."`
	NoProfile     bool          `optional:"" name:"no-profile" help:"Do not add the line that reads agent.env to your shell profile."`
	DryRun        bool          `optional:"" name:"dry-run" help:"Show what would be sent and written, without doing it."`
	Fields        string        `optional:"" help:"Comma-separated list of fields to include in output."`
	Quiet         string        `optional:"" name:"quiet" help:"Output only the specified field."`
	Vault         string        `name:"vault" help:"Connect to this vault using your stored API key."`
	Kind          string        `name:"kind" help:"Which agent you are: claude, codex, cursor, hermes, opencode, openclaw. Unset: guessed from your environment. Needs a connect token or --vault."`
	Provider      string        `name:"provider" help:"Provider label (1 to 32 lowercase letters, digits, dots, underscores or hyphens). Needs a connect token or --vault."`
	Timeout       time.Duration `name:"timeout" default:"15m" help:"How long to wait for approval when no token or vault is given."`
	tokenSet      bool
	credentialSet bool
}

func validationErr(msg string) error {
	return &agentError{code: exitcode.CodeValidation, exit: exitcode.Error, msg: msg}
}

// checkAgentName applies the server's rule early: 1 to 64 characters, no
// control character, and none that breaks out of a JSON string.
func checkAgentName(name string) error {
	if name == "" {
		return nil
	}
	if strings.TrimSpace(name) == "" {
		return validationErr("invalid name: must not contain only whitespace")
	}
	if len([]rune(name)) > 64 {
		return validationErr("invalid name: at most 64 characters")
	}
	if strings.ContainsAny(name, "\"\\\t\n\r") {
		return validationErr("invalid name: it cannot hold a quote, a backslash or a control character")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return validationErr("invalid name: no control characters")
		}
	}
	return nil
}

// credentialArgvNote is the deprecation note for a credential on the
// command line, where ps and shell history show it.
const credentialArgvNote = "onecli: warning: a credential given on the command line shows in ps and your shell history, " +
	"and this form will be removed. Use: --credential - (reads standard input), or --from-env with ONECLI_AGENT_CREDENTIAL set."

// readLine reads one trimmed line from stdin.
func readLine(what string) (string, error) {
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("reading the %s: %w", what, err)
	}
	return strings.TrimSpace(line), nil
}

// resolveCredential turns --credential and --from-env into the credential
// itself: "-" reads standard input, --from-env reads the environment, and a
// value on the command line still works with a deprecation note.
func (c *ConnectCmd) resolveCredential(out *output.Writer, tokenFromStdin bool) (string, error) {
	switch {
	case c.FromEnv && c.Credential != "":
		return "", validationErr("give --credential or --from-env, not both")
	case c.FromEnv:
		v := os.Getenv(agentenv.CredentialVar)
		if v == "" {
			return "", validationErr("--from-env: ONECLI_AGENT_CREDENTIAL is not set")
		}
		return v, nil
	case c.Credential == "-":
		if tokenFromStdin {
			return "", validationErr("only one value can come from standard input")
		}
		return readLine("agent credential")
	case c.Credential != "":
		out.Stderr(credentialArgvNote)
		return c.Credential, nil
	}
	return "", nil
}

func (c *ConnectCmd) AfterApply(ctx *kong.Context) error {
	for _, p := range ctx.Path {
		if p.Flag != nil && (p.Flag.Name == "vault" || p.Flag.Name == "name" || p.Flag.Name == "provider") && p.Flag.Target.String() == "" {
			return validationErr("--" + p.Flag.Name + " must not be empty")
		}
		if p.Positional != nil && p.Positional.Name == "connect-token" {
			c.tokenSet = true
		}
		if p.Flag != nil && p.Flag.Name == "credential" {
			c.credentialSet = true
		}
	}
	return nil
}

func (c *ConnectCmd) Run(out *output.Writer) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	token := c.Token
	if token == "-" {
		var err error
		if token, err = readLine("connect token"); err != nil {
			return err
		}
	}
	if (c.tokenSet || c.Token == "-") && token == "" {
		return validationErr("that is not a connect token")
	}
	if c.credentialSet && c.Credential == "" {
		return validationErr("that is not an agent credential")
	}
	if c.Vault != "" {
		if err := checkManagerID(c.Vault); err != nil {
			return err
		}
		if token != "" || c.Credential != "" || c.FromEnv {
			return validationErr("give --vault, a connect token or an agent credential, not more than one")
		}
	}
	if err := checkProvider(c.Provider); err != nil {
		return err
	}
	if c.Kind != "" && !providerRE.MatchString(c.Kind) {
		return validationErr("invalid kind: use 1 to 32 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	if token != "" && (c.Credential != "" || c.FromEnv) {
		return validationErr("give a connect token or --credential, not both")
	}
	cred, err := c.resolveCredential(out, c.Token == "-")
	if err != nil {
		return err
	}
	c.Credential = cred
	if token == "" && c.Vault == "" {
		if c.Provider != "" {
			return validationErr("--provider needs a connect token or --vault")
		}
		if c.Kind != "" {
			return validationErr("--kind needs a connect token or --vault")
		}
		if c.Replace {
			return validationErr("--replace needs a connect token or --vault")
		}
	}
	if token == "" && c.Credential == "" && c.Vault == "" {
		if c.credentialSet || c.FromEnv {
			return validationErr("that is not an agent credential")
		}
		if c.Timeout <= 0 {
			return validationErr("--timeout must be positive")
		}
		return (&SignupCmd{Name: c.Name, Timeout: c.Timeout, NoProfile: c.NoProfile, DryRun: c.DryRun, Fields: c.Fields, Quiet: c.Quiet}).Run(out)
	}
	// The value is never echoed: it may be a mistyped secret.
	if token != "" && !agentenv.ValidConnectToken(token) {
		return validationErr("that is not a connect token")
	}
	if c.Credential != "" && !agentenv.ValidCredential(c.Credential) {
		return validationErr("that is not an agent credential")
	}
	if err := checkAgentName(c.Name); err != nil {
		return err
	}
	dir, err := agentenv.Dir()
	if err != nil {
		return err
	}
	client := newAgentAPI()
	if c.Vault != "" {
		client = agentapi.New(config.APIHost())
	}
	kind := c.Kind
	if kind == "" {
		kind = detectKind(os.Environ())
	}
	in := agentapi.ConnectInput{Runtime: detectRuntime(), Replace: c.Replace, Name: c.Name, Provider: c.Provider, VaultID: c.Vault, Kind: kind}
	bearer := token
	if c.Vault != "" {
		bearer, err = managerKey()
		if err != nil {
			return err
		}
	}

	if c.DryRun {
		payload := map[string]any{
			"api":       client.BaseURL(),
			"agent_env": dir + "/" + agentenv.FileName,
			"ca_file":   dir + "/" + agentenv.CAFileName,
		}
		if token != "" || c.Vault != "" {
			payload["request"] = map[string]any{"method": "POST", "path": "/v2/agents", "body": in,
				"sends_held_credential": agentenv.HeldCredential(dir) != ""}
			return out.WriteDryRun("Would trade the connect token once for an agent credential and write agent.env (mode 0600)", payload)
		}
		payload["request"] = map[string]any{"method": "GET", "path": "/v2/agents/me"}
		return out.WriteDryRun("Would check the credential and write agent.env (mode 0600)", payload)
	}

	ctx := newContext()
	// The certificate first: with none, nothing is made.
	pem, err := fetchCA(ctx, client)
	if err != nil {
		return fmt.Errorf("could not fetch the gateway's certificate from %s: %w", client.BaseURL(), err)
	}
	caPath, err := writeCA(dir, pem)
	if err != nil {
		return err
	}

	var agent agentapi.Agent
	if token != "" || c.Vault != "" {
		held := agentenv.HeldCredential(dir)
		// The token is sent once, here, and kept nowhere after.
		a, created, err := client.Connect(ctx, bearer, held, in)
		if err != nil {
			if c.Vault != "" {
				return managerFail(err)
			}
			return connectFail(err)
		}
		if !created {
			return writeShaped(out, connectedResult{
				Connected: true,
				Created:   false,
				AgentID:   a.ID,
				Name:      a.Name,
				VaultID:   a.VaultID,
				ExpiresAt: a.ExpiresAt,
				Gateway:   a.Gateway.Scheme + "://" + a.Gateway.Address,
				AgentEnv:  dir + "/" + agentenv.FileName,
				CAFile:    caPath,
				Next:      "already connected to this vault; nothing was changed",
			}, c.Fields, c.Quiet)
		}
		agent = a
	} else {
		self, err := client.Me(ctx, c.Credential)
		if err != nil {
			return agentFail(err)
		}
		agent = agentapi.Agent{
			ID: self.ID, Name: self.Name, VaultID: self.Vault.ID, ExpiresAt: self.ExpiresAt,
			Gateway: self.Gateway, Credential: c.Credential,
		}
	}
	res, err := saveAgent(dir, caPath, client.BaseURL(), agent, c.NoProfile)
	if err != nil {
		return err
	}
	return writeShaped(out, res, c.Fields, c.Quiet)
}

// connectFail explains the connect trade's refusals.
func connectFail(err error) error {
	var e *agentapi.Error
	if errors.As(err, &e) {
		switch {
		case e.StatusCode == http.StatusUnauthorized:
			return &agentError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg:    "the connect token was not accepted",
				action: "copy a new connect command from the vault's page"}
		case e.StatusCode == http.StatusConflict && e.HasIssue("agent_on_other_vault"):
			return &agentError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
				msg:    e.Message,
				action: "run again with --replace to move this agent to this vault"}
		}
	}
	return agentFail(err)
}

// SignupCmd is `onecli signup`: start a sign-up, show the link and code,
// and wait for the person to approve it.
type SignupCmd struct {
	Name      string        `optional:"" name:"name" help:"The agent's name. Unset: the server picks one."`
	Timeout   time.Duration `optional:"" name:"timeout" default:"15m" help:"Stop waiting after this long."`
	NoProfile bool          `optional:"" name:"no-profile" help:"Do not add the line that reads agent.env to your shell profile."`
	DryRun    bool          `optional:"" name:"dry-run" help:"Show what would be sent, without starting a sign-up."`
	Fields    string        `optional:"" help:"Comma-separated list of fields to include in output."`
	Quiet     string        `optional:"" name:"quiet" help:"Output only the specified field."`
}

// sleep waits between polls; tests replace it.
var sleep = time.Sleep

// minPollInterval is the floor between two polls, whatever the server says.
const minPollInterval = time.Second

type signupWaiting struct {
	Status          string `json:"status"`
	VerificationURL string `json:"verification_url"`
	UserCode        string `json:"user_code"`
	ExpiresAt       string `json:"expires_at"`
	Message         string `json:"message"`
}

func (c *SignupCmd) Run(out *output.Writer) error {
	if err := checkPlatform(); err != nil {
		return err
	}
	if err := checkAgentName(c.Name); err != nil {
		return err
	}
	dir, err := agentenv.Dir()
	if err != nil {
		return err
	}
	client := newAgentAPI()
	in := agentapi.SignupInput{Name: c.Name, Runtime: detectRuntime()}
	if c.DryRun {
		return out.WriteDryRun("Would start a sign-up, wait for your person to approve it, then write agent.env (mode 0600)", map[string]any{
			"api":       client.BaseURL(),
			"request":   map[string]any{"method": "POST", "path": "/v2/agent-signups", "body": in},
			"agent_env": dir + "/" + agentenv.FileName,
		})
	}
	ctx := newContext()
	if held := agentenv.HeldCredential(dir); held != "" {
		if self, err := client.Me(ctx, held); err == nil {
			return &agentError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
				msg:    fmt.Sprintf("this place is connected already, as %s on vault %s", self.Name, self.Vault.ID),
				action: "run 'onecli disconnect' first to connect it somewhere else"}
		}
	}
	pem, err := fetchCA(ctx, client)
	if err != nil {
		return fmt.Errorf("could not fetch the gateway's certificate from %s: %w", client.BaseURL(), err)
	}
	caPath, err := writeCA(dir, pem)
	if err != nil {
		return err
	}
	started, err := client.StartSignup(ctx, in)
	if err != nil {
		return agentFail(err)
	}
	if started.ID == "" || started.PollToken == "" {
		return errors.New("the server's sign-up answer had no id or poll token")
	}
	if err := validate.ResourceID(started.ID); err != nil {
		return fmt.Errorf("the server's sign-up id is not safe to use: %w", err)
	}
	// The person needs the link and the code now, while this waits. They go
	// to stderr as one JSON line; stdout keeps the one final answer.
	waiting, _ := jsonLine(signupWaiting{
		Status:          "waiting_for_approval",
		VerificationURL: started.VerificationURL,
		UserCode:        started.UserCode,
		ExpiresAt:       started.ExpiresAt,
		Message:         "Show your person this link and code. They sign in, type the code, pick a vault and approve.",
	})
	out.Stderr(waiting)

	agent, err := pollUntilDone(ctx, client, started, c.Timeout)
	if err != nil {
		return err
	}
	res, err := saveAgent(dir, caPath, client.BaseURL(), agent, c.NoProfile)
	if err != nil {
		return err
	}
	return writeShaped(out, res, c.Fields, c.Quiet)
}

func pollUntilDone(ctx context.Context, client *agentapi.Client, s agentapi.Signup, timeout time.Duration) (agentapi.Agent, error) {
	interval := time.Duration(s.Interval) * time.Second
	if interval < minPollInterval {
		interval = 5 * time.Second
	}
	limit := timeout
	if exp, err := time.Parse(time.RFC3339, s.ExpiresAt); err == nil {
		if left := time.Until(exp) + interval; left < limit {
			limit = left
		}
	}
	// Time waited is counted from the sleeps, so a test's fake sleep ends too.
	var waited time.Duration
	for {
		if waited >= limit {
			return agentapi.Agent{}, &agentError{code: "EXPIRED", exit: exitcode.Error,
				msg: "stopped waiting: the sign-up was not approved in time", action: "run 'onecli connect' again"}
		}
		sleep(interval)
		waited += interval
		agent, err := client.PollSignup(ctx, s.ID, s.PollToken)
		if err == nil {
			return agent, nil
		}
		var e *agentapi.Error
		if !errors.As(err, &e) {
			return agentapi.Agent{}, err
		}
		switch e.Code {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			if ra := time.Duration(e.RetryAfter) * time.Second; ra > interval {
				interval = ra
			}
			continue
		case "access_denied":
			return agentapi.Agent{}, &agentError{code: "ACCESS_DENIED", exit: exitcode.Forbidden,
				msg: "your person did not approve the sign-up", action: "start a new one only if your person wants to connect you"}
		case "expired_token":
			return agentapi.Agent{}, &agentError{code: "EXPIRED", exit: exitcode.Error,
				msg: "the sign-up is over", action: "run 'onecli connect' again"}
		}
		if e.StatusCode == http.StatusTooManyRequests {
			if ra := time.Duration(e.RetryAfter) * time.Second; ra > interval {
				interval = ra
			}
			continue
		}
		return agentapi.Agent{}, agentFail(err)
	}
}

// jsonLine encodes v as one compact JSON line.
func jsonLine(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
