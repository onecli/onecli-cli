package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/spf13/cobra"
)

// execOptions are `onecli exec -- <command>`: one command with the proxy
// and the OneCLI certificate set for it only. Unlike `run`, it uses the
// session this place holds and touches no agent config.
type execOptions struct {
	f *Factory

	NoCA   bool
	DryRun bool
	Vault  string
	// ServiceID is the service every call of the command uses where more
	// than one could serve it. "": the gateway asks (409 multiple_services).
	ServiceID string
	Args      []string

	// binary is the program Args names, and cmd the command that starts it.
	binary string
	cmd    *exec.Cmd
	// says is what the command's calls tell the gateway: the service of
	// --service-id, and this run and its command line (commandName).
	says sessionenv.ProxyName

	// waitVault is the vault the `onecli approvals wait` of the notice
	// names, so that it reaches the command's session: with a sign-in the
	// person's own --vault, else the id of the vault that was picked. ""
	// where the session is not a sign-in's: the wait finds it as exec did.
	waitVault string
	// held reads the calls of the command's session that wait for
	// approval, for the notice on its stderr (see holdWatch). Each way of running
	// sets its own. nil watches nothing.
	held heldAsk
	// seen is what this process's forwarder saw of the command's calls.
	// nil where the command reaches the gateway without one.
	seen *callsSeen
}

func newExecCmd(f *Factory) *cobra.Command {
	o := &execOptions{f: f}
	cmd := &cobra.Command{
		Use:   "exec [flags] -- <command> [args...]",
		Short: "Run one command through the gateway (an agent runs this)",
		Long: `Run one command with this agent session's proxy settings and the OneCLI
certificate set for it only: its calls go through the gateway, which adds
the credential of the service each call is for. Nothing else in your
shell changes.

An agent runs it for one tool, such as curl, gh or npm. To start a whole
agent through the gateway, a person uses 'onecli run'.

Signed in with 'onecli login' instead (or with ONECLI_AUTH_KEY set), it
runs the command through a vault the sign-in reaches: --vault, else
ONECLI_VAULT, the nearest .onecli.json, the default from 'onecli vaults
use', or the only vault it reaches. This device starts a
short agent session for all the vault's services (you do, with an API key
alone), and the command talks to a local proxy that adds its token. The
command itself never holds the token, and never a key.

When more than one service could serve a call (two accounts of one app,
or two keys for one host), the gateway refuses it with multiple_services
and lists their ids. --service-id names the one to use for every call the
command makes, for a tool that cannot send the x-onecli-service-id
header. Its id comes from 'onecli services' or that answer.

Where the gateway cannot be used as a proxy (a platform's own proxy
refuses it), exec sends each call to the gateway's address instead, by
itself: the command trusts a certificate made for this run only, removed
when it ends. HTTP/1.1 only, no WebSockets. --dry-run says which way.

A call that needs your person's approval is answered at once with 403
approval_pending: nothing was sent, and OneCLI kept the call. Then:

  1. Run the command with 'onecli exec -- <command>'.
  2. It stops with approval_pending and a link. Give your person the
     link. They approve the call, or the whole command.
  3. When they approved, run the same command again. If it stops again,
     repeat.

One approval of a command covers one run of it: its calls to that service
go through without asking. Approved on a read, it covers reads only: the
first change asks again. 15 minutes at most. Another run, or another
command, asks again. Approved on a read, only that command's waiting
reads end: a waiting change of the same command stays waiting for its own
answer. A read is a request that only reads: a GET or HEAD, or git's
clone or fetch. A GET that runs code or changes data, as a few services
have, is not one.

For a command that makes several calls, ask your person to approve the
whole command. Approved call by call, a later run sends again a write
that already gave you its answer: a new approval, and approving it does
the write a second time.

For this, onecli tells the gateway the command line with each call of the
command, and your person sees it on the approve page. Values that look
like credentials are shown as ***. A command line longer than 512 bytes
is not told: each of its calls is approved by itself.
'onecli approvals --help' lists every tool for a call that waits,
and every state of a call.

When the command ended, onecli says on stderr each kept call of this
session that waits, with the 'onecli approvals wait <id>' that gets its
answer, and the page where they answer.

It looks after a command that exits non-zero. Where exec sends the calls
to the gateway's address it reads every answer itself, so there it looks
after an answer that said a call waits, whatever the exit code, and not
otherwise. Anywhere else a command that exits 0 costs no call: if a
service answered 403 approval_pending and the command still exited 0,
'onecli approvals' lists what waits.

A command that still runs after 1.5 seconds is watched as it runs too:
onecli looks every few seconds and says each call of this session that
waits and was not said yet. That may be a call an earlier command left
waiting. Each line names its call, and the command to run again is the
one that call came from.

A call that cannot be kept (a body over 1 MiB, git, a model provider)
stops the same way, with approval_pending and the link, and so does any
call while your organization's kept calls are at their size limit.
Nothing of it is stored, so your person can only approve the whole
command or deny. When they approved, run the same command again. A read
whose answer is over 1 MiB: ask your person to approve the command. A
clone or fetch is covered whole by one approval of its command.

Such a call waits on its open connection instead only when there is no
command to approve (a command line over 512 bytes), when it was sent with
the header X-OneCLI-Keep: false, for Postgres, and for a request whose
answer carries a secret (GitHub's secret scanning alerts): only that one
call can be approved, not its command. While the command runs,
onecli says on stderr each call the gateway holds. Your person
answers it while it waits, for up to 3 minutes. If nobody answers it
fails with 403 manual_approval_denied, reason "expired", and the answer
carries url, the approve link. Tell your person and give them the link
first, and run the command again when they are ready. For a call sent
with the header, they can approve the whole command on that page.

onecli prints the link of the page where your person answers. It opens
nothing: give the link to your person.

onecli exec ends with the command's own exit code.`,
		Example: `  onecli exec -- curl https://api.github.com/user
  onecli exec --vault Production -- gh pr list
  onecli exec --service-id <service> -- gh pr list
  onecli exec --dry-run -- npm publish`,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Args = args
			return o.run(cmd.Context())
		},
	}
	// Flags after the command belong to the command.
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().BoolVar(&o.NoCA, "no-ca", false, "Do not set the OneCLI certificate for the command")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show the command and the names of the variables it would get, without running it")
	cmd.Flags().StringVar(&o.ServiceID, "service-id", "", "Use the service with this `id` where more than one could serve a call")
	addSessionVaultFlag(cmd, &o.Vault)
	return cmd
}

