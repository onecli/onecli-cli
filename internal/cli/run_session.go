package cli

// How `onecli run` gets its agent session: the one this place holds, or
// one of its own that a sign-in starts and that ends when the agent exits.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// forwarderRunConfig is the gateway configuration of a command run through
// the forwarder at proxyURL, in the shape run and exec build the child's
// environment from: the proxy at the forwarder, no token, and
// ONECLI_VAULT, so a nested onecli uses the same vault. With withCA, the
// session's cached certificate is trusted.
func forwarderRunConfig(sess sessionstore.Session, proxyURL string, withCA bool) *api.GatewayConfig {
	noProxy := sessionenv.Settings{APIHost: sess.API}.NoProxy()
	cfg := &api.GatewayConfig{Env: map[string]string{
		"NODE_USE_ENV_PROXY": "1",
		vaultEnvVar:          sess.VaultID,
	}}
	for _, kv := range sessionenv.ProxyPairs(proxyURL, noProxy) {
		cfg.Env[kv[0]] = kv[1]
	}
	if withCA {
		cfg.CACertificate = sess.CAPEM
	}
	return cfg
}

// runForwarderConfig is forwarderRunConfig for `onecli run`: the agent
// gets the handle of this run instead of a vault, so its own onecli
// commands speak for this run's session and never for the sign-in.
func runForwarderConfig(sess sessionstore.Session, proxyURL, handle string, withCA bool) *api.GatewayConfig {
	cfg := forwarderRunConfig(sess, proxyURL, withCA)
	delete(cfg.Env, vaultEnvVar)
	cfg.Env[runSessionVar] = handle
	return cfg
}

// sessionChildEnv is the environment of a command run with a sign-in: no
// session token or ids from this shell, since the command must not hold
// one and they would name another session. A vault or a run's handle is
// passed on only when cfg sets it.
func (f *Factory) sessionChildEnv(cfg *api.GatewayConfig, caPath string) []string {
	env := f.childEnv(cfg, caPath, true)
	for _, k := range []string{sessionenv.TokenVar, sessionenv.SessionIDVar, sessionenv.VaultIDVar} {
		env = stripKey(env, k)
	}
	for _, k := range []string{vaultEnvVar, runSessionVar} {
		if _, set := cfg.Env[k]; !set {
			env = stripKey(env, k)
		}
	}
	return env
}

// localProxyURL is the URL a command uses for the forwarder on port.
func localProxyURL(password string, port uint16) string {
	return "http://" + localproxy.Username + ":" + password + "@127.0.0.1:" + strconv.Itoa(int(port))
}

// forwarderSession is what `onecli run` hands the helper that keeps its
// session alive: the session, the choices a replacement starts with, and
// the secret of the run's handle (see run_session_calls.go).
type forwarderSession struct {
	Secret string `json:"secret"`
	API    string `json:"api"`
	// KeyVar is the variable the run's key came from, "" for a stored
	// sign-in (see sessionSource.keyVar).
	KeyVar   string               `json:"key_var,omitempty"`
	Ref      string               `json:"ref"`
	Services []string             `json:"services"`
	Sources  []string             `json:"sources,omitempty"`
	Name     string               `json:"name"`
	Gateway  string               `json:"gateway"`
	Session  sessionstore.Session `json:"session"`
}

// sessionForwarder is the session helper's source, from the settings its
// parent handed it (see spawnSessionForwarder), the password its
// forwarder asks for, and the secret of the run's handle.
func sessionForwarder(f *Factory, settings forwarderSettings) (*sessionSource, string, string, error) {
	password := settings.Password
	if settings.Session == nil || settings.Session.API == "" || password == "" || settings.Key == "" ||
		settings.Session.Secret == "" || settings.Session.Session.Check() != nil {
		return nil, "", "", errors.New("the session forwarder was started without its settings")
	}
	fs := *settings.Session
	f.APIHost = func() string { return fs.API }
	// The key is the one the run started its session with, of any kind
	// (a device's key from 'onecli login', a machine's auth key, a
	// person's API key): its shape is checked again, since it crossed a
	// pipe.
	if !runKeyShaped(settings.Key) {
		return nil, "", "", &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "the key this run started its session with is not a OneCLI key", action: "sign in again: 'onecli login'"}
	}
	src, err := f.newSessionSource(settings.Key, fs.Ref)
	if err != nil {
		return nil, "", "", err
	}
	// The helper's own environment holds no key: where the key came from
	// is what its parent says.
	src.keyVar = fs.KeyVar
	src.own(fs.Services, fs.Name)
	src.sources = fs.Sources
	src.gateway = fs.Gateway
	src.vaultID, src.vaultName, src.cur = fs.Session.VaultID, fs.Session.VaultName, fs.Session
	src.warn = os.Stderr
	return src, password, fs.Secret, nil
}

