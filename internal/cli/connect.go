package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// connectOptions are `onecli connect`: get an agent session's token for
// this place and write agent.env. The token never comes as an argument.
type connectOptions struct {
	f *Factory

	Token    string
	FromEnv  bool
	Vault    string
	Services []string
	Sources  []string
	// Gateway is the person's --gateway: where this place reaches the
	// gateway, written to agent.env as given.
	Gateway   string
	Life      lifeFlags
	Name      string
	Reason    string
	ReasonSet bool
	Kind      string
	Timeout   time.Duration
	NoProfile bool
	DryRun    bool
}

func newConnectCmd(f *Factory) *cobra.Command {
	o := &connectOptions{f: f}
	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect this shell to an agent session",
		Long: `Connect this shell to an agent session: a token for chosen services of
one vault, with an end date. It writes agent.env (mode 0600) with the
session's token and the gateway's address, and a line that reads it in
~/.profile, and in the file zsh or bash reads in its place: ~/.zprofile,
and ~/.bash_profile or ~/.bash_login when you have one.

Three ways to connect. Use the first one that fits:
  a token you were      with --token - or --from-env: the token whoever
  handed                manages your session gave you ('onecli sessions
                        create' prints one), read from standard input or
                        from ONECLI_AGENT_TOKEN. Never an argument. A
                        token goes where a key goes: ONECLI_API_HOST,
                        else the config file, else your sign-in's API,
                        else https://api.onecli.sh. A self-hosted
                        session sets ONECLI_API_HOST
  your sign-in          after 'onecli login', or with a key in
                        ONECLI_AUTH_KEY or ONECLI_API_KEY, plain 'onecli
                        connect' starts the session itself. Nobody is
                        asked. It is for all the vault's services, or
                        the ones --services names, and lasts one hour
                        unless --for or --no-expiry says otherwise
  asking a person       with no token and no sign-in, it prints a link
                        and a code, then waits. Your person opens the
                        link, checks that the page shows the same code,
                        and picks the vault, the services and the end
                        date

The vault your sign-in uses is the one --vault names, else ONECLI_VAULT,
else the nearest .onecli.json, else the default from 'onecli vaults use',
else the only vault the sign-in reaches. With several and none named, it
lists them and starts nothing: it never falls back to asking a person.

A session ends at its end date, or when 'onecli disconnect' ends it. To
connect this place again, disconnect it first.

The gateway's address is written as the server gives it. One the server
names by a Docker-internal host (host.docker.internal) is written with the
API's own host. Where this place reaches the gateway somewhere else, say
so: --gateway <host:port>, the host a name or an IPv4 address.

Inside 'onecli run' it is refused: the run has its own agent session.
For another service, ask whoever can manage your session to add it.`,
		Example: `  # With a token you were handed, kept out of shell history
  printf '%s' "$TOKEN" | ONECLI_API_HOST=<api> onecli connect --token -
  ONECLI_API_HOST=<api> ONECLI_AGENT_TOKEN=... onecli connect --from-env

  # Signed in: starts the session itself. Not signed in: prints a link
  # and a code for your person, then waits
  onecli connect

  # Signed in, for two services of a vault, for a week
  onecli connect --vault Production --services github,Stripe --for 7d`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmpty(cmd, "vault", "name", "kind", "token", "services", "for"); err != nil {
				return err
			}
			o.ReasonSet = cmd.Flags().Changed("reason")
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Token, "token", "", "Use a session token you already hold: the only `value` taken is -, which reads standard input")
	fl.BoolVar(&o.FromEnv, "from-env", false, "Like --token, with the token taken from ONECLI_AGENT_TOKEN")
	fl.StringVar(&o.Vault, "vault", "", "With your sign-in: start the session on this `vault` (id, name or slug)")
	fl.StringSliceVar(&o.Services, "services", nil, "With your sign-in: only these `services`, comma-separated (unset: all of them)")
	fl.StringSliceVar(&o.Sources, "sources", nil, "With your sign-in: "+sourcesFlagHelp)
	fl.StringVar(&o.Gateway, "gateway", "", gatewayFlagHelp)
	addLifeFlags(cmd, &o.Life, "With your sign-in: ")
	fl.StringVar(&o.Name, "name", "", "The session's `name` (unset: the server picks one)")
	fl.StringVar(&o.Reason, "reason", "", "With your sign-in: "+reasonFlagHelp)
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent you are: claude, codex, cursor, hermes, jcode, opencode, openclaw (unset: guessed)")
	fl.DurationVar(&o.Timeout, "timeout", 15*time.Minute, "How long to wait for your person when asking them")
	fl.BoolVar(&o.NoProfile, "no-profile", false, "Do not add the line that reads agent.env to your shell profile")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would be sent and written, without doing it")
	cmd.MarkFlagsMutuallyExclusive("token", "from-env", "vault")
	return cmd
}