// heldSettings resolves this place's settings: agent.env when it holds
// the token in use, else the token and GET /v2/agent-sessions/me.
func (f *Factory) heldSettings(ctx context.Context, client *sessionapi.Client) (sessionenv.Settings, string, error) {
	token, dir, err := f.sessionToken()
	if err != nil {
		return sessionenv.Settings{}, "", err
	}
	s := sessionenv.Settings{
		Token:      token,
		APIHost:    client.BaseURL(),
		CAFile:     filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	}
	vals, _ := sessionenv.Read(filepath.Join(dir, sessionenv.FileName))
	if vals[sessionenv.TokenVar] == token {
		if u, perr := url.Parse(vals["HTTPS_PROXY"]); perr == nil && u.Host != "" {
			s.Scheme, s.Address = u.Scheme, u.Host
			s.SessionID, s.VaultID = vals[sessionenv.SessionIDVar], vals[sessionenv.VaultIDVar]
		}
	}
	if s.Address == "" {
		self, err := client.Me(ctx, token)
		if err != nil {
			return sessionenv.Settings{}, "", sessionFail(err)
		}
		// As this machine reaches it: the rule connect writes agent.env by.
		s.Scheme, s.Address = self.Gateway.Scheme, localGatewayAddress(self.Gateway.Address, "", client.BaseURL())
		if err := checkServedGateway(s.Address); err != nil {
			return sessionenv.Settings{}, "", err
		}
		s.SessionID, s.VaultID = self.ID, self.Vault.ID
	}
	if err := s.Check(); err != nil {
		return sessionenv.Settings{}, "", err
	}
	return s, dir, nil
}

