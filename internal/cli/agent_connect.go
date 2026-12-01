package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/onecli/onecli-cli/v4/internal/agentapi"
	"github.com/onecli/onecli-cli/v4/internal/agentenv"
	"github.com/onecli/onecli-cli/v4/internal/exitcode"
	"github.com/onecli/onecli-cli/v4/internal/output"
	"github.com/onecli/onecli-cli/v4/internal/validate"
	"github.com/spf13/cobra"
)

// connectOptions are `onecli connect [<connect-token>]`: the connect
// script's trade, in Go. The token is sent once and never written to disk.
type connectOptions struct {
	f *Factory

	Token         string
	tokenSet      bool
	Credential    string
	credentialSet bool
	FromEnv       bool
	Name          string
	Replace       bool
	NoProfile     bool
	DryRun        bool
	Quiet         string
	Vault         string
	Kind          string
	Provider      string
	Timeout       time.Duration
}

func newConnectCmd(f *Factory) *cobra.Command {
	o := &connectOptions{f: f}
	cmd := &cobra.Command{
		Use:   "connect [<connect-token>]",
		Short: "Connect this agent to a vault",
		Long: `Connect this agent to a vault. It writes agent.env (mode 0600) with the
agent's own credential and the gateway's address, and a line in your shell
profile that reads it.

Three ways to connect:
  with a connect token     copied from the vault's page, used once
  with --vault             with your stored API key (after onecli login)
  with neither             prints a link and a code for your person to
                           approve, then waits

The connect token is sent once and never written to disk.`,
		Example: `  # With a connect token from the vault's page
  onecli connect oc_connect_...

  # Read the token from standard input, so it is not in shell history
  printf '%s' "$TOKEN" | onecli connect -

  # Ask your person to approve: prints a link and a code, then waits
  onecli connect

  # With your own API key, to a vault you can use
  onecli connect --vault vlt_123`,
		Args: optionalArg("connect token"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.Token, o.tokenSet = args[0], true
			}
			o.credentialSet = cmd.Flags().Changed("credential")
			if err := refuseEmpty(cmd, "vault", "name", "provider"); err != nil {
				return err
			}
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Vault, "vault", "", "Connect to this vault `id` with your stored API key")
	fl.StringVar(&o.Name, "name", "", "The agent's `name` (unset: the server picks one)")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent you are: claude, codex, cursor, hermes, opencode, openclaw (unset: guessed)")
	fl.StringVar(&o.Provider, "provider", "", "Provider `label`, with a connect token or --vault")
	fl.BoolVar(&o.Replace, "replace", false, "This place holds an agent on another vault: disconnect it and connect here")
	fl.DurationVar(&o.Timeout, "timeout", 15*time.Minute, "How long to wait for approval when no token or vault is given")
	fl.BoolVar(&o.NoProfile, "no-profile", false, "Do not add the line that reads agent.env to your shell profile")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would be sent and written, without doing it")
	fl.StringVar(&o.Credential, "credential", "", "Write agent.env for an agent `credential` you already hold; - reads standard input")
	fl.BoolVar(&o.FromEnv, "from-env", false, "Like --credential, with the credential taken from ONECLI_AGENT_CREDENTIAL")
	addQuietFlag(cmd, &o.Quiet)
	return cmd
}

// refuseEmpty fails when one of the named flags was given an empty value.
func refuseEmpty(cmd *cobra.Command, names ...string) error {
	for _, name := range names {
		if fl := cmd.Flags().Lookup(name); fl != nil && fl.Changed && fl.Value.String() == "" {
			return validationErr("--" + name + " must not be empty")
		}
	}
	return nil
}

// addQuietFlag adds the 3.x --quiet <key> flag, hidden: it prints the bare
// values of one key. --fields <key> is the JSON way to the same answer.
func addQuietFlag(cmd *cobra.Command, quiet *string) {
	cmd.Flags().StringVar(quiet, "quiet", "", "Print only the bare values of this key")
	_ = cmd.Flags().MarkHidden("quiet")
}

// print writes an answer, or with quiet set the bare values of that key.
func (f *Factory) print(v any, view output.View, quiet string) error {
	if quiet != "" {
		return f.Printer().Values(v, quiet)
	}
	return f.Printer().Print(v, view)
}

