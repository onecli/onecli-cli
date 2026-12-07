package cli

// Vault sessions: a person signed in with `onecli login` (or
// ONECLI_API_KEY) runs agent commands through a vault they can use, with
// no `onecli connect`. The key is exchanged for a short-lived agent
// credential for that vault (POST /v2/vaults/{id}/sessions), cached in the
// credentials folder (internal/vaultsession), and only ever handed to the
// loopback forwarder: a command run through it never holds it.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/vaultsession"
	"github.com/spf13/cobra"
)

const (
	// vaultEnvVar names the vault a sign-in uses; a session's commands get
	// it, so a nested onecli uses the same vault.
	vaultEnvVar = "ONECLI_VAULT"
	// projectFileName holds a project's vault: {"vault": "<slug or id>"}.
	projectFileName = ".onecli.json"
	// gatewayUser is the user name the gateway proxy credential goes with.
	gatewayUser = agentenv.ProxyUser
)

// Variables that carry the session forwarder's settings to the helper
// `onecli run` forks (run_forwarder.go). The password is per run; the rest
// say which session to renew.
const (
	forwarderPasswordEnv = "ONECLI_FORWARDER_PASSWORD"
	sessionAPIEnv        = "ONECLI_SESSION_API"
	sessionRefEnv        = "ONECLI_SESSION_VAULT_REF"
	sessionVaultIDEnv    = "ONECLI_SESSION_VAULT_ID"
	sessionVaultNameEnv  = "ONECLI_SESSION_VAULT_NAME"
)

// addSessionVaultFlag adds the optional --vault of an agent command.
func addSessionVaultFlag(cmd *cobra.Command, vault *string) {
	cmd.Flags().StringVar(vault, "vault", "", "Use this `vault` with your sign-in, not a connected agent (id, name or slug)")
}

// actionSignIn is the next step when this place has no way in at all.
const actionSignIn = "sign in: 'onecli login'; or connect an agent: 'onecli connect <connect-token>'"

// useSession picks how an agent command gets its credential. A vault named
// with --vault or ONECLI_VAULT means the person's sign-in; else an agent
// credential on this machine (agent.env, ONECLI_AGENT_CREDENTIAL) is used
// as before; else a stored key means the sign-in with the vault it picks.
func (f *Factory) useSession(vaultFlag string) (bool, error) {
	if vaultFlag != "" || f.Getenv(vaultEnvVar) != "" {
		return true, nil
	}
	if hasAgentCredential() {
		return false, nil
	}
	if f.PersonKey() != "" {
		return true, nil
	}
	return false, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
		msg: "not signed in and no agent credential: ONECLI_AGENT_CREDENTIAL is not set and no agent.env was found", action: actionSignIn}
}

// namedVault is the vault the person named, nearest first: --vault,
// ONECLI_VAULT, the .onecli.json nearest the working folder, then the
// config default. "" when none names one.
func (f *Factory) namedVault(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if v := f.Getenv(vaultEnvVar); v != "" {
		return v, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("reading the working folder: %w", err)
	}
	if v, err := projectVault(wd); v != "" || err != nil {
		return v, err
	}
	return config.DefaultVault(), nil
}