// connectedView is how a connect reads for a person.
var connectedView = output.Message(func(r connectedResult, st output.Style) string {
	var b strings.Builder
	b.WriteString(st.Success("Started agent session "+r.Name+" ("+r.SessionID+") on vault "+r.VaultID) + "\n")
	b.WriteString("  " + st.Dim("gateway  ") + " " + r.Gateway + "\n")
	b.WriteString("  " + st.Dim("agent.env") + " " + r.AgentEnv + "\n")
	if r.Settings != "" {
		b.WriteString("  " + st.Dim("settings ") + " " + r.Settings + "\n")
	}
	for _, profile := range r.Profiles {
		b.WriteString("  " + st.Dim("profile  ") + " " + profile + "\n")
	}
	if r.ExpiresAt != nil {
		b.WriteString("  " + st.Dim("ends     ") + " " + *r.ExpiresAt + "\n")
	}
	if line := sourcesLine(r.Sources); line != "" {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + r.Next + "\n")
	return b.String()
})

// heldToken reads the token --token - or --from-env names, or "" with
// neither. The value is never echoed: it may be a mistyped secret.
func (o *connectOptions) heldToken() (string, error) {
	var token string
	switch {
	case o.FromEnv:
		if token = o.f.Getenv(sessionenv.TokenVar); token == "" {
			return "", validationErr("--from-env: ONECLI_AGENT_TOKEN is not set")
		}
	case o.Token == "-":
		var err error
		if token, err = o.f.Streams.ReadLine(); err != nil {
			return "", err
		}
	case o.Token != "":
		return "", validationErr("a token is never taken on the command line, where ps and your shell history show it: " +
			"use --token - (reads standard input), or --from-env with ONECLI_AGENT_TOKEN set")
	default:
		return "", nil
	}
	if !sessionenv.ValidToken(token) {
		return "", validationErr("that is not an agent session token")
	}
	return token, nil
}