// gatewayPEM reads the gateway's certificate next to agent.env, or fetches
// it. A file in a dir that group or others can write is not trusted: it
// may have been planted, and every command run here would trust it. The
// file is the certificate of the gateway of the session agent.env holds:
// with another token in use (see fileTokenInUse) it is another gateway's,
// and the certificate is fetched from the API in use.
func (f *Factory) gatewayPEM(ctx context.Context, client *sessionapi.Client, dir string) ([]byte, error) {
	if sessionenv.PrivateDir(dir) && fileTokenInUse(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, sessionenv.CAFileName)); err == nil &&
			bytes.Contains(data, []byte("-----BEGIN CERTIFICATE-----")) {
			return data, nil
		}
	}
	return f.fetchCA(ctx, client)
}

// fetchCA fetches the gateway's certificate, warning first when the API
// is plain http to a host other than loopback.
func (f *Factory) fetchCA(ctx context.Context, client *sessionapi.Client) ([]byte, error) {
	if w := sessionapi.PlainHTTPWarning(client.BaseURL()); w != "" {
		f.Printer().Stderr(w)
	}
	return client.CA(ctx)
}

// heldRunConfig builds the gateway configuration from the session this
// place holds, so run and exec build the child's environment with the
// same code. name is the proxy user name the proxy URLs carry: the zero
// value, or what one command says of its calls.
func (f *Factory) heldRunConfig(ctx context.Context, client *sessionapi.Client, withCA bool, name sessionenv.ProxyName) (*api.GatewayConfig, error) {
	s, dir, err := f.heldSettings(ctx, client)
	if err != nil {
		return nil, err
	}
	cfg := &api.GatewayConfig{Env: map[string]string{}}
	for _, kv := range s.PairsAs(name) {
		if slices.Contains(caTrustKeys, kv[0]) || kv[0] == "PGSSLROOTCERT" {
			// Set by buildChildEnv to the combined bundle, or not at all.
			continue
		}
		cfg.Env[kv[0]] = kv[1]
	}
	if withCA {
		pem, err := f.gatewayPEM(ctx, client, dir)
		if err != nil {
			return nil, fmt.Errorf("could not get the gateway's certificate: %w", err)
		}
		cfg.CACertificate = string(pem)
	}
	return cfg, nil
}

// hasSessionToken reports whether this place holds a session token.
func hasSessionToken() bool {
	dir, err := sessionenv.Dir()
	if err != nil {
		return false
	}
	token, _ := sessionenv.Token(dir)
	return token != ""
}

// childEnv is the environment of a command run with gateway access, shared
// by run and exec. caPath "" means no certificate is set. withPG also points
// Postgres clients at the certificate, as agent.env does. gh gets the
// placeholder token over any of the shell, so a real GH_TOKEN never
// reaches the command, and git gets the rewrites after any settings the
// shell passes it, as agent.env adds them (sessionenv.GitConfigPairs).
func (f *Factory) childEnv(cfg *api.GatewayConfig, caPath string, withPG bool) []string {
	env := f.withoutKeys(buildChildEnv(os.Environ(), cfg.Env, caPath))
	if caPath != "" && withPG {
		env = setVar(env, "PGSSLROOTCERT", caPath)
	}
	env = setVar(env, sessionenv.GHTokenVar, sessionenv.GHTokenPlaceholder)
	for _, kv := range sessionenv.GitConfigPairs(func(key string) string { return envLookup(env, key) }) {
		env = setVar(env, kv[0], kv[1])
	}
	return suppressUndiciProxyWarning(env)
}

// envLookup is key's value in env as the command gets it, or "". exec.Cmd
// keeps the last of a name set more than once, so this reads the last.
func envLookup(env []string, key string) string {
	for _, kv := range slices.Backward(env) {
		if name, value, ok := strings.Cut(kv, "="); ok && sameEnvName(name, key) {
			return value
		}
	}
	return ""
}