// connectedView is how a connect reads for a person.
var connectedView = output.Message(func(r connectedResult, st output.Style) string {
	if !r.Created {
		return st.Success("Already connected to vault "+r.VaultID+" as "+r.Name+": nothing was changed") + "\n"
	}
	var b strings.Builder
	b.WriteString(st.Success("Connected as "+r.Name+" ("+r.AgentID+") to vault "+r.VaultID) + "\n")
	b.WriteString("  " + st.Dim("gateway  ") + " " + r.Gateway + "\n")
	b.WriteString("  " + st.Dim("agent.env") + " " + r.AgentEnv + "\n")
	if r.Profile != "" {
		b.WriteString("  " + st.Dim("profile  ") + " " + r.Profile + "\n")
	}
	b.WriteString("\n" + r.Next + "\n")
	return b.String()
})

func validName(name string) error {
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
const credentialArgvNote = "a credential given on the command line shows in ps and your shell history, " +
	"and this form will be removed. Use: --credential - (reads standard input), or --from-env with ONECLI_AGENT_CREDENTIAL set."

// resolveCredential turns --credential and --from-env into the credential
// itself: "-" reads standard input, --from-env reads the environment, and a
// value on the command line still works with a deprecation note.
func (o *connectOptions) resolveCredential(tokenFromStdin bool) (string, error) {
	switch {
	case o.FromEnv && o.Credential != "":
		return "", validationErr("give --credential or --from-env, not both")
	case o.FromEnv:
		v := o.f.Getenv(agentenv.CredentialVar)
		if v == "" {
			return "", validationErr("--from-env: ONECLI_AGENT_CREDENTIAL is not set")
		}
		return v, nil
	case o.Credential == "-":
		if tokenFromStdin {
			return "", validationErr("only one value can come from standard input")
		}
		return o.f.Streams.ReadLine()
	case o.Credential != "":
		o.f.Printer().Warn(credentialArgvNote)
		return o.Credential, nil
	}
	return "", nil
}

func (o *connectOptions) run(ctx context.Context) error {
	f := o.f
	if err := f.checkPlatform(); err != nil {
		return err
	}
	token := o.Token
	if token == "-" {
		var err error
		if token, err = f.Streams.ReadLine(); err != nil {
			return err
		}
	}
	if (o.tokenSet || o.Token == "-") && token == "" {
		return validationErr("that is not a connect token")
	}
	if o.credentialSet && o.Credential == "" {
		return validationErr("that is not an agent credential")
	}
	if o.Vault != "" {
		if err := checkID(o.Vault); err != nil {
			return err
		}
		if token != "" || o.Credential != "" || o.FromEnv {
			return validationErr("give --vault, a connect token or an agent credential, not more than one")
		}
	}
	if err := checkLabel("provider", o.Provider); err != nil {
		return err
	}
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	if token != "" && (o.Credential != "" || o.FromEnv) {
		return validationErr("give a connect token or --credential, not both")
	}
	cred, err := o.resolveCredential(o.Token == "-")
	if err != nil {
		return err
	}
	o.Credential = cred
	if token == "" && o.Vault == "" {
		if o.Provider != "" {
			return validationErr("--provider needs a connect token or --vault")
		}
		if o.Replace {
			return validationErr("--replace needs a connect token or --vault")
		}
	}
	if token == "" && o.Credential == "" && o.Vault == "" {
		if o.credentialSet || o.FromEnv {
			return validationErr("that is not an agent credential")
		}
		if o.Timeout <= 0 {
			return validationErr("--timeout must be positive")
		}
		return (&signupOptions{f: f, Name: o.Name, Kind: o.Kind, Timeout: o.Timeout,
			NoProfile: o.NoProfile, DryRun: o.DryRun, Quiet: o.Quiet}).run(ctx)
	}
	// The value is never echoed: it may be a mistyped secret.
	if token != "" && !agentenv.ValidConnectToken(token) {
		return validationErr("that is not a connect token")
	}
	if o.Credential != "" && !agentenv.ValidCredential(o.Credential) {
		return validationErr("that is not an agent credential")
	}
	if err := validName(o.Name); err != nil {
		return err
	}
	dir, err := agentenv.Dir()
	if err != nil {
		return err
	}
	client := f.AgentAPI()
	if o.Vault != "" {
		client = agentapi.New(f.APIHost())
	}
	in := agentapi.ConnectInput{Runtime: f.detectRuntime(), Replace: o.Replace, Name: o.Name,
		Provider: o.Provider, VaultID: o.Vault, Kind: f.agentKind(o.Kind)}
	bearer := token
	if o.Vault != "" {
		if bearer, err = f.ownerKey(); err != nil {
			return err
		}
	}

	if o.DryRun {
		payload := map[string]any{
			"api":       client.BaseURL(),
			"agent_env": dir + "/" + agentenv.FileName,
			"ca_file":   dir + "/" + agentenv.CAFileName,
		}
		if token != "" || o.Vault != "" {
			payload["request"] = map[string]any{"method": "POST", "path": "/v2/agents", "body": in,
				"sends_held_credential": agentenv.HeldCredential(dir) != ""}
			return f.Printer().DryRun("Would trade the connect token once for an agent credential and write agent.env (mode 0600)", payload)
		}
		payload["request"] = map[string]any{"method": "GET", "path": "/v2/agents/me"}
		return f.Printer().DryRun("Would check the credential and write agent.env (mode 0600)", payload)
	}

	// The certificate first: with none, nothing is made.
	pem, err := f.fetchCA(ctx, client)
	if err != nil {
		return fmt.Errorf("could not fetch the gateway's certificate from %s: %w", client.BaseURL(), err)
	}
	caPath, err := writeCA(dir, pem)
	if err != nil {
		return err
	}

	var agent agentapi.Agent
	if token != "" || o.Vault != "" {
		held := agentenv.HeldCredential(dir)
		// The token is sent once, here, and kept nowhere after.
		a, created, err := client.Connect(ctx, bearer, held, in)
		if err != nil {
			if o.Vault != "" {
				return ownerFail(err)
			}
			return connectFail(err)
		}
		if !created {
			return f.print(connectedResult{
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
			}, connectedView, o.Quiet)
		}
		agent = a
	} else {
		self, err := client.Me(ctx, o.Credential)
		if err != nil {
			return agentFail(err)
		}
		agent = agentapi.Agent{
			ID: self.ID, Name: self.Name, VaultID: self.Vault.ID, ExpiresAt: self.ExpiresAt,
			Gateway: self.Gateway, Credential: o.Credential,
		}
	}
	res, err := saveAgent(dir, caPath, client.BaseURL(), agent, o.NoProfile)
	if err != nil {
		return err
	}
	return f.print(res, connectedView, o.Quiet)
}

// connectFail explains the connect trade's refusals.
func connectFail(err error) error {
	var e *agentapi.Error
	if errors.As(err, &e) {
		switch {
		case e.StatusCode == http.StatusUnauthorized:
			return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg:    "the connect token was not accepted",
				action: "copy a new connect command from the vault's page"}
		case e.StatusCode == http.StatusConflict && e.HasIssue("agent_on_other_vault"):
			return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
				msg:    e.Message,
				action: "run again with --replace to move this agent to this vault"}
		}
	}
	return agentFail(err)
}