func (o *connectOptions) run(ctx context.Context) error {
	f := o.f
	if err := f.checkPlatform(); err != nil {
		return err
	}
	// Inside a run, in every form and on a dry run too: the run has its
	// session, the agent's calls go to the run's forwarder and would not
	// use a new one, and a new one would be left behind when the run ends.
	if insideRun() {
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg:    "this is already inside onecli run, which has its own agent session",
			action: "to use another service, ask whoever can manage your session to add it. If the run's session is over, " + actionRunAgain}
	}
	if err := checkSessionName(o.Name); err != nil {
		return err
	}
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	if err := checkGatewayFlag(o.Gateway); err != nil {
		return err
	}
	// The way to connect: a token already held, else this computer's
	// sign-in, else asking a person. A vault named asks for the sign-in
	// outright, and with none the refusal is the sign-in's own.
	held := o.Token != "" || o.FromEnv
	signIn := !held && (o.Vault != "" || f.hasSignIn())
	if !signIn && (len(o.Services) > 0 || len(o.Sources) > 0 || o.Life.set()) {
		if held {
			return validationErr("--services, --sources, --for and --no-expiry do not go with a token you already hold: its session has them already")
		}
		return validationErr("--services, --sources, --for and --no-expiry need a sign-in ('onecli login'): " +
			"with none, your person picks them on the page the link opens")
	}
	reason, err := sessionReason(o.Reason, o.ReasonSet)
	if err != nil {
		return err
	}
	if o.ReasonSet && !signIn {
		if held {
			return validationErr("--reason does not go with a token you already hold: its session already exists")
		}
		return validationErr("--reason needs a sign-in: when asking a person, the person starting the session decides")
	}
	life, err := o.Life.read()
	if err != nil {
		return err
	}
	if o.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	token, err := o.heldToken()
	if err != nil {
		return err
	}
	if token != "" && o.Name != "" {
		return validationErr("--name does not go with a token you already hold: rename the session with 'onecli sessions rename'")
	}
	dir, err := sessionenv.Dir()
	if err != nil {
		return err
	}
	client := f.SessionAPI()
	files := map[string]any{
		"api":       client.BaseURL(),
		"agent_env": dir + "/" + sessionenv.FileName,
		"ca_file":   dir + "/" + sessionenv.CAFileName,
	}

	addConnectSettingsFile(files)

	// What each way sends, and the call that makes the session.
	var start func(context.Context) (sessionapi.Session, error)
	// gotSources are the password managers a session started here with
	// the sign-in was given, as the API's answer listed them.
	var gotSources []sessionServiceOut
	switch {
	case token != "":
		if o.DryRun {
			files["request"] = map[string]any{"method": "GET", "path": "/v2/agent-sessions/me"}
			return f.Printer().DryRun("Would check the token and write agent.env (mode 0600)", files)
		}
		start = func(ctx context.Context) (sessionapi.Session, error) {
			self, err := client.Me(ctx, token)
			if err != nil {
				return sessionapi.Session{}, sessionFail(err)
			}
			return sessionapi.Session{ID: self.ID, Name: self.Name, VaultID: self.Vault.ID,
				ExpiresAt: self.ExpiresAt, Gateway: self.Gateway, Token: token}, nil
		}
	case signIn:
		// With this computer's sign-in, and nobody asked: on the vault
		// --vault names, else the one the sign-in's commands use.
		starter, err := f.starterClient()
		if err != nil {
			return err
		}
		vaultID, err := o.signInVault(ctx)
		if err != nil {
			return err
		}
		in := api.NewSession{VaultID: vaultID, Services: api.AllServices, Name: o.Name, Reason: reason,
			Runtime: f.detectRuntime(), Kind: f.agentKind(o.Kind)}
		if len(o.Services) > 0 {
			if in.Services, err = resolveServiceIDs(ctx, starter, vaultID, o.Services); err != nil {
				return err
			}
		}
		if in.SourceIDs, _, err = resolveSourceIDs(ctx, starter, vaultID, o.Sources); err != nil {
			return err
		}
		life.apply(&in.ExpiresIn, &in.NoExpiry)
		client = sessionapi.New(f.APIHost())
		files["api"] = client.BaseURL()
		if o.DryRun {
			files["request"] = map[string]any{"method": "POST", "path": "/v2/agent-sessions", "body": in}
			return f.Printer().DryRun("Would start an agent session with your sign-in and write agent.env (mode 0600)", files)
		}
		start = func(ctx context.Context) (sessionapi.Session, error) {
			got, err := starter.StartSession(ctx, in)
			if err != nil {
				return sessionapi.Session{}, startFail(err, reason)
			}
			gotSources = sessionSources(toSessionOut(got.AgentSession).Services)
			return sessionapi.Session{ID: got.ID, Name: got.Name, VaultID: got.VaultID, ExpiresAt: got.ExpiresAt,
				Gateway: sessionapi.Gateway(got.Gateway), Token: got.Token}, nil
		}
	default:
		in := sessionapi.SessionRequestInput{Name: o.Name, Runtime: f.detectRuntime(), Kind: f.agentKind(o.Kind)}
		if o.DryRun {
			files["request"] = map[string]any{"method": "POST", "path": "/v2/agent-session-requests", "body": in}
			return f.Printer().DryRun("Would ask your person for an agent session, wait for them, then write agent.env (mode 0600)", files)
		}
		start = func(ctx context.Context) (sessionapi.Session, error) { return o.ask(ctx, client, in) }
	}

	// One session per place: the one held is never dropped by surprise.
	// It is asked of its own API, whichever API the new session is
	// started at: with a sign-in that one is the person's.
	if held := sessionenv.HeldToken(dir); held != "" && held != token {
		self, err := f.fileSessionAPI(dir).Me(ctx, held)
		if err == nil {
			return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
				msg:    fmt.Sprintf("this place holds an agent session already: %s on vault %s", self.Name, self.Vault.ID),
				action: "run 'onecli disconnect' first to end it and connect again"}
		}
		e, refused := errors.AsType[*sessionapi.Error](err)
		switch {
		case isPaused(err):
			// Paused is not over: it is still the session of this place.
			return &cliError{code: exitcode.CodeSessionPaused, exit: exitcode.AuthRequired, msg: e.Message, action: actionPaused}
		case refused && e.StatusCode == http.StatusUnauthorized && e.Code == sessionOverCode:
			// The one answer that says it is over: another may be started.
		case refused:
			// Any other answer (too many requests, a server fault, a token
			// this server does not know) does not say the session is over.
			// Starting another over it would leave it live with no holder.
			fail := answerFail(e.StatusCode, e.Message, e.RetryAfter, "")
			fail.action = strings.TrimPrefix(fail.action+". "+actionHeldUnknown, ". ")
			return fail
		default:
			return &cliError{code: exitcode.CodeError, exit: exitcode.Error,
				msg:    "could not ask whether the agent session this place holds is over: " + err.Error(),
				action: actionHeldUnknown}
		}
	}
	// The certificate first: with none, nothing is started.
	pem, err := f.fetchCA(ctx, client)
	if err != nil {
		return fmt.Errorf("could not fetch the gateway's certificate from %s: %w", client.BaseURL(), err)
	}
	caPath, err := writeCA(dir, pem)
	if err != nil {
		return err
	}
	session, err := start(ctx)
	if err != nil {
		return err
	}
	res, err := saveSession(dir, caPath, client.BaseURL(), o.Gateway, session, o.NoProfile)
	if err != nil {
		return err
	}
	res.Sources = gotSources
	if res.SettingsWarning != "" {
		f.Printer().Warn(res.SettingsWarning)
	}
	return f.Printer().Print(res, connectedView)
}