// sameEnvName reports whether a and b name the same variable. Windows does
// not tell upper case from lower case there.
func sameEnvName(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// oneNameEach is env with every variable once, for Windows, where names
// that differ only in case are one variable. The last value wins, as it
// does there. The name in capitals does too: a shell from Git tells the
// two apart, and scripts read HTTPS_PROXY.
func oneNameEach(env []string) []string {
	at := make(map[string]int, len(env))
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || name == "" { // Windows keeps a folder per drive as "=C:=C:\..."
			out = append(out, kv)
			continue
		}
		upper := strings.ToUpper(name)
		i, seen := at[upper]
		if !seen {
			at[upper] = len(out)
			out = append(out, kv)
			continue
		}
		if had, _, _ := strings.Cut(out[i], "="); had == upper {
			name = had
		}
		out[i] = name + "=" + value
	}
	return out
}

// withCurlConfig is env with what the curl of Windows needs to trust the
// bundle at caPath: it reads no variable for that, only its own config
// file. Elsewhere, and with no bundle, env stays as it is.
func (o *execOptions) withCurlConfig(env []string, caPath string) ([]string, error) {
	pairs, err := sessionenv.CurlConfigPairs(caPath, o.binary, func(key string) string { return envLookup(env, key) })
	if err != nil {
		return nil, fmt.Errorf("writing the curl config: %w", err)
	}
	for _, kv := range pairs {
		env = setVar(env, kv[0], kv[1])
	}
	return env, nil
}

// withoutKeys is env for a command onecli starts. No key ever reaches the
// command: it works through an agent session, which is for chosen
// services and has an end. So the variables that hold a key go
// (config.KeyVars), and so does any other variable whose value holds a
// key of this run's sign-in, whatever its name.
func (f *Factory) withoutKeys(env []string) []string {
	in := f.SignIn()
	return config.WithoutKeys(env, in.APIKey, in.AuthKey)
}

// setVar is env with key set to value, once.
func setVar(env []string, key, value string) []string {
	return append(stripKey(env, key), key+"="+value)
}

// stripKey drops every KEY=... entry from env.
func stripKey(env []string, key string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if name, _, ok := strings.Cut(kv, "="); !ok || !sameEnvName(name, key) {
			out = append(out, kv)
		}
	}
	return out
}

func (o *execOptions) run(ctx context.Context) error {
	f := o.f
	args := o.Args
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return validationErr("no command given: use 'onecli exec -- <command> [args...]'")
	}
	if o.ServiceID != "" && !sessionenv.ValidServiceID(o.ServiceID) {
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "invalid service id: give the id of one of your services", action: actionSeeServices}
	}
	binary, err := exec.LookPath(args[0])
	if err != nil {
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: fmt.Sprintf("command not found: %s", args[0]), action: "check its name, or give its full path"}
	}
	// A command this system cannot start is refused here, before a session
	// starts for it, and by a dry run too.
	cmd, err := childCommand(binary, args)
	if err != nil {
		return err
	}
	o.Args, o.binary, o.cmd = args, binary, cmd
	o.says = commandName(o.ServiceID, args)
	way, err := f.sessionWayFor(o.Vault)
	if err != nil {
		return err
	}
	switch way {
	case waySignIn:
		return o.runSession(ctx)
	case wayRun:
		return o.runInsideRun(ctx)
	}
	o.says = o.says.Inside(saidOutside(os.Environ()))
	cfg, err := f.heldRunConfig(ctx, f.SessionAPI(), !o.NoCA && !o.DryRun, o.says)
	if err != nil {
		return err
	}
	up, err := enforceUpstream(cfg.Env["HTTPS_PROXY"])
	if err != nil {
		return err
	}
	callWay := o.detectWay(ctx, up, f.SessionAPI().BaseURL())
	if o.DryRun {
		return f.Printer().DryRun("Would run the command with this agent session's proxy settings", o.dryRunDetail(map[string]any{
			"env_set": envNames(cfg, !o.NoCA), "way": callWay.String(),
		}))
	}
	// The token the command gets: the services it can use are the ones
	// --service-id may name.
	if err := o.checkService(ctx, f.SessionAPI(), cfg.Env[sessionenv.TokenVar]); err != nil {
		return err
	}
	client, token := f.SessionAPI(), cfg.Env[sessionenv.TokenVar]
	o.held = func(ctx context.Context) (sessionapi.Waiting, error) { return client.WaitingCalls(ctx, token) }
	if callWay == localproxy.WayAddress {
		srv := &localproxy.Server{Upstream: func(context.Context) (localproxy.Upstream, error) { return up, nil }}
		// The command holds no token in the address form: its own onecli
		// commands reach the session at a handle of this forwarder.
		srv.Local = newTokenCalls(client, token, rand.Text())
		return o.runAddressForm(srv, sessionstore.Session{Key: sessionstore.Key{API: client.BaseURL()}})
	}
	caPath, err := o.caPath(cfg)
	if err != nil {
		return err
	}
	env, err := o.withCurlConfig(o.f.childEnv(cfg, caPath, true), caPath)
	if err != nil {
		return err
	}
	return o.start(env)
}