// signupOptions are `onecli signup`, and `onecli connect` with no token:
// start a sign-up, show the link and code, and wait for the person to
// approve it.
type signupOptions struct {
	f *Factory

	Name      string
	Kind      string
	Timeout   time.Duration
	NoProfile bool
	DryRun    bool
	Quiet     string
}

// newSignupCmd is the hidden `onecli signup`, kept because the skill the
// server serves still names it. `onecli connect` with no token does the same.
func newSignupCmd(f *Factory) *cobra.Command {
	o := &signupOptions{f: f}
	cmd := &cobra.Command{
		Use:    "signup",
		Short:  "Ask your person to connect this agent: prints a link and a code, then waits",
		Hidden: true,
		Args:   exactArgs(),
		RunE:   func(cmd *cobra.Command, _ []string) error { return o.run(cmd.Context()) },
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Name, "name", "", "The agent's `name` (unset: the server picks one)")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent you are (unset: guessed)")
	fl.DurationVar(&o.Timeout, "timeout", 15*time.Minute, "Stop waiting after this long")
	fl.BoolVar(&o.NoProfile, "no-profile", false, "Do not add the line that reads agent.env to your shell profile")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would be sent, without starting a sign-up")
	addQuietFlag(cmd, &o.Quiet)
	return cmd
}

