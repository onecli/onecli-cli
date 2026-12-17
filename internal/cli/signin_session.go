package cli

// A sign-in's agent sessions: a device signed in with `onecli login`
// (or with a key in ONECLI_AUTH_KEY or ONECLI_API_KEY) runs agent
// commands through a vault it can use, with no `onecli connect`. Its key
// (see Factory.starterKey) starts a short agent session on that vault
// (POST /v2/agent-sessions) and moves its end forward while it is in
// use. `exec`, `status`, `services` and `check` share one per vault, kept
// in the credentials folder (internal/sessionstore) and ended by
// `onecli logout`. `run` starts its own and ends it when the agent exits.
// The token is only ever handed to the loopback forwarder: a command run
// through it never holds it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

const (
	// vaultEnvVar names the vault a sign-in uses; a session's commands get
	// it, so a nested onecli uses the same vault.
	vaultEnvVar = "ONECLI_VAULT"
	// projectFileName holds a project's vault: {"vault": "<slug or id>"}.
	projectFileName = ".onecli.json"
	// gatewayUser is the user name the gateway proxy credential goes with.
	gatewayUser = sessionenv.ProxyUser
)

const (
	// sharedSessionLife is how long the session `exec` and the reads share
	// lasts from its last extension.
	sharedSessionLife = time.Hour
	// runSessionLife is the same for the session of one `onecli run`. It
	// is short, so a run that is killed and cannot end its session leaves
	// one that runs out by itself.
	runSessionLife = 15 * time.Minute
	// keepAliveEvery is how often a run's forwarder looks at its session's
	// end, to move it forward before it runs low.
	keepAliveEvery = time.Minute
	// followVaultEvery is how often, at most, a command checks what the
	// vault of the shared session gained. A check on every command would
	// put a call in front of each 'onecli exec'. With this, a service a
	// person connects works within seconds, and commands run back to back
	// stay as fast as they were.
	followVaultEvery = 20 * time.Second
	// followVaultAdds is how many services one check gives a session at
	// a time.
	followVaultAdds = 8
)

// followVaultTimeout bounds one such check, with every call it makes: it
// runs before a command that is ready, and must not hold it up for long.
// Tests shorten it.
var followVaultTimeout = 5 * time.Second

// addSessionVaultFlag adds the optional --vault of an agent command.
func addSessionVaultFlag(cmd *cobra.Command, vault *string) {
	cmd.Flags().StringVar(vault, "vault", "", "Use this `vault` with your sign-in, not the session connected here (id, name or slug)")
}

// actionSignIn is the next step when this place has no way in at all.
const actionSignIn = "sign in: " + actionLoginOrSignup + "; or ask your person for an agent session: 'onecli connect'"

// actionLoginOrSignup names both ways to an account, by whether a person
// is here to approve in a browser.
const actionLoginOrSignup = "'onecli login' when your person is here, 'onecli signup' when they are not"

// sessionWay is how an agent command reaches its agent session.
type sessionWay int

const (
	// wayToken: with the session token this place holds.
	wayToken sessionWay = iota
	// wayRun: through the forwarder of the `onecli run` it is inside.
	wayRun
	// waySignIn: with a session this computer's sign-in starts.
	waySignIn
)

// sessionWayFor picks how an agent command reaches its session, in this
// order (help topic "environment" says it too):
//
//  1. ONECLI_AGENT_TOKEN: the session whose token it is.
//  2. ONECLI_RUN_SESSION: the session of the `onecli run` it is inside.
//  3. agent.env: the session connected here.
//  4. This computer's sign-in, with the vault it picks.
//
// A vault named with --vault or ONECLI_VAULT asks for the sign-in outright.
func (f *Factory) sessionWayFor(vaultFlag string) (sessionWay, error) {
	if vaultFlag != "" || f.Getenv(vaultEnvVar) != "" {
		return waySignIn, nil
	}
	if sessionenv.ValidToken(os.Getenv(sessionenv.TokenVar)) {
		return wayToken, nil
	}
	if f.Getenv(runSessionVar) != "" {
		return wayRun, nil
	}
	if hasSessionToken() {
		return wayToken, nil
	}
	if !f.SignIn().Empty() {
		return waySignIn, nil
	}
	dir, _ := sessionenv.Dir()
	return wayToken, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, action: actionSignIn,
		msg: "not signed in and no agent session: " + noTokenReason(dir)}
}