// runSession runs the command with a sign-in: through a forwarder in
// this process that adds the token of the sign-in's session, whose end is
// moved forward when a long command outlives it. The command never holds
// the token.
func (o *execOptions) runSession(ctx context.Context) error {
	f := o.f
	if o.DryRun {
		src, err := f.sessionSourceFor(ctx, o.Vault)
		if err != nil {
			return err
		}
		return f.Printer().DryRun("Would run the command through an agent session your sign-in starts", o.dryRunDetail(map[string]any{
			"vault":   src.vaultLabel(),
			"env_set": envNames(forwarderRunConfig(sessionstore.Session{}, "", false), !o.NoCA),
			// The session that would be probed starts only when it runs.
			"way": "proxy, or address when the proxy is blocked here (checked when it runs)",
		}))
	}
	src, sess, err := f.openSession(ctx, o.Vault, false)
	if err != nil {
		return err
	}
	client := sessionapi.New(f.APIHost())
	if err := o.checkService(ctx, client, sess.Token); err != nil {
		return err
	}
	// A vault picked at the prompt, by this folder's .onecli.json or by
	// ONECLI_VAULT may not be the one a later command picks.
	o.waitVault = cmp.Or(o.Vault, sess.VaultID)
	o.held = signInHeldAsk(src, client)
	src.proxyUser = o.says.String()
	src.warn = f.Streams.Err
	notices := &gatewayNotices{w: f.Streams.Err}
	srv := &localproxy.Server{Upstream: src.Upstream, Refused: src.Refused, Accepted: src.Accepted,
		Throttled: notices.Throttled, ClaimRequired: notices.ClaimRequired}
	up, err := src.Upstream(ctx)
	if err != nil {
		return err
	}
	if o.detectWay(ctx, up, sess.API) == localproxy.WayAddress {
		return o.runAddressForm(srv, sess)
	}
	ln, err := localproxy.Listen()
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	password := rand.Text()
	srv.Password = password
	o.watchCalls(srv)
	go func() { _ = srv.Serve(ln) }()

	cfg := forwarderRunConfig(sess, localProxyURL(password, uint16(ln.Addr().(*net.TCPAddr).Port)), !o.NoCA)
	caPath, err := o.caPath(cfg)
	if err != nil {
		return err
	}
	env, err := o.withCurlConfig(o.f.sessionChildEnv(cfg, caPath), caPath)
	if err != nil {
		return err
	}
	return o.start(env)
}