// projectVault is the vault of the .onecli.json nearest dir, walking up to
// the root, or "" with none.
func projectVault(dir string) (string, error) {
	for {
		path := filepath.Join(dir, projectFileName)
		data, err := os.ReadFile(path)
		if err == nil {
			var p struct {
				Vault string `json:"vault"`
			}
			if json.Unmarshal(data, &p) != nil {
				return "", validationErr(path + " is not valid JSON: it should be {\"vault\": \"<vault>\"}")
			}
			if p.Vault != "" {
				return p.Vault, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil
		}
		dir = parent
	}
}

// sessionSource gives out the current session for one vault, minting a new
// one through the cache when it runs low. It is safe to share between
// goroutines: the forwarder asks it on each new connection.
type sessionSource struct {
	f   *Factory
	key string
	// store is the cache; nil when the key has no id to file sessions
	// under, so each run mints its own.
	store *vaultsession.Store
	// api and tokenID say whose sessions these are; ref is the vault as the
	// person named it (or vaultsession.Implicit).
	api, tokenID, ref string
	// vaultID and vaultName are set once the vault is known: from the
	// cache's memory of ref, or when resolve finds it.
	vaultID, vaultName string
	resolve            func(context.Context) (api.Vault, error)
	// resolvedNow is set when this run found the vault in the list, so a
	// 404 for its session means the server has no vault sessions.
	resolvedNow bool
	// proxyUser is the proxy user name the forwarder sends the session's
	// credential with: gatewayUser, or an item's (agentenv.ItemProxyUser)
	// for one command. Set before the forwarder starts, never after.
	proxyUser string

	mu  sync.Mutex
	cur vaultsession.Session
	// For a forwarder: credentials the gateway refused, when one was last
	// replaced, and whether the sign-in stopped working (calls are then
	// refused, with no more tries). warn hears the one line that says so.
	refused     map[string]bool
	lastRecover time.Time
	stopped     bool
	warn        io.Writer
}

// recoverEvery bounds how often a forwarder replaces a refused credential.
const recoverEvery = 30 * time.Second

// newSessionSource is the source for the vault named ref (or
// vaultsession.Implicit) with the person's key. A vault the cache
// remembers for ref, with a fresh session, needs no call to find.
func (f *Factory) newSessionSource(key, ref string) (*sessionSource, error) {
	s := &sessionSource{f: f, key: key, api: f.APIHost(), tokenID: vaultsession.TokenID(key), ref: ref, proxyUser: gatewayUser}
	if s.tokenID != "" {
		dir, err := config.CredentialsDir()
		if err != nil {
			return nil, err
		}
		s.store = vaultsession.NewStore(dir)
		if e, ok := s.store.VaultOf(s.api, s.tokenID, ref); ok {
			s.vaultID, s.vaultName = e.VaultID, e.VaultName
		}
	}
	return s, nil
}

// id is the cache key of the vault's sessions: by the vault's id, so its
// id, name and slug share one.
func (s *sessionSource) id() vaultsession.Key {
	return vaultsession.Key{API: s.api, TokenID: s.tokenID, Vault: s.vaultID}
}

// cached is the stored session, when one is still fresh. No network call.
func (s *sessionSource) cached() (vaultsession.Session, bool) {
	if s.store == nil || s.vaultID == "" {
		return vaultsession.Session{}, false
	}
	return s.store.Lookup(s.id())
}

// Session is the current session, renewed when it runs low. A renewal
// goes through the cache under its lock, like exec: a fresh credential
// another command or run filed for the vault is taken, and only with none
// is one minted. Long runs renewing together end on one new credential.
func (s *sessionSource) Session(ctx context.Context) (vaultsession.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.Credential != "" && s.cur.Fresh() {
		return s.cur, nil
	}
	return s.renewLocked(ctx)
}

// renewLocked gets a session other than the one held, with s.mu held.
func (s *sessionSource) renewLocked(ctx context.Context) (vaultsession.Session, error) {
	if s.vaultID == "" {
		v, err := s.resolve(ctx)
		if err != nil {
			return vaultsession.Session{}, err
		}
		s.vaultID, s.vaultName, s.resolvedNow = v.ID, v.Name, true
	}
	var sess vaultsession.Session
	var err error
	if s.store == nil {
		sess, err = s.mint(ctx)
		sess.Key = s.id()
	} else {
		sess, err = s.store.Get(ctx, s.id(), vaultsession.Options{Alias: s.ref, Avoid: s.cur.Credential}, s.mint)
	}
	if err != nil {
		return vaultsession.Session{}, err
	}
	s.cur, s.vaultName = sess, sess.VaultName
	return sess, nil
}

// Upstream is the gateway with the current session's credential, for the
// forwarder. Once the sign-in stopped working, every call is refused.
func (s *sessionSource) Upstream(ctx context.Context) (localproxy.Upstream, error) {
	if s.isStopped() {
		return localproxy.Upstream{}, errSignInStopped
	}
	sess, err := s.Session(ctx)
	if err != nil {
		s.mu.Lock()
		s.fail(err)
		s.mu.Unlock()
		return localproxy.Upstream{}, err
	}
	return localproxy.Gateway(sess.Gateway.Scheme, sess.Gateway.Address, s.proxyUser, sess.Credential)
}

var errSignInStopped = errors.New("the sign-in stopped working for this vault")

func (s *sessionSource) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// Refused is told the gateway refused u's credential. The held session is
// dropped (and the cached one, if it is the same credential) and another
// is got through the cache, which mints one. That happens at most once
// per credential and once per recoverEvery. It reports whether the call
// should be tried again with the new session.
func (s *sessionSource) Refused(u localproxy.Upstream) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.cur.Credential == "" {
		return false
	}
	bad := s.cur.Credential
	if localproxy.BasicAuth(s.proxyUser, bad) != u.Auth {
		// Another call replaced it already: try with that one.
		return true
	}
	if s.refused[bad] || time.Since(s.lastRecover) < recoverEvery {
		return false
	}
	if s.refused == nil {
		s.refused = map[string]bool{}
	}
	s.refused[bad], s.lastRecover = true, time.Now()
	if s.store != nil {
		_ = s.store.Drop(s.id(), bad)
	}
	if _, err := s.renewLocked(context.Background()); err != nil {
		if !s.fail(err) {
			// Not the sign-in (the network, say): try again later.
			delete(s.refused, bad)
		}
		return false
	}
	return true
}