// sessionSource gives out the current agent session of a sign-in for one
// vault, starting one when there is none and moving its end forward when
// it runs low. It is safe to share between goroutines: the forwarder asks
// it on each new connection.
type sessionSource struct {
	f *Factory
	// key is the key that started the session and changes it: an auth
	// key, or a person's API key. keyVar is the variable it came from, ""
	// for a stored sign-in: it decides what a dead key's next step is.
	key, keyVar string
	// store is the shared cache. nil means the source owns its session
	// (one `onecli run`, or a key with no id to file sessions under).
	store *sessionstore.Store
	// api and tokenID say whose sessions these are; ref is the vault as the
	// person named it (or sessionstore.Implicit).
	api, tokenID, ref string
	// vaultID and vaultName are set once the vault is known: from the
	// cache's memory of ref, or when resolve finds it.
	vaultID, vaultName string
	resolve            func(context.Context) (api.Vault, error)
	// folder is where the .onecli.json that named the vault is, "" when
	// the person named it another way (see namedVault).
	folder string
	// services are the ids of the services a new session gets. nil means
	// every service the vault has when it starts.
	services []string
	// sources are the ids of the paired password managers a new session
	// may read from. None unless the person named them: never implied.
	// sourceRows are the same ones as the vault listed them, for the
	// line a run prints.
	sources    []string
	sourceRows []api.Source
	// name is the name a new session gets (see sessionNames): this
	// machine's for the shared one, the command's and the machine's for a
	// run. "" lets the server pick.
	name string
	// life is how long the session lasts from its last extension.
	life time.Duration
	// proxyUser is the proxy user name the forwarder sends the session's
	// token with: gatewayUser, or a service's (sessionenv.ServiceProxyUser)
	// for one command. Set before the forwarder starts, never after.
	proxyUser string
	// gateway is the person's --gateway, "" when not given (see
	// localGatewayAddress).
	gateway string

	mu  sync.Mutex
	cur sessionstore.Session
	// For a forwarder: tokens the gateway refused, the credential it last
	// took, when a token was last replaced, and whether the session stopped for good (calls are then
	// refused, with no more tries). warn hears the one line that says so.
	refused     map[string]bool
	accepted    string
	lastRecover time.Time
	stopped     bool
	// paused: the session read paused when its token was last refused. It
	// is not stopped: the same token works again by itself.
	paused bool
	warn   io.Writer
}

// recoverEvery bounds how often a forwarder replaces a refused token.
const recoverEvery = 30 * time.Second

// newSessionSource is the source for the vault named ref (or
// sessionstore.Implicit) with the key that starts its sessions. A vault the cache
// remembers for ref, with a fresh session, needs no call to find.
func (f *Factory) newSessionSource(key, ref string) (*sessionSource, error) {
	s := &sessionSource{f: f, key: key, keyVar: keyVarOf(key), api: f.APIHost(), tokenID: sessionstore.TokenID(key), ref: ref,
		proxyUser: gatewayUser, life: sharedSessionLife, name: machineName()}
	if s.tokenID != "" {
		dir, err := config.CredentialsDir()
		if err != nil {
			return nil, err
		}
		s.store = sessionstore.NewStore(dir)
		if e, ok := s.store.VaultOf(s.api, s.tokenID, ref); ok {
			s.vaultID, s.vaultName = e.VaultID, e.VaultName
		}
	}
	return s, nil
}

// id is the cache key of the vault's session: by the vault's id, so its
// id, name and slug share one.
func (s *sessionSource) id() sessionstore.Key {
	return sessionstore.Key{API: s.api, TokenID: s.tokenID, Vault: s.vaultID}
}

// cached is the stored session, when one is still fresh. No network call.
func (s *sessionSource) cached() (sessionstore.Session, bool) {
	if s.store == nil || s.vaultID == "" {
		return sessionstore.Session{}, false
	}
	return s.store.Lookup(s.id())
}