// runInsideRun runs the command inside an `onecli run`: the environment
// it was given already sends its calls through the run's forwarder, for
// the run's session, so it starts as it is. What the command's calls say
// changes only the user name the command gives the forwarder, which
// passes it on.
func (o *execOptions) runInsideRun(ctx context.Context) error {
	f := o.f
	client, err := f.runSessionClient()
	if err != nil {
		return err
	}
	if o.DryRun {
		return f.Printer().DryRun("Would run the command through the agent session of this onecli run",
			o.dryRunDetail(map[string]any{}))
	}
	if !f.runAlive() {
		return errRunEnded()
	}
	env := f.withoutKeys(os.Environ())
	if err := o.checkService(ctx, client, ""); err != nil {
		return err
	}
	// A proxy variable that is not the run's cannot carry the name. Only
	// --service-id needs it to: the command runs without it otherwise.
	if named, err := namedProxyEnv(env, o.says); err == nil {
		env = named
	} else if o.ServiceID != "" {
		return err
	}
	// The run's forwarder adds the session's token, as for status and check.
	// For this read it uses only the session it holds now, and never renews
	// one: watching alone does not keep the run's session alive.
	o.held = func(ctx context.Context) (sessionapi.Waiting, error) { return client.WaitingCalls(ctx, "") }
	return o.start(env)
}

// watchCalls makes srv, the forwarder the command's calls go through,
// tell what it sees of them (callsSeen).
func (o *execOptions) watchCalls(srv *localproxy.Server) {
	o.seen = &callsSeen{}
	o.seen.through(srv)
}

// signInHeldAsk reads the held calls of a sign-in's session with the
// token the source holds at each ask. The watcher only looks: it never
// starts a session and never moves one's end, so a command that makes no
// calls is not kept a session because onecli watches it. With no fresh
// session held the ask is skipped. The command's own calls renew the
// session through the forwarder, and the next ask finds that token.
func signInHeldAsk(src *sessionSource, client *sessionapi.Client) heldAsk {
	return func(ctx context.Context) (sessionapi.Waiting, error) {
		sess, ok := src.held()
		if !ok {
			return sessionapi.Waiting{}, errHoldAskSkipped
		}
		return client.WaitingCalls(ctx, sess.Token)
	}
}

// namedProxyEnv is env with the forwarder's user name, in each proxy
// variable, changed to the one that says name. Inside a command that
// already says something (an outer exec), the name says what it does
// inside that one (sessionenv.ProxyName.Inside). A proxy variable that is
// not the forwarder's is refused: the gateway would not be told. A name
// that says nothing changes nothing: the settings keep the user name they
// have, which is the one the forwarder takes.
func namedProxyEnv(env []string, name sessionenv.ProxyName) ([]string, error) {
	out := slices.Clone(env)
	if name == (sessionenv.ProxyName{}) {
		return out, nil
	}
	changed := false
	for i, kv := range out {
		k, v, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"}, k) {
			continue
		}
		u, err := url.Parse(v)
		var outer sessionenv.ProxyName
		ours := err == nil && u.User != nil && u.Hostname() == "127.0.0.1"
		if ours && u.User.Username() != localproxy.Username {
			outer, ours = sessionenv.ParseProxyName(u.User.Username())
		}
		if !ours {
			return nil, validationErr("--service-id needs the proxy settings onecli run made, and " + k + " is not one of them")
		}
		password, _ := u.User.Password()
		u.User = url.UserPassword(name.Inside(outer).String(), password)
		out[i], changed = k+"="+u.String(), true
	}
	if !changed {
		return nil, validationErr("--service-id needs the proxy settings onecli run made, and none is set")
	}
	return out, nil
}

// actionSeeServices is where a service's id is read.
const actionSeeServices = "see your services and their ids: onecli services"

// commandName is what the calls of one run of argv say: the service with
// this id, "" for none, a new run id and the command line, with each value
// that looks like a credential masked (sessionenv.MaskCredentials). A
// command line a name cannot carry is left out with its run, and the
// calls say the service alone.
func commandName(serviceID string, argv []string) sessionenv.ProxyName {
	name := sessionenv.ProxyName{ServiceID: serviceID}
	if command := sessionenv.CommandLine(argv); sessionenv.ValidCommand(command) {
		name.Run, name.Command = sessionenv.NewRunID(), command
	}
	return name
}