// hasSignIn reports whether this computer has a sign-in a session can be
// started with (see starterKey): an auth key, a device key or an API key.
func (f *Factory) hasSignIn() bool { return !f.SignIn().Empty() }

// signInVault is the id of the vault a session started with the sign-in
// is on: the one --vault names, else the one the sign-in's other commands
// use (see sessionSourceFor), so 'onecli connect' and 'onecli status'
// never pick two. A vault the person named is looked up now. One the
// command chose is said on stderr.
func (o *connectOptions) signInVault(ctx context.Context) (string, error) {
	src, err := o.f.sessionSourceFor(ctx, o.Vault)
	if err != nil {
		return "", err
	}
	if src.resolve != nil {
		v, err := src.resolve(ctx)
		if err != nil {
			return "", err
		}
		src.vaultID, src.vaultName = v.ID, v.Name
	}
	if o.Vault == "" {
		o.f.Printer().Stderr(usingVault(src.label(), src.folder))
	}
	return src.vaultID, nil
}

// actionHeldUnknown is the next step when the server did not say whether
// the session held here is over.
const actionHeldUnknown = "This place holds an agent session and the server did not say it is over, so no other was started: " +
	"run 'onecli connect' again later. To end it and connect again now, run 'onecli disconnect' first"

// minPollInterval is the floor between two polls, whatever the server says.
const minPollInterval = time.Second

// connectWaiting is the line connect writes while it waits for a person.
type connectWaiting struct {
	Status          string `json:"status"`
	VerificationURL string `json:"verification_url"`
	UserCode        string `json:"user_code"`
	ExpiresAt       string `json:"expires_at"`
	Message         string `json:"message"`
}