// held is the session held now, when it is still fresh. It makes no call
// and changes nothing: no session is started and no end is moved. It is
// for a reader that only looks, such as the watcher of held calls.
func (s *sessionSource) held() (sessionstore.Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur, s.cur.Fresh()
}

// Session is the current session, with its end moved forward when it runs
// low. A shared one goes through the cache under its lock, so commands
// running together end on one session.
func (s *sessionSource) Session(ctx context.Context) (sessionstore.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.Fresh() {
		return s.cur, nil
	}
	return s.renewLocked(ctx, "")
}

// renewLocked extends the session held or starts another, with s.mu held.
// avoid is a token the gateway refused: a session with it is never kept.
func (s *sessionSource) renewLocked(ctx context.Context, avoid string) (sessionstore.Session, error) {
	if s.vaultID == "" {
		v, err := s.resolve(ctx)
		if err != nil {
			return sessionstore.Session{}, err
		}
		s.vaultID, s.vaultName = v.ID, v.Name
	}
	var sess sessionstore.Session
	var err error
	if s.store == nil {
		stale := s.cur
		if avoid != "" && stale.Token == avoid {
			stale = sessionstore.Session{}
		}
		sess, err = s.start(ctx, stale)
		sess.Key = s.id()
	} else {
		sess, err = s.store.Get(ctx, s.id(), sessionstore.Options{Alias: s.ref, Avoid: avoid}, s.start)
	}
	if err != nil {
		return sessionstore.Session{}, err
	}
	// One held from an earlier run was checked against that run's
	// --gateway, not this one's: the address its calls go to now must be
	// one that can be used. It is never ended for it.
	if err := checkServedGateway(localGatewayAddress(sess.Gateway.Address, s.gateway, s.api)); err != nil {
		return sessionstore.Session{}, err
	}
	s.cur, s.vaultName = sess, sess.VaultName
	return sess, nil
}

// Upstream is the gateway with the current session's token, for the
// forwarder. Once the session stopped for good, every call is refused.
func (s *sessionSource) Upstream(ctx context.Context) (localproxy.Upstream, error) {
	if s.isStopped() {
		return localproxy.Upstream{}, errSessionStopped
	}
	sess, err := s.Session(ctx)
	if err != nil {
		s.mu.Lock()
		s.fail(err)
		s.mu.Unlock()
		return localproxy.Upstream{}, err
	}
	return localproxy.Gateway(sess.Gateway.Scheme, localGatewayAddress(sess.Gateway.Address, s.gateway, s.api), s.proxyUser, sess.Token)
}

var errSessionStopped = errors.New("the agent session stopped working for this vault")

func (s *sessionSource) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// Refused is told the gateway refused u's token. A session a person ended
// never comes back: the forwarder stops, with one line that says so. One
// that is paused is kept, with one line that says so, and nothing is
// started in its place: its token works again by itself. One
// that ran out (the machine slept past its end) is replaced by a new
// session with the same choices, at most once per token and once per
// recoverEvery. It reports whether the call should be tried again.
func (s *sessionSource) Refused(u localproxy.Upstream) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.cur.Token == "" {
		return false
	}
	bad := s.cur
	if localproxy.BasicAuth(s.proxyUser, bad.Token) != u.Auth {
		// Another call replaced it already: try with that one.
		return true
	}
	if s.refused[bad.Token] || time.Since(s.lastRecover) < recoverEvery {
		return false
	}
	if s.refused == nil {
		s.refused = map[string]bool{}
	}
	s.refused[bad.Token], s.lastRecover = true, time.Now()
	ctx := context.Background()
	// A person ended it while this command ran: it does not come back by
	// itself. A shared session ended before this command's first call is
	// only an old entry in the cache, and a new one takes its place.
	during := s.store == nil || s.accepted == u.Auth
	// Paused is asked of the session itself, with its own token. The
	// starter's read cannot say it: a session is paused when its starter
	// can no longer use the vault, and a vault it cannot use is "not
	// found" to it, as a paused identity's key is refused.
	_, own := sessionapi.New(s.api).Me(ctx, bad.Token)
	switch {
	case isPaused(own):
		// Not over, and not usable now: a new session would have the same
		// starter and be paused too. Say it once and start nothing.
		// It is not a stop either: the same token works again by itself,
		// so it stays the session of this run and is asked about again on
		// a later call.
		s.sayPaused()
		delete(s.refused, bad.Token)
		return false
	case s.paused && own == nil:
		// It is back. The gateway may take a moment more to see it: the
		// call is tried again with the same token, and nothing is started.
		s.paused = false
		delete(s.refused, bad.Token)
		return true
	case own != nil && !sessionRefused(own):
		// No answer about the session (the network, a busy API): it may be
		// paused. Start nothing and stop nothing, and ask again on a later
		// refusal.
		delete(s.refused, bad.Token)
		return false
	}
	got, err := api.New(s.api, s.key).Session(ctx, bad.SessionID)
	switch {
	case err != nil:
	case got.Status == "ended" && during:
		s.drop(ctx, bad.Token)
		s.stop("onecli: the agent session on vault " + output.Clean(s.label()) + " was ended: run the command again to start a new one")
		return false
	}
	s.drop(ctx, bad.Token)
	if _, err := s.renewLocked(ctx, bad.Token); err != nil {
		if !s.fail(err) {
			// Not the sign-in (the network, say): try again later.
			delete(s.refused, bad.Token)
		}
		return false
	}
	return true
}

