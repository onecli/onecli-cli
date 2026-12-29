package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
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
	// Gateway is the person's --gateway: where this place reaches the
	// gateway, written to agent.env as given.
	Gateway   string
	Life      lifeFlags
	Name      string
	Kind      string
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

Two ways to connect. Use the first one that fits:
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

With neither it starts nothing. On your own computer, sign up with
'onecli signup --computer agent'. With your person here, 'onecli login'.

The vault your sign-in uses is the one --vault names, else ONECLI_VAULT,
else the nearest .onecli.json, else the default from 'onecli vaults use',
else the only vault the sign-in reaches. With several and none named, it
lists them and starts nothing.

A session ends at its end date, or when 'onecli disconnect' ends it. To
connect this place again, disconnect it first.

Claude Code, Codex and jcode send no model call before they have a login.
Where one of them is set up here with none of its own, and the session
holds a model key for it, connect gives it a stand-in login: a fixed value
that is no credential, which the gateway replaces with the vault's on each
call. A login of the agent's own is left as it is. --dry-run lists the
agents that would be given one, each with the provider the key must be of.

The gateway's address is written as the server gives it. One the server
names by a Docker-internal host (host.docker.internal) is written with the
API's own host. Where this place reaches the gateway somewhere else, say
so: --gateway <host:port>, the host a name or an IPv4 address.

Inside 'onecli run' it is refused: the run has its own agent session.
For another service, 'onecli request <app>' gives the line to send your
person.`,
		Example: `  # With a token you were handed, kept out of shell history
  printf '%s' "$TOKEN" | ONECLI_API_HOST=<api> onecli connect --token -
  ONECLI_API_HOST=<api> ONECLI_AGENT_TOKEN=... onecli connect --from-env

  # Signed in: starts the session itself
  onecli connect

  # Signed in, for two services of a vault, for a week
  onecli connect --vault Production --services github,Stripe --for 7d`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmpty(cmd, "vault", "name", "kind", "token", "services", "for"); err != nil {
				return err
			}
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Token, "token", "", "Use a session token you already hold: the only `value` taken is -, which reads standard input")
	fl.BoolVar(&o.FromEnv, "from-env", false, "Like --token, with the token taken from ONECLI_AGENT_TOKEN")
	fl.StringVar(&o.Vault, "vault", "", "With your sign-in: start the session on this `vault` (id, name or slug)")
	fl.StringSliceVar(&o.Services, "services", nil, "With your sign-in: only these `services`, comma-separated (unset: all of them)")
	fl.StringVar(&o.Gateway, "gateway", "", gatewayFlagHelp)
	addLifeFlags(cmd, &o.Life, "With your sign-in: ")
	fl.StringVar(&o.Name, "name", "", "The session's `name` (unset: the server picks one)")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent you are: claude, codex, cursor, hermes, jcode, opencode, openclaw (unset: guessed)")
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
	for _, login := range r.AgentLogins {
		b.WriteString("  " + st.Dim("model    ") + " " + login.Agent + ": a stand-in login, in " + login.File + "\n")
	}
	if r.ExpiresAt != nil {
		b.WriteString("  " + st.Dim("ends     ") + " " + *r.ExpiresAt + "\n")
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
			action: "to use another service, run 'onecli request <app>' and send your person its line. If the run's session is over, " + actionRunAgain}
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
	// sign-in. A vault named asks for the sign-in outright, and with none
	// the refusal is the sign-in's own.
	held := o.Token != "" || o.FromEnv
	signIn := !held && (o.Vault != "" || f.hasSignIn())
	if !held && !signIn {
		return f.notSignedIn()
	}
	if signIn {
		if err := f.claimRequired("connect"); err != nil {
			return err
		}
	}
	if held && (len(o.Services) > 0 || o.Life.set()) {
		return validationErr("--services, --for and --no-expiry do not go with a token you already hold: its session has them already")
	}
	life, err := o.Life.read()
	if err != nil {
		return err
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
		"gh_config": dir + "/" + sessionenv.GHConfigDirName,
	}

	addConnectSettingsFile(files, f.Getenv)

	// What each way sends, and the call that makes the session.
	var start func(context.Context) (sessionapi.Session, error)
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
	default:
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
		in := api.NewSession{VaultID: vaultID, Services: api.AllServices, Name: o.Name,
			Runtime: f.detectRuntime(), Kind: f.agentKind(o.Kind)}
		if len(o.Services) > 0 {
			if in.Services, err = resolveServiceIDs(ctx, starter, vaultID, o.Services); err != nil {
				return err
			}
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
				return sessionapi.Session{}, namedSessionFail(err)
			}
			return sessionapi.Session{ID: got.ID, Name: got.Name, VaultID: got.VaultID, ExpiresAt: got.ExpiresAt,
				Gateway: sessionapi.Gateway(got.Gateway), Token: got.Token}, nil
		}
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
	if err := writeCA(ctx, dir, pem); err != nil {
		return err
	}
	session, err := start(ctx)
	if err != nil {
		return err
	}
	res, err := saveSession(ctx, dir, pem, client.BaseURL(), o.Gateway, session, o.NoProfile)
	if err != nil {
		return err
	}
	if res.GHWarning != "" {
		f.Printer().Warn(res.GHWarning)
	}
	if res.SettingsWarning != "" {
		f.Printer().Warn(res.SettingsWarning)
	}
	if home, err := os.UserHomeDir(); err == nil {
		// A failure never loses the session: it is said, with how to retry.
		if res.AgentLogins, err = giveAgentLogins(ctx, client, session.Token, home, f.Getenv); err != nil {
			res.AgentLoginsWarning = "the session is connected, but not every agent here has a stand-in login for its model: " + err.Error() +
				". To try again, run 'onecli disconnect' and then 'onecli connect'"
			f.Printer().Warn(res.AgentLoginsWarning)
		}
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