// ask starts an agent session request, shows the link and the code, and
// waits for the person to start the session.
func (o *connectOptions) ask(ctx context.Context, client *sessionapi.Client, in sessionapi.SessionRequestInput) (sessionapi.Session, error) {
	f := o.f
	started, err := client.RequestSession(ctx, in)
	if err != nil {
		if e, ok := errors.AsType[*sessionapi.Error](err); ok && e.StatusCode == http.StatusTooManyRequests {
			// Too many requests came from this address (an office shares
			// one). The server's words say the wait and that a person can
			// start the session instead: they are shown as they are, and
			// the action adds only the commands.
			return sessionapi.Session{}, &cliError{code: exitcode.CodeRateLimited, exit: exitcode.Error, msg: e.Message,
				action: waitAction(e.RetryAfter, "wait") + ", then run 'onecli connect' again. " +
					"With a token from whoever can manage your session, run 'ONECLI_API_HOST=<api> onecli connect --token -' with the API that issued it"}
		}
		return sessionapi.Session{}, sessionFail(err)
	}
	if started.ID == "" || started.PollToken == "" {
		return sessionapi.Session{}, errors.New("the server's answer had no request id or poll token")
	}
	if err := validate.ResourceID(started.ID); err != nil {
		return sessionapi.Session{}, fmt.Errorf("the server's request id is not safe to use: %w", err)
	}
	// The person needs the link and the code now, while this waits. They go
	// to stderr; stdout keeps the one final answer. A program reads one JSON
	// line, a person reads plain words.
	waiting := connectWaiting{
		Status:          "waiting_for_person",
		VerificationURL: started.VerificationURL,
		UserCode:        started.UserCode,
		ExpiresAt:       started.ExpiresAt,
		Message:         "Show your person this link and this code. They open the link, sign in, check that the page shows the same code, pick a vault, its services and an end date, and start the session. If the page shows another code, they should not go on.",
	}
	if f.Streams.StderrIsTerminal() && !f.Printer().ForcedJSON() {
		st := f.Streams.ErrStyle()
		f.Printer().Stderr("Ask your person to open this link and sign in:\n  " + st.Cyan(output.Clean(waiting.VerificationURL)) +
			"\nThe page shows a code. It must be " + st.Bold(output.Clean(waiting.UserCode)) + ": if it shows another, they should not go on." +
			"\nThen they pick the vault, its services and an end date.\nWaiting for them...")
	} else if line, err := json.Marshal(waiting); err == nil {
		f.Printer().Stderr(string(line))
	}
	return o.pollUntilDone(ctx, client, started)
}

func (o *connectOptions) pollUntilDone(ctx context.Context, client *sessionapi.Client, s sessionapi.SessionRequest) (sessionapi.Session, error) {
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
			return sessionapi.Session{}, &cliError{code: exitcode.CodeExpired, exit: exitcode.Error,
				msg: "stopped waiting: your person did not start the session in time", action: "run 'onecli connect' again"}
		}
		o.f.Sleep(interval)
		if err := ctx.Err(); err != nil {
			return sessionapi.Session{}, err
		}
		waited += interval
		session, err := client.PollSessionRequest(ctx, s.ID, s.PollToken)
		if err == nil {
			return session, nil
		}
		e, ok := errors.AsType[*sessionapi.Error](err)
		if !ok {
			return sessionapi.Session{}, err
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
			return sessionapi.Session{}, &cliError{code: exitcode.CodeAccessDenied, exit: exitcode.Forbidden,
				msg: "your person did not start the session", action: "ask again only if your person wants to connect you"}
		case "expired_token":
			return sessionapi.Session{}, &cliError{code: exitcode.CodeExpired, exit: exitcode.Error,
				msg: "the request is over", action: "run 'onecli connect' again"}
		}
		if e.StatusCode == http.StatusTooManyRequests {
			if ra := time.Duration(e.RetryAfter) * time.Second; ra > interval {
				interval = ra
			}
			continue
		}
		return sessionapi.Session{}, sessionFail(err)
	}
}