// sessionRefused reports whether err is the API refusing a session's own
// token: the session is over.
func sessionRefused(err error) bool {
	e, ok := errors.AsType[*sessionapi.Error](err)
	return ok && e.StatusCode == http.StatusUnauthorized
}

// drop forgets a session's token in the cache commands share. Called with
// s.mu held.
func (s *sessionSource) drop(ctx context.Context, token string) {
	if s.store != nil {
		_ = s.store.Drop(ctx, s.id(), token)
	}
}

// sayPaused notes that the session is paused, saying so once on warn.
// The server gives every starter one reason, so the line names both.
// Called with s.mu held.
func (s *sessionSource) sayPaused() {
	if !s.paused && s.warn != nil {
		_, _ = fmt.Fprintln(s.warn, "onecli: the agent session on vault "+output.Clean(s.label())+
			" is paused: what started it cannot use this vault now (its identity is paused, or its person can no longer use the vault). "+
			"It works again when it can, and nothing new is started")
	}
	s.paused = true
}

// Accepted hears that the gateway took u's credential.
func (s *sessionSource) Accepted(u localproxy.Upstream) {
	s.mu.Lock()
	s.accepted = u.Auth
	s.mu.Unlock()
}

// fail stops the forwarder when err says the sign-in no longer works for
// the vault (the key stopped, or the vault is no longer usable), with one
// line on warn. It reports whether it stopped. A paused identity is not a
// stop: its key works again by itself. Called with s.mu held.
func (s *sessionSource) fail(err error) bool {
	ce, ok := errors.AsType[*cliError](err)
	if !ok {
		return false
	}
	if identityPaused(err) {
		s.sayPaused()
		return false
	}
	switch ce.exit {
	case exitcode.AuthRequired, exitcode.Forbidden:
		s.stop("onecli: " + s.keyWords() + " stopped working for vault " + output.Clean(s.label()) + ": " + deadKeyAction(s.keyVar))
	case exitcode.NotFound:
		s.stop("onecli: vault " + output.Clean(s.label()) + " is no longer usable with " + s.keyWords() + ": ask for access, or name another vault")
	default:
		return false
	}
	return true
}

// keyWords names the key of the source for a person: the variable it came
// from, or the sign-in.
func (s *sessionSource) keyWords() string {
	if s.keyVar != "" {
		return "the key in " + s.keyVar
	}
	return "your sign-in"
}