// runKeyShaped reports whether key has the shape of a key a run starts its
// session with: a device key, an auth key or an API key.
func runKeyShaped(key string) bool {
	return validate.DeviceKey(key) == nil || validate.AuthKey(key) == nil || validate.APIKey(key) == nil
}

// own makes the source hold a session of its own, for one `onecli run`:
// never the shared one, short-lived, with these services (nil: all) and
// this name.
func (s *sessionSource) own(services []string, name string) {
	s.store, s.services, s.life, s.name = nil, services, runSessionLife, name
}

// spawnSessionForwarder starts the detached session helper for src, which
// asks for a password, and returns its port. The session's token, the
// password and the key that started the session reach the helper in its
// settings (see forwarderSettings), never its environment or its
// arguments.
func spawnSessionForwarder(src *sessionSource, sess sessionstore.Session, password, secret string) (uint16, error) {
	return spawnForwarder(sessionForwarderFlag, sessionForwarderSettings(src, sess, password, secret))
}

// sessionForwarderSettings is what the session helper of a run is handed:
// the session, and every choice a session that replaces it starts with
// (the services, the password managers, the name, the gateway).
func sessionForwarderSettings(src *sessionSource, sess sessionstore.Session, password, secret string) forwarderSettings {
	return forwarderSettings{Password: password, Key: src.key,
		Session: &forwarderSession{Secret: secret, API: src.api, KeyVar: src.keyVar, Ref: src.ref, Services: src.services, Sources: src.sources,
			Name: src.name, Gateway: src.gateway, Session: sess}}
}

// vaultLabel names the vault for a dry run, without starting a session:
// the cached session's vault, else the one found, else the reference as
// given.
func (s *sessionSource) vaultLabel() string {
	if c, ok := s.cached(); ok {
		return c.VaultName
	}
	if s.vaultName != "" {
		return s.vaultName
	}
	return s.ref
}

// runSource is the session source of one `onecli run`: the vault the
// person means, with the services --services names (none: all of them).
func (c *runOptions) runSource(ctx context.Context) (*sessionSource, error) {
	f := c.f
	src, err := f.sessionSourceFor(ctx, c.Vault)
	if err != nil {
		return nil, err
	}
	if src.vaultID == "" {
		v, err := src.resolve(ctx)
		if err != nil {
			return nil, err
		}
		src.vaultID, src.vaultName = v.ID, v.Name
	}
	var ids []string
	if len(c.Services) > 0 {
		if ids, err = resolveServiceIDs(ctx, api.New(src.api, src.key), src.vaultID, c.Services); err != nil {
			return nil, err
		}
	}
	if len(c.Sources) > 0 {
		if src.sources, src.sourceRows, err = resolveSourceIDs(ctx, api.New(src.api, src.key), src.vaultID, c.Sources); err != nil {
			return nil, err
		}
	}
	name := ""
	if len(c.Args) > 0 {
		name = runSessionName(c.Args[0])
	}
	src.own(ids, name)
	src.gateway = c.Gateway
	return src, nil
}

// sayRunSession prints a run's first lines: the vault its session is on,
// and each password manager the session was given.
func (c *runOptions) sayRunSession(src *sessionSource, sess sessionstore.Session) {
	c.f.Printer().Stderr(usingVault(sess.VaultName, src.folder))
	for _, s := range src.sourceRows {
		c.f.Printer().Stderr("With the password manager " + output.Clean(sourceLabel(s)) + " (" + s.ID + ")")
	}
}

// sessionConfig starts the agent session of this run and the detached
// forwarder the agent's proxy points at, with a fresh password. The
// forwarder keeps the session alive and ends it when the agent exits.
// It also returns the session's token with its API, for this process only.
func (c *runOptions) sessionConfig(ctx context.Context) (*api.GatewayConfig, sessionAccess, error) {
	src, err := c.runSource(ctx)
	if err != nil {
		return nil, sessionAccess{}, err
	}
	sess, err := src.Session(ctx)
	if err != nil {
		return nil, sessionAccess{}, err
	}
	c.sayRunSession(src, sess)
	password, secret := rand.Text(), rand.Text()
	port, err := spawnSessionForwarder(src, sess, password, secret)
	if err != nil {
		src.end(ctx)
		return nil, sessionAccess{}, fmt.Errorf("could not start the local proxy: %w", err)
	}
	access := sessionAccess{client: sessionapi.New(src.api), token: sess.Token, session: &sess}
	return runForwarderConfig(sess, localProxyURL(password, port), runHandle(port, secret), !c.NoCA), access, nil
}