// saidOutside is what an onecli exec this command runs inside says of its
// calls: the name in the proxy settings it made, which carry the session
// token it gave the command. The zero value where there is none.
func saidOutside(env []string) sessionenv.ProxyName {
	u, err := url.Parse(envLookup(env, "HTTPS_PROXY"))
	if err != nil || u.User == nil {
		return sessionenv.ProxyName{}
	}
	if token, _ := u.User.Password(); token == "" || token != envLookup(env, sessionenv.TokenVar) {
		return sessionenv.ProxyName{}
	}
	name, _ := sessionenv.ParseProxyName(u.User.Username())
	return name
}

// dryRunDetail is a dry run's detail with the command added, and the
// service when --service-id names one.
func (o *execOptions) dryRunDetail(detail map[string]any) map[string]any {
	detail["binary"], detail["args"] = o.binary, o.Args
	if o.ServiceID != "" {
		detail["service_id"] = o.ServiceID
	}
	return detail
}

// checkService confirms, before the command runs, that --service-id names
// a service token can use. The gateway would only ignore an id it finds
// nothing for, and the command would get the multiple_services it was
// meant to avoid, so a typo fails here, with the list to pick from.
func (o *execOptions) checkService(ctx context.Context, client *sessionapi.Client, token string) error {
	if o.ServiceID == "" {
		return nil
	}
	services, err := client.Services(ctx, token)
	if err != nil {
		return sessionFail(err)
	}
	if slices.ContainsFunc(services, func(sv sessionapi.Service) bool { return sv.ID == o.ServiceID }) {
		return nil
	}
	return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
		msg: "no service this session can use has this id", action: actionSeeServices}
}

// envNames are the names of the variables a command run with cfg gets.
func envNames(cfg *api.GatewayConfig, withCA bool) []string {
	names := make([]string, 0, len(cfg.Env)+len(caTrustKeys)+1)
	for k := range cfg.Env {
		names = append(names, k)
	}
	if withCA {
		names = append(names, caTrustKeys...)
		names = append(names, "PGSSLROOTCERT")
		if runtime.GOOS == "windows" {
			names = append(names, sessionenv.CurlHomeVar)
		}
	}
	names = append(names, gitAndGHNames(withCA)...)
	slices.Sort(names)
	return slices.Compact(names)
}

// gitAndGHNames are the names childEnv sets for git and gh, as a command
// started from this environment gets them.
func gitAndGHNames(withCA bool) []string {
	names := []string{sessionenv.GHTokenVar}
	for _, kv := range sessionenv.GitConfigPairs(func(key string) string {
		if withCA && key == "GIT_SSL_CAINFO" {
			return "set" // childEnv sets it to the bundle, which adds settings on Windows
		}
		return os.Getenv(key)
	}) {
		names = append(names, kv[0])
	}
	return names
}

// caPath writes the bundle the command trusts, or "" when cfg has no
// certificate: system roots plus the gateway's, since SSL_CERT_FILE
// replaces a trust store and the command may reach hosts past the proxy.
func (o *execOptions) caPath(cfg *api.GatewayConfig) (string, error) {
	if cfg.CACertificate == "" {
		return "", nil
	}
	return writeGatewayCACert(cfg.CACertificate)
}

// start runs the command with env and ends with its exit code. While it
// runs, the calls of its session that wait for approval are said on its
// stderr, and once more when it ended with a reason to think one was
// refused: a kept call ends its command at once. What the command
// answered is never the watcher's to change.
func (o *execOptions) start(env []string) error {
	cmd := o.cmd
	if runtime.GOOS == "windows" {
		env = oneNameEach(env)
	}
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.f.Streams.In, o.f.Streams.Out, o.f.Streams.Err
	if _, file := cmd.Stderr.(*os.File); !file && o.held != nil {
		// A file takes whole lines from the command and from onecli at
		// once. Anything else is copied to by a goroutine of exec.Cmd, so
		// the two take turns. A stdout that is the same stream stays the
		// same one for exec.Cmd.
		shared := &lockedWriter{w: cmd.Stderr}
		if cmd.Stdout == cmd.Stderr {
			cmd.Stdout = shared
		}
		cmd.Stderr = shared
	}
	ended, err := startChild(cmd)
	if err == nil {
		defer ended()
		watched := o.f.watchHolds(o.held, cmd.Stderr, o.waitVault, o.seen)
		err = cmd.Wait()
		watched(err != nil)
	}
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return &exitStatus{code: ee.ExitCode()}
		}
		return fmt.Errorf("could not start %s: %w", o.Args[0], err)
	}
	return nil
}