// stop refuses every later call, saying why once. Called with s.mu held.
func (s *sessionSource) stop(line string) {
	if !s.stopped && s.warn != nil {
		_, _ = fmt.Fprintln(s.warn, line)
	}
	s.stopped = true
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

// start gives a session that lasts s.life from now for the known vault:
// stale with its end moved forward when it is still live, else a new one.
// A new one also fetches the gateway's certificate once, so a reused
// session needs no call at all.
func (s *sessionSource) start(ctx context.Context, stale sessionstore.Session) (sessionstore.Session, error) {
	f := s.f
	client := api.New(s.api, s.key)
	seconds := int(s.life / time.Second)
	if stale.Live() {
		got, err := client.ChangeSession(ctx, stale.SessionID, api.SessionChange{ExpiresIn: seconds})
		switch {
		case err == nil:
			if stale.ExpiresAt, err = s.sessionEnd(got.ExpiresAt); err != nil {
				return sessionstore.Session{}, err
			}
			return stale, nil
		case !api.IsStatus(err, http.StatusNotFound) && !api.IsStatus(err, http.StatusConflict):
			return sessionstore.Session{}, ownerFail(err)
		}
		// It ended or is gone: a new one takes its place.
	}
	in := api.NewSession{VaultID: s.vaultID, Services: api.AllServices, ExpiresIn: seconds,
		Runtime: f.detectRuntime(), Kind: f.agentKind("")}
	if s.services != nil {
		in.Services = s.services
	}
	in.SourceIDs = s.sources
	got, err := startNamedSession(ctx, client, in, s.name)
	if err != nil {
		return sessionstore.Session{}, ownerFail(err)
	}
	expires, err := s.sessionEnd(got.ExpiresAt)
	if err != nil {
		return sessionstore.Session{}, err
	}
	// A session this call started and cannot use is ended here: left
	// alone it would stay live on the vault, with a token nobody holds.
	if err := checkServedGateway(localGatewayAddress(got.Gateway.Address, s.gateway, s.api)); err != nil {
		_ = client.EndSession(ctx, got.ID)
		return sessionstore.Session{}, err
	}
	pem, err := f.fetchCA(ctx, sessionapi.New(s.api))
	if err != nil {
		_ = client.EndSession(ctx, got.ID)
		return sessionstore.Session{}, fmt.Errorf("could not get the gateway's certificate: %w", err)
	}
	sess := sessionstore.Session{
		SessionID: got.ID, VaultID: s.vaultID, VaultName: s.vaultName, Token: got.Token,
		ExpiresAt: expires, Gateway: sessionstore.Gateway(got.Gateway), CAPEM: string(pem),
		ServicesSyncedAt: time.Now(),
		SeenServices:     mapRows(got.Services, func(sv api.SessionService) string { return sv.ID }),
	}
	if err := sess.Check(); err != nil {
		return sessionstore.Session{}, err
	}
	return sess, nil
}

// followVault gives the shared session sess the services its vault gained
// since the session started: a session lists the services its vault had
// then, so one a person connects later would not be used. Only a session
// the commands of a sign-in share is followed, which is always for all of
// its vault's services. A run's own session, one for chosen services and
// one handed over as a token stay as they are. It is checked at most
// every followVaultEvery, unless always is set. Nothing here fails the
// command, and a check that failed counts as one: the next is due after
// followVaultEvery like any other, so a server that refuses the reads is
// not asked by every command. The whole check ends after
// followVaultTimeout, done or not, its wait for the stored sessions
// included: another command holds them while it starts a session.
//
// Gained is not the same as lacking: a service a person took out of the
// session is in the vault and not in the session too, and must stay out.
// So the stored session remembers the vault's services it was checked
// against (SeenServices), and only one that is not among them is given.
// Commands that check at once take turns, each on what the one before
// stored: one that works from an older list would give the session a
// service again that a person took out since.
func (s *sessionSource) followVault(ctx context.Context, sess sessionstore.Session, always bool) {
	due := func(checked time.Time) bool { return always || time.Since(checked) >= followVaultEvery }
	if s.store == nil || s.services != nil || !due(sess.ServicesSyncedAt) {
		return
	}
	client := api.New(s.api, s.key)
	ctx, cancel := context.WithTimeout(ctx, followVaultTimeout)
	defer cancel()
	_ = s.store.Follow(ctx, sess.Key, sess.Token, func(stored sessionstore.Session) (time.Time, []string) {
		if !due(stored.ServicesSyncedAt) {
			// A command that ran with this one has checked.
			return time.Time{}, nil
		}
		at := time.Now()
		return at, giveGained(ctx, client, stored)
	})
}

// giveGained gives sess the services of its vault it has not seen, and
// returns the ones it has seen now: nil when the vault could not be read.
// A service the server refuses is one a session cannot have, and counts as
// seen. One whose add got no answer does not: the next check tries again.
// The adds go out together, followVaultAdds at a time, so one the server
// is slow to answer does not use up the time of the others.
func giveGained(ctx context.Context, client *api.Client, sess sessionstore.Session) []string {
	vault, err := client.Services(ctx, sess.VaultID)
	if err != nil {
		return nil
	}
	seen := sess.SeenServices
	if len(seen) == 0 {
		has, err := client.Session(ctx, sess.SessionID)
		if err != nil {
			return nil
		}
		seen = seenAtStart(has, vault)
	}
	known := make([]bool, len(vault))
	var adds sync.WaitGroup
	free := make(chan struct{}, followVaultAdds)
	for i, sv := range vault {
		if known[i] = slices.Contains(seen, sv.ID); known[i] {
			continue
		}
		adds.Go(func() {
			free <- struct{}{}
			defer func() { <-free }()
			known[i] = answered(client.AddSessionService(ctx, sess.SessionID, sv.ID))
		})
	}
	adds.Wait()
	now := make([]string, 0, len(vault))
	for i, sv := range vault {
		if known[i] {
			now = append(now, sv.ID)
		}
	}
	return now
}

// seenAtStart is what a session with nothing remembered has seen of its
// vault: the services it holds, and the ones that are older than it. It
// was started with all its vault had, so an older one it lacks was taken
// out of it. A session started by an older onecli is read this way, and
// one whose start listed no services.
func seenAtStart(sess api.AgentSession, vault []api.Service) []string {
	seen := mapRows(sess.Services, func(sv api.SessionService) string { return sv.ID })
	started, err := time.Parse(time.RFC3339, sess.CreatedAt)
	if err != nil {
		return seen
	}
	for _, sv := range vault {
		if made, err := time.Parse(time.RFC3339, sv.CreatedAt); err == nil && !made.After(started) {
			seen = append(seen, sv.ID)
		}
	}
	return seen
}

// answered reports whether the server answered a call for good: it did
// what was asked, or refused it. No answer, a 429 and a 5xx are not that.
func answered(err error) bool {
	e, ok := errors.AsType[*api.APIError](err)
	return err == nil || (ok && e.StatusCode < http.StatusInternalServerError && e.StatusCode != http.StatusTooManyRequests)
}

// followStoredVaults is followVault, now, for every session the commands
// of this sign-in share. It starts none.
func (f *Factory) followStoredVaults(ctx context.Context) {
	key, err := f.starterKey()
	if err != nil {
		return
	}
	dir, err := config.CredentialsDir()
	if err != nil {
		return
	}
	store := sessionstore.NewStore(dir)
	apiHost, tokenID := f.APIHost(), sessionstore.TokenID(key)
	for _, sess := range store.All() {
		if sess.TokenID == tokenID && sameAPI(sess.API, apiHost) {
			(&sessionSource{f: f, key: key, api: sess.API, store: store}).followVault(ctx, sess, true)
		}
	}
}

// issueNameTaken is the detail of the 409 a server from before session
// names were labels gives when a live session on the vault has the name
// asked for. A current server takes a repeated name.
const issueNameTaken = "name_taken"

// machineName is this machine's name as a session's: its hostname, or ""
// when it has none a session may be named.
func machineName() string {
	host, _ := os.Hostname()
	if host == "" || checkSessionName(host) != nil {
		return ""
	}
	return host
}

// runSessionName names the session of one `onecli run`: the command and
// the machine, "claude · my-laptop", as a person reads it in the list.
func runSessionName(command string) string {
	name := filepath.Base(command)
	if host := machineName(); host != "" {
		name += " · " + host
	}
	if checkSessionName(name) != nil {
		return ""
	}
	return name
}

// sessionNames are the names a session the CLI names is tried with, in
// order: name, then "name 2" to "name 9". A current server takes a
// repeated name, so its first try passes. A server from before that
// change refuses a second live session with one name on a vault, with
// name_taken, and one machine holds several: two terminals with the same
// agent, two homes. "" gives one try with no name: the server picks.
func sessionNames(name string) []string {
	if name == "" {
		return []string{""}
	}
	names := []string{name}
	for n := 2; n <= 9; n++ {
		next := name + " " + strconv.Itoa(n)
		if checkSessionName(next) != nil {
			break
		}
		names = append(names, next)
	}
	return names
}

// startNamedSession starts a session with the first of name's
// sessionNames that the server takes. Only a server from before session
// names were labels refuses one. When all are refused the server's own
// answer comes back.
func startNamedSession(ctx context.Context, client *api.Client, in api.NewSession, name string) (api.StartedSession, error) {
	var got api.StartedSession
	var err error
	for _, in.Name = range sessionNames(name) {
		if got, err = client.StartSession(ctx, in); !nameTaken(err) {
			break
		}
	}
	return got, err
}

// nameTaken reports whether err is a server from before session names
// were labels refusing a session's name because a live session on the
// vault has it.
func nameTaken(err error) bool {
	e, ok := errors.AsType[*api.APIError](err)
	return ok && e.StatusCode == http.StatusConflict && e.HasIssue(issueNameTaken)
}

// namedSessionFail is ownerFail for a session a person named: a name an
// older server refuses as taken says what to do about it.
func namedSessionFail(err error) error {
	if nameTaken(err) {
		return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict, msg: err.Error(),
			action: "end the session that has the name ('onecli sessions end <session>'), or pick another name"}
	}
	return ownerFail(err)
}