// fail stops the forwarder when err says the sign-in no longer works for
// the vault (the key stopped, or the vault is no longer usable), with one
// line on warn. It reports whether it stopped. Called with s.mu held.
func (s *sessionSource) fail(err error) bool {
	var ce *cliError
	if !errors.As(err, &ce) {
		return false
	}
	var line string
	switch ce.exit {
	case exitcode.AuthRequired, exitcode.Forbidden:
		line = "onecli: your sign-in stopped working for vault " + output.Clean(s.label()) + ": run onecli login"
	case exitcode.NotFound:
		line = "onecli: vault " + output.Clean(s.label()) + " is no longer usable with your sign-in: ask for access, or name another vault"
	default:
		return false
	}
	if !s.stopped && s.warn != nil {
		_, _ = fmt.Fprintln(s.warn, line)
	}
	s.stopped = true
	return true
}

// label names the vault for a person.
func (s *sessionSource) label() string {
	if s.vaultName != "" {
		return s.vaultName
	}
	if s.vaultID != "" {
		return s.vaultID
	}
	return s.ref
}

// mint exchanges the key for a new session for the known vault, then
// fetches the gateway's certificate once, so a reused session needs no
// call at all.
func (s *sessionSource) mint(ctx context.Context) (vaultsession.Session, error) {
	f := s.f
	client := agentapi.New(f.APIHost())
	host, _ := os.Hostname()
	got, err := client.StartSession(ctx, s.key, s.vaultID, agentapi.SessionInput{
		Host: host, Runtime: f.detectRuntime(), Kind: f.agentKind(""),
	})
	if err != nil {
		if ae, ok := errors.AsType[*agentapi.Error](err); ok && ae.StatusCode == http.StatusNotFound && s.resolvedNow {
			return vaultsession.Session{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
				msg:    "this OneCLI server can't start a vault session yet",
				action: "update the server, or connect an agent with 'onecli connect'"}
		}
		return vaultsession.Session{}, sessionFail(err)
	}
	expires, err := time.Parse(time.RFC3339, got.ExpiresAt)
	if err != nil {
		return vaultsession.Session{}, errors.New("the server's answer had an expiry that is not an ISO 8601 time")
	}
	pem, err := f.fetchCA(ctx, client)
	if err != nil {
		return vaultsession.Session{}, fmt.Errorf("could not get the gateway's certificate: %w", err)
	}
	sess := vaultsession.Session{
		AgentID: got.AgentID, VaultID: s.vaultID, VaultName: s.vaultName, Credential: got.Credential,
		ExpiresAt: expires, Gateway: vaultsession.Gateway(got.Gateway), CAPEM: string(pem),
	}
	if err := sess.Check(); err != nil {
		return vaultsession.Session{}, err
	}
	return sess, nil
}

// sessionFail maps a refused session onto a CLI error.
func sessionFail(err error) error {
	var e *agentapi.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.StatusCode {
	case http.StatusUnprocessableEntity:
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: e.Message,
			action: "your key expires in a few minutes: run 'onecli login'"}
	case http.StatusForbidden:
		return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden, msg: e.Message,
			action: "sign in with a key that may use vaults: 'onecli login'"}
	}
	return ownerFail(err)
}