// detectWay is how the command's calls reach the gateway at up: through
// it as a proxy, or, where that path is blocked here, in its address form
// (see localproxy.Detect). The probe's tunnel names the API's host, which
// the gateway accepts and sends nothing to. --no-ca keeps the proxy: the
// address form needs the command to trust the run's certificate.
func (o *execOptions) detectWay(ctx context.Context, up localproxy.Upstream, api string) localproxy.Way {
	u, err := url.Parse(api)
	if o.NoCA || err != nil || u.Hostname() == "" {
		return localproxy.WayProxy
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return o.f.CallWay(ctx, up, net.JoinHostPort(u.Hostname(), port))
}

// addressFormNote is the one line exec says when it switches.
const addressFormNote = "The proxy is blocked here: using the gateway's address form."

// runAddressForm runs the command through a forwarder in this process
// that sends each of its calls in the gateway's address form, with srv's
// upstream. The command's TLS ends at the forwarder, with a certificate
// authority made for this run: its key stays in memory, and its
// certificate, in a private temporary folder, is trusted by the command
// alone and removed when the command ends. The command holds no token.
// With srv.Local set to a session's calls, it gets their handle
// (ONECLI_RUN_SESSION), so its own onecli commands speak for the session.
func (o *execOptions) runAddressForm(srv *localproxy.Server, sess sessionstore.Session) error {
	f := o.f
	ca, err := localproxy.NewRunCA()
	if err != nil {
		return err
	}
	dir, err := ownerfs.MkdirTemp("onecli-exec-")
	if err != nil {
		return fmt.Errorf("making the run's certificate folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	caPath, err := writeRunCA(dir, ca.PEM())
	if err != nil {
		return err
	}
	ln, err := localproxy.Listen()
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	password := rand.Text()
	srv.Password = password
	srv.Address = &localproxy.AddressForm{CA: ca, Proxy: http.ProxyFromEnvironment, Says: o.says}
	o.watchCalls(srv)
	calls, handle := srv.Local.(*sessionCalls)
	if handle {
		// A nested exec reaches this forwarder through the handle and
		// says what its calls say by the proxy user name, as with a run's
		// forwarder: each of its requests carries what the name says.
		srv.Users = sessionenv.IsProxyName
	}
	go func() { _ = srv.Serve(ln) }()

	cfg := forwarderRunConfig(sess, localProxyURL(password, uint16(ln.Addr().(*net.TCPAddr).Port)), false)
	if sess.VaultID == "" {
		delete(cfg.Env, vaultEnvVar)
	}
	if handle {
		cfg.Env[runSessionVar] = runHandle(uint16(ln.Addr().(*net.TCPAddr).Port), calls.secret)
	}
	f.Printer().Stderr(addressFormNote)
	env, err := o.withCurlConfig(f.sessionChildEnv(cfg, caPath), caPath)
	if err != nil {
		return err
	}
	return o.start(env)
}

// writeRunCA writes the bundle a command in the address form trusts in
// dir (its owner's alone, see ownerfs.MkdirTemp): the system roots, since a
// host it reaches past the forwarder keeps its own certificate, then the
// run's CA. 0600.
func writeRunCA(dir string, caPEM []byte) (string, error) {
	roots, err := sessionenv.ReadSystemCAs()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	buf.Write(roots)
	if len(roots) > 0 && roots[len(roots)-1] != '\n' {
		buf.WriteByte('\n')
	}
	buf.Write(caPEM)
	path := filepath.Join(dir, sessionenv.CABundleFileName)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return "", fmt.Errorf("writing the run's certificate: %w", err)
	}
	return path, nil
}