// sessionEnd reads the end the server gave a sign-in's session, which
// must be far enough to use. A session an API key started never outlasts
// that key, so its end too near means the key itself is about to expire.
// An auth key's or a device key's end never moves its sessions' end.
func (s *sessionSource) sessionEnd(expiresAt *string) (time.Time, error) {
	if expiresAt == nil {
		return time.Time{}, errors.New("the server's answer had no end date for the session")
	}
	t, err := time.Parse(time.RFC3339, *expiresAt)
	if err != nil {
		return time.Time{}, errors.New("the server's answer had an end date that is not an ISO 8601 time")
	}
	if time.Until(t) >= sessionstore.MinRemaining {
		return t, nil
	}
	if validate.APIKey(s.key) != nil {
		return time.Time{}, errors.New("the server gave the agent session an end too near to use")
	}
	return time.Time{}, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
		msg: "your API key expires in a few minutes, so it cannot start an agent session", action: deadKeyAction(s.keyVar)}
}

// end ends the session held, for a source that owns it. It is how a run's
// session ends when its agent exits.
func (s *sessionSource) end(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur.SessionID == "" {
		return
	}
	_ = api.New(s.api, s.key).EndSession(ctx, s.cur.SessionID)
	s.cur, s.stopped = sessionstore.Session{}, true
}