// openSession resolves the vault the person means and returns its session
// source with a current session: from the cache when one is fresh (no
// network call), else minted. It says on stderr which vault is used.
func (f *Factory) openSession(ctx context.Context, vaultFlag string) (*sessionSource, vaultsession.Session, error) {
	src, err := f.sessionSourceFor(ctx, vaultFlag)
	if err != nil {
		return nil, vaultsession.Session{}, err
	}
	sess, err := src.Session(ctx)
	if err != nil {
		return nil, vaultsession.Session{}, err
	}
	f.Printer().Stderr("Using vault " + output.Clean(sess.VaultName))
	return src, sess, nil
}

// sessionSourceFor is the session source for the vault the person means:
// the one they named (see namedVault), else the only one their key can
// use. With several, a person at a terminal picks one for this run.
func (f *Factory) sessionSourceFor(ctx context.Context, vaultFlag string) (*sessionSource, error) {
	key, err := f.ownerKey()
	if err != nil {
		return nil, err
	}
	ref, err := f.namedVault(vaultFlag)
	if err != nil {
		return nil, err
	}
	client := api.New(f.APIHost(), key)
	if ref != "" {
		src, err := f.newSessionSource(key, ref)
		if err != nil {
			return nil, err
		}
		src.resolve = func(ctx context.Context) (api.Vault, error) { return resolveVault(ctx, client, ref) }
		return src, nil
	}
	src, err := f.newSessionSource(key, vaultsession.Implicit)
	if err != nil {
		return nil, err
	}
	if _, ok := src.cached(); ok {
		return src, nil
	}
	v, picked, err := f.onlyVault(ctx, client)
	if err != nil {
		return nil, err
	}
	if picked {
		// A pick holds for this run only: it is filed under the vault, not
		// as the implicit one.
		if src, err = f.newSessionSource(key, v.ID); err != nil {
			return nil, err
		}
	}
	src.vaultID, src.vaultName, src.resolvedNow = v.ID, v.Name, true
	return src, nil
}

// onlyVault is the one vault the key can use. With several, a person at a
// terminal picks one (picked is true); anyone else gets a CONFLICT that
// lists them and says how to name one.
func (f *Factory) onlyVault(ctx context.Context, client *api.Client) (api.Vault, bool, error) {
	first, err := client.FirstVaults(ctx, 2)
	if err != nil {
		return api.Vault{}, false, ownerFail(err)
	}
	switch len(first) {
	case 0:
		return api.Vault{}, false, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "your key cannot use any vault", action: "ask for access to a vault, then try again"}
	case 1:
		return first[0], false, nil
	}
	vaults, err := client.Vaults(ctx)
	if err != nil {
		return api.Vault{}, false, ownerFail(err)
	}
	if !f.canPrompt() {
		names := make([]string, 0, len(vaults))
		for _, v := range vaults {
			names = append(names, output.Clean(v.Name)+" ("+v.ID+")")
		}
		return api.Vault{}, false, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg: "your key can use several vaults: " + strings.Join(names, ", "),
			action: "name one: --vault <vault>, or ONECLI_VAULT=<vault>, or save it: " +
				"'onecli vaults use <vault>' (add --here for this folder only)"}
	}
	v, err := f.pickVault(vaults)
	return v, err == nil, err
}