// minPollInterval is the floor between two polls, whatever the server says.
const minPollInterval = time.Second

type signupWaiting struct {
	Status          string `json:"status"`
	VerificationURL string `json:"verification_url"`
	UserCode        string `json:"user_code"`
	ExpiresAt       string `json:"expires_at"`
	Message         string `json:"message"`
}

func (o *signupOptions) run(ctx context.Context) error {
	f := o.f
	if err := f.checkPlatform(); err != nil {
		return err
	}
	if err := validName(o.Name); err != nil {
		return err
	}
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	dir, err := agentenv.Dir()
	if err != nil {
		return err
	}
	client := f.AgentAPI()
	in := agentapi.SignupInput{Name: o.Name, Runtime: f.detectRuntime(), Kind: f.agentKind(o.Kind)}
	if o.DryRun {
		return f.Printer().DryRun("Would start a sign-up, wait for your person to approve it, then write agent.env (mode 0600)", map[string]any{
			"api":       client.BaseURL(),
			"request":   map[string]any{"method": "POST", "path": "/v2/agent-signups", "body": in},
			"agent_env": dir + "/" + agentenv.FileName,
		})
	}
	if held := agentenv.HeldCredential(dir); held != "" {
		if self, err := client.Me(ctx, held); err == nil {
			return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
				msg:    fmt.Sprintf("this place is connected already, as %s on vault %s", self.Name, self.Vault.ID),
				action: "run 'onecli disconnect' first to connect it somewhere else"}
		}
	}
	pem, err := f.fetchCA(ctx, client)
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
	// to stderr; stdout keeps the one final answer. A program reads one JSON
	// line, a person reads plain words.
	waiting := signupWaiting{
		Status:          "waiting_for_approval",
		VerificationURL: started.VerificationURL,
		UserCode:        started.UserCode,
		ExpiresAt:       started.ExpiresAt,
		Message:         "Show your person this link and code. They sign in, type the code, pick a vault and approve.",
	}
	if f.Streams.StderrIsTerminal() && !f.Printer().ForcedJSON() {
		st := f.Streams.ErrStyle()
		f.Printer().Stderr("Ask your person to open this link, sign in, type the code " + st.Bold(output.Clean(waiting.UserCode)) +
			", pick a vault and approve:\n  " + st.Cyan(output.Clean(waiting.VerificationURL)) + "\nWaiting for approval...")
	} else if line, err := json.Marshal(waiting); err == nil {
		f.Printer().Stderr(string(line))
	}

	agent, err := o.pollUntilDone(ctx, client, started)
	if err != nil {
		return err
	}
	res, err := saveAgent(dir, caPath, client.BaseURL(), agent, o.NoProfile)
	if err != nil {
		return err
	}
	return f.print(res, connectedView, o.Quiet)
}

func (o *signupOptions) pollUntilDone(ctx context.Context, client *agentapi.Client, s agentapi.Signup) (agentapi.Agent, error) {
	interval := time.Duration(s.Interval) * time.Second
	if interval < minPollInterval {
		interval = 5 * time.Second
	}
	limit := o.Timeout
	if exp, err := time.Parse(time.RFC3339, s.ExpiresAt); err == nil {
		if left := time.Until(exp) + interval; left < limit {
			limit = left
		}
	}
	// Time waited is counted from the sleeps, so a test's fake sleep ends too.
	var waited time.Duration
	for {
		if waited >= limit {
			return agentapi.Agent{}, &cliError{code: exitcode.CodeExpired, exit: exitcode.Error,
				msg: "stopped waiting: the sign-up was not approved in time", action: "run 'onecli connect' again"}
		}
		o.f.Sleep(interval)
		if err := ctx.Err(); err != nil {
			return agentapi.Agent{}, err
		}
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
			return agentapi.Agent{}, &cliError{code: exitcode.CodeAccessDenied, exit: exitcode.Forbidden,
				msg: "your person did not approve the sign-up", action: "start a new one only if your person wants to connect you"}
		case "expired_token":
			return agentapi.Agent{}, &cliError{code: exitcode.CodeExpired, exit: exitcode.Error,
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