// keepAlive moves the session's end forward while the forwarder runs.
func (s *sessionSource) keepAlive() {
	for {
		time.Sleep(keepAliveEvery)
		if s.isStopped() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		_, _ = s.Session(ctx)
		cancel()
	}
}

// sessionEnder is a key that ends shared sessions, with the API it is
// good at: the only one it is ever sent to.
type sessionEnder struct{ key, api string }

// sessionEnders are the keys that end the sessions the commands of the
// sign-in in share, by the id each session is filed under: that of the
// key that started it. apiHost is the API the sign-in's keys are good at.
func sessionEnders(in auth.SignIn, apiHost string) map[string]sessionEnder {
	enders := map[string]sessionEnder{}
	for _, key := range []string{in.APIKey, in.AuthKey, in.DeviceKey} {
		if id := sessionstore.TokenID(key); id != "" {
			enders[id] = sessionEnder{key: key, api: apiHost}
		}
	}
	return enders
}

// sharedSessions are the stored sessions enders can end, and the ids of
// the ones it must not: a session filed under a key's id at another API
// than the one that key is good at. The key is never sent there, whatever
// the sessions file says.
func sharedSessions(store *sessionstore.Store, enders map[string]sessionEnder) (toEnd []sessionstore.Session, elsewhere []string) {
	for _, sess := range store.All() {
		ender, ok := enders[sess.TokenID]
		switch {
		case !ok || sess.API == "":
		case sameAPI(sess.API, ender.api):
			toEnd = append(toEnd, sess)
		default:
			elsewhere = append(elsewhere, sess.SessionID)
		}
	}
	return toEnd, elsewhere
}