// pickVault asks the person at the terminal which vault to use this run.
func (f *Factory) pickVault(vaults []api.Vault) (api.Vault, error) {
	var b strings.Builder
	b.WriteString("Your key can use several vaults. Pick one for this run:\n")
	for i, v := range vaults {
		fmt.Fprintf(&b, "  %d) %s (%s)\n", i+1, output.Clean(v.Name), v.ID)
	}
	fmt.Fprintf(&b, "Vault [1-%d]: ", len(vaults))
	_, _ = fmt.Fprint(f.Streams.Err, b.String())
	line, err := f.Streams.ReadLine()
	if err != nil {
		return api.Vault{}, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(vaults) {
		return api.Vault{}, validationErr(fmt.Sprintf("pick a number from 1 to %d", len(vaults)))
	}
	v := vaults[n-1]
	f.Printer().Stderr("Tip: to use it here without asking, run: onecli vaults use " + vaultRef(v) + " --here")
	return v, nil
}

// vaultRef is how a saved setting names a vault: its slug, else its id.
func vaultRef(v api.Vault) string {
	if v.Slug != nil && *v.Slug != "" {
		return *v.Slug
	}
	return v.ID
}

// sessionRunConfig is the gateway configuration of a command run through
// the forwarder at proxyURL, in the shape run and exec build the child's
// environment from: the proxy at the forwarder, no credential, and
// ONECLI_VAULT, so a nested onecli uses the same vault. With withCA, the
// session's cached certificate is trusted.
func sessionRunConfig(sess vaultsession.Session, proxyURL string, withCA bool) *api.ContainerConfig {
	noProxy := agentenv.Settings{APIHost: sess.API}.NoProxy()
	cfg := &api.ContainerConfig{Env: map[string]string{
		"NODE_USE_ENV_PROXY": "1",
		vaultEnvVar:          sess.VaultID,
	}}
	for _, kv := range agentenv.ProxyPairs(proxyURL, noProxy) {
		cfg.Env[kv[0]] = kv[1]
	}
	if withCA {
		cfg.CACertificate = sess.CAPEM
	}
	return cfg
}

// sessionChildEnv is the environment of a command run in a session: no
// agent credential or agent ids from this shell, since the command must not
// hold one and they would name another agent.
func sessionChildEnv(cfg *api.ContainerConfig, caPath string) []string {
	env := childEnv(cfg, caPath, true)
	for _, k := range []string{agentenv.CredentialVar, "ONECLI_AGENT_ID", "ONECLI_VAULT_ID"} {
		env = stripKey(env, k)
	}
	return env
}

// localProxyURL is the URL a command uses for the forwarder on port.
func localProxyURL(password string, port uint16) string {
	return "http://" + localproxy.Username + ":" + password + "@127.0.0.1:" + strconv.Itoa(int(port))
}

// sessionForwarderServer is the session helper's forwarder, from what the
// parent passed in its environment (see spawnSessionForwarder).
func sessionForwarderServer(f *Factory) (*localproxy.Server, error) {
	host, ref, id := os.Getenv(sessionAPIEnv), os.Getenv(sessionRefEnv), os.Getenv(sessionVaultIDEnv)
	password := os.Getenv(forwarderPasswordEnv)
	if host == "" || ref == "" || id == "" || password == "" {
		return nil, errors.New("the session forwarder was started without its settings")
	}
	f.APIHost = func() string { return host }
	key, err := f.ownerKey()
	if err != nil {
		return nil, err
	}
	src, err := f.newSessionSource(key, ref)
	if err != nil {
		return nil, err
	}
	src.vaultID, src.vaultName = id, os.Getenv(sessionVaultNameEnv)
	src.warn = os.Stderr
	return &localproxy.Server{Upstream: src.Upstream, Refused: src.Refused, Password: password}, nil
}

// spawnSessionForwarder starts the detached session helper for src, which
// asks for a password, and returns its port.
func spawnSessionForwarder(src *sessionSource, password string) (uint16, error) {
	return spawnForwarder(sessionForwarderFlag, []string{
		forwarderPasswordEnv + "=" + password,
		sessionAPIEnv + "=" + src.api,
		sessionRefEnv + "=" + src.ref,
		sessionVaultIDEnv + "=" + src.vaultID,
		sessionVaultNameEnv + "=" + src.vaultName,
	})
}

// vaultLabel names the vault for a dry run, without a mint: the cached
// session's vault, else the one found, else the reference as given.
func (s *sessionSource) vaultLabel() string {
	if c, ok := s.cached(); ok {
		return c.VaultName
	}
	if s.vaultName != "" {
		return s.vaultName
	}
	return s.ref
}

// sessionConfig opens the vault session for run and starts the detached
// forwarder the agent's proxy points at, with a fresh password for this
// run. The forwarder renews the session through the cache on its own.
func (c *runOptions) sessionConfig(ctx context.Context) (*api.ContainerConfig, error) {
	src, sess, err := c.f.openSession(ctx, c.Vault)
	if err != nil {
		return nil, err
	}
	password := rand.Text()
	port, err := spawnSessionForwarder(src, password)
	if err != nil {
		return nil, fmt.Errorf("could not start the local proxy: %w", err)
	}
	return sessionRunConfig(sess, localProxyURL(password, port), !c.NoCA), nil
}