// endStoredSessions ends every session a sign-in's commands share, each
// with the key enders gives for it (see sessionEnders), and forgets them
// all. It is what `onecli logout` does before the keys go. A session that
// cannot be ended runs out within the hour: its id is returned, so the
// caller never says it ended.
func (f *Factory) endStoredSessions(ctx context.Context, enders map[string]sessionEnder) (notEnded []string) {
	dir, err := config.CredentialsDir()
	if err != nil {
		return nil
	}
	store := sessionstore.NewStore(dir)
	toEnd, notEnded := sharedSessions(store, enders)
	for _, sess := range toEnd {
		// Each is ended with the key that started it, or one of the same
		// identity. One that is gone already has ended. A key the server
		// refuses (revoked with its machine, say) cannot end it: the
		// session's own token is asked then.
		ender := enders[sess.TokenID]
		err := api.New(ender.api, ender.key).EndSession(ctx, sess.SessionID)
		switch {
		case err == nil, api.IsStatus(err, http.StatusNotFound):
		case (api.IsStatus(err, http.StatusUnauthorized) || api.IsStatus(err, http.StatusForbidden)) &&
			endsItself(ctx, ender.api, sess.Token):
		default:
			notEnded = append(notEnded, sess.SessionID)
		}
	}
	_ = store.Clear()
	return notEnded
}

// endsItself ends a session with its own token at apiHost, the API that
// made it, and reports whether the session is over: ended now, or over
// already as the server says (see endSession). Any other answer, a paused
// session's say, is not an end. A token not shaped like one is sent
// nowhere.
func endsItself(ctx context.Context, apiHost, token string) bool {
	if !sessionenv.ValidToken(token) {
		return false
	}
	got, err := endSession(ctx, sessionapi.New(apiHost), token)
	return err == nil && got.ended
}

// openSession resolves the vault the person means and returns its session
// source with a current session: from the cache when one is fresh (no
// network call), else extended or started. It says on stderr which vault
// is used. The session then takes on what its vault gained (followVault):
// at most every followVaultEvery, or now with followNow.
func (f *Factory) openSession(ctx context.Context, vaultFlag string, followNow bool) (*sessionSource, sessionstore.Session, error) {
	src, err := f.sessionSourceFor(ctx, vaultFlag)
	if err != nil {
		return nil, sessionstore.Session{}, err
	}
	sess, err := src.Session(ctx)
	if err != nil {
		return nil, sessionstore.Session{}, err
	}
	f.Printer().Stderr(usingVault(sess.VaultName, src.folder))
	src.followVault(ctx, sess, followNow)
	return src, sess, nil
}

// sessionSourceFor is the session source for the vault the person means:
// the one they named (see namedVault), else the only one the key that
// starts the session can use. With several, a person at a terminal picks
// one for this run.
func (f *Factory) sessionSourceFor(ctx context.Context, vaultFlag string) (*sessionSource, error) {
	key, err := f.starterKey()
	if err != nil {
		return nil, err
	}
	ref, folder, err := f.namedVault(vaultFlag)
	if err != nil {
		return nil, err
	}
	client := api.New(f.APIHost(), key)
	if ref != "" {
		src, err := f.newSessionSource(key, ref)
		if err != nil {
			return nil, err
		}
		src.folder = folder
		src.resolve = func(ctx context.Context) (api.Vault, error) { return resolveVault(ctx, client, ref) }
		return src, nil
	}
	src, err := f.newSessionSource(key, sessionstore.Implicit)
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
	src.vaultID, src.vaultName = v.ID, v.Name
	return src, nil
}
