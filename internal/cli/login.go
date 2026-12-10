package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// loginResult is what a sign-in prints.
type loginResult struct {
	Status string `json:"status"`
	Email  string `json:"email,omitempty"`
	Name   string `json:"name,omitempty"`
	// Identity is the identity this computer starts agent sessions as.
	Identity *identityRefOut `json:"identity,omitempty"`
	// Manages says an API key was stored: this computer can manage, not
	// only start agent sessions.
	Manages bool `json:"manages"`
	// ExpiresAt is the end of the API key, when one was stored.
	ExpiresAt string `json:"expires_at,omitempty"`
	// AuthKeyExpiresAt is the end of the auth key, when one was stored.
	AuthKeyExpiresAt string `json:"auth_key_expires_at,omitempty"`
	// PreviousKeyRevoked says the keys this computer held before that
	// onecli login made were revoked (see retireKeys).
	PreviousKeyRevoked bool `json:"previous_key_revoked,omitempty"`
	// Paused says this computer's identity is paused: its auth key starts
	// nothing until the identity is turned on.
	Paused bool `json:"paused,omitempty"`
}

// identityRefOut names an identity.
type identityRefOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

var loginView = output.Message(func(r loginResult, st output.Style) string {
	var text string
	switch {
	case r.Email == "" && r.Identity != nil:
		text = st.Success("Signed in as the identity "+r.Identity.Name) + "\n"
	case r.Email == "":
		text = st.Success("Signed in") + "\n"
	case r.Name != "":
		text = st.Success("Signed in as "+r.Name+" ("+r.Email+")") + "\n"
	default:
		text = st.Success("Signed in as "+r.Email) + "\n"
	}
	if r.Identity != nil && r.Email != "" {
		text += st.Dim("This computer starts agent sessions as the identity "+r.Identity.Name+".") + "\n"
	}
	switch {
	case r.Identity == nil:
		text += st.Dim("It holds an API key and no auth key: 'onecli login' with your browser gives it an identity.") + "\n"
	case !r.Manages:
		text += st.Dim("It holds no API key: it starts agent sessions and manages nothing.") + "\n"
	}
	if r.ExpiresAt != "" {
		text += st.Dim("Its API key expires "+r.ExpiresAt+".") + "\n"
	}
	if r.AuthKeyExpiresAt != "" {
		text += st.Dim("Its auth key expires "+r.AuthKeyExpiresAt+".") + "\n"
	}
	if r.PreviousKeyRevoked {
		text += st.Dim("The keys onecli login stored here before are revoked.") + "\n"
	}
	if r.Paused {
		text += st.Yellow("This computer's identity is paused: it starts no agent session until it is turned on "+
			"(Turn on in the dashboard, Settings > API keys, under Your computers).") + "\n"
	}
	return text
})

// loginTimeout is how long a browser sign-in is waited for by default.
const loginTimeout = 5 * time.Minute

// loginOptions are `onecli login`.
type loginOptions struct {
	f *Factory

	// APIKey and AuthKey are "-" to store a key read from standard input.
	APIKey, AuthKey       string
	apiKeySet, authKeySet bool
	NoOpen                bool
	Timeout               time.Duration
	DryRun                bool
	// Kind is which agent signs in, from --kind or guessed (claude, ...).
	Kind string
	// UseOnly asks for no API key: the computer keeps its auth key alone.
	UseOnly bool
}

func newLoginCmd(f *Factory) *cobra.Command {
	o := &loginOptions{f: f}
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign this computer in with your browser",
		Long: `Sign this computer in. It shows a code, then opens the dashboard in your
browser a few seconds later: check that the page shows the same code. Once
you confirm there, the server makes this computer an identity of yours and
hands over two keys, once:

  an auth key   starts agent sessions, as this computer ('onecli run')
  an API key    manages your vaults, services, agent sessions and keys

They are stored in ~/.onecli/credentials (auth-key and api-key, mode 0600),
with the identity's id (identity). ONECLI_AUTH_KEY or ONECLI_API_KEY, when
set, is the whole sign-in of a run: nothing stored is used with it.

With --use-only, no API key is made: this computer starts agent sessions
and manages nothing.

The API you sign in at is stored beside the keys (api-host), and they are
sent only there. A later command with no API named goes to that API. With
another API named, in ONECLI_API_HOST or the config file, the stored keys
are not sent: sign in there.

With --auth-key -, it stores an auth key you already have instead (one made
for a vault's identity, for a server or a CI runner), read from standard
input. With --api-key -, an API key, and no identity: that computer starts
agent sessions as you, by hand. A key is never an argument: ps and your
shell history would show it.

The browser sign-in says which agent signs in (--kind, else guessed from
the environment), so the dashboard can name the API key: "Dana's Claude".
It names this computer by its hostname.

Signing in again keeps this computer's identity and replaces its auth key.
It ends the agent sessions your sign-in's commands shared on this machine,
and revokes the keys stored before if onecli login made them. A key made
in the dashboard is left as it is.`,
		Example: `  onecli login
  onecli login --use-only
  onecli login --no-open
  onecli login --no-open --kind codex
  printf '%s' "$AUTH_KEY" | onecli login --auth-key -
  printf '%s' "$API_KEY" | onecli login --api-key -`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.apiKeySet, o.authKeySet = cmd.Flags().Changed("api-key"), cmd.Flags().Changed("auth-key")
			return o.run(cmd.Context())
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.AuthKey, "auth-key", "", "Store an auth key you already have: give -, and the key on standard input")
	fl.StringVar(&o.APIKey, "api-key", "", "Store an API key you already have: give -, and the key on standard input")
	fl.BoolVar(&o.NoOpen, "no-open", false, "Print the sign-in link without opening a browser")
	fl.DurationVar(&o.Timeout, "timeout", loginTimeout, "How long to wait for the browser sign-in")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would happen, without signing in")
	fl.BoolVar(&o.UseOnly, "use-only", false, "Keep no API key: this computer only starts agent sessions")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent signs in: claude, codex, cursor, hermes, opencode, openclaw (unset: guessed)")
	return cmd
}

// pastedKey is a key the person already has, to store in place of a
// browser sign-in.
type pastedKey struct {
	// flag is the flag that asked for it, and words what it reads as.
	flag, words string
	// given is the flag's value: "-" reads the key from standard input.
	given string
	check func(string) error
	// signIn is the sign-in that holds the key alone.
	signIn func(key string) auth.SignIn
}

// pasted is the key --api-key or --auth-key asks to store, nil for a
// browser sign-in.
func (o *loginOptions) pasted() (*pastedKey, error) {
	switch {
	case o.apiKeySet && o.authKeySet:
		return nil, validationErr("--api-key and --auth-key cannot be used together: store one key at a time")
	case o.authKeySet:
		return &pastedKey{flag: "--auth-key", words: "auth key", given: o.AuthKey, check: validate.AuthKey,
			signIn: func(key string) auth.SignIn { return auth.SignIn{AuthKey: key} }}, nil
	case o.apiKeySet:
		return &pastedKey{flag: "--api-key", words: "API key", given: o.APIKey, check: validate.APIKey,
			signIn: func(key string) auth.SignIn { return auth.SignIn{APIKey: key} }}, nil
	}
	return nil, nil
}

// read takes the key from standard input and checks its shape. It is
// never taken from the command line, and never repeated in an error.
func (p *pastedKey) read(f *Factory, o *loginOptions) (auth.SignIn, error) {
	for _, other := range []struct {
		flag string
		set  bool
	}{{"--no-open", o.NoOpen}, {"--kind", o.Kind != ""}, {"--use-only", o.UseOnly}} {
		if other.set {
			return auth.SignIn{}, validationErr(other.flag + " cannot be used with " + p.flag + ": it is for a browser sign-in")
		}
	}
	if p.given != "-" {
		return auth.SignIn{}, validationErr("a key is never taken on the command line, where ps and your shell history show it: " +
			"use " + p.flag + " - (reads standard input)")
	}
	key, err := f.readKey(p.words)
	if err != nil {
		return auth.SignIn{}, err
	}
	if p.check(key) != nil {
		return auth.SignIn{}, validationErr("invalid " + p.words + ": an API key starts with oc_key_, and an auth key with oc_auth_")
	}
	return p.signIn(key), nil
}

func (o *loginOptions) run(ctx context.Context) error {
	f := o.f
	paste, err := o.pasted()
	if err != nil {
		return err
	}
	var in auth.SignIn
	if paste != nil {
		if in, err = paste.read(f, o); err != nil {
			return err
		}
	} else if o.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	host := f.APIHost()
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	// Before the wait for the browser: a folder that cannot be found is
	// said now, not after the server made keys nobody can store.
	store, err := auth.Default()
	if err != nil {
		return err
	}
	start := api.CLIAuthStart{UseOnly: o.UseOnly}
	if paste == nil {
		start.Kind, start.ComputerName, start.IdentityID = f.agentKind(o.Kind), machineName(), storedIdentityAt(store, host)
	}
	if o.DryRun {
		detail := map[string]any{"browser": paste == nil, "api": host}
		if paste == nil {
			detail["request"] = map[string]any{"method": "POST", "path": "/v1/auth/cli/session", "body": start}
		}
		return f.Printer().DryRun("Would sign in and store the verified keys", detail)
	}
	var res loginResult
	if paste != nil {
		res, err = f.storeVerified(ctx, signIn{store: store, host: host, keys: in}, loginResult{})
	} else {
		res, err = f.loginWithBrowser(ctx, store, host, !o.NoOpen, o.Timeout, start)
	}
	if err != nil {
		return err
	}
	return f.Printer().Print(res, loginView)
}

// storedIdentityAt is the id of the identity this computer signed in as
// at the API host, or "". A new sign-in there sends it, so the computer
// stays one identity. It is a hint, never a credential: the server keeps
// the identity only for the person it belongs to.
func storedIdentityAt(store *auth.Store, host string) string {
	if in, storedHost, err := store.Read(); err == nil && sameAPI(storedHost, host) {
		return in.IdentityID
	}
	return ""
}

// signIn is a sign-in about to be stored: its keys, checked for shape,
// the API host they are good at, and the store they go to.
type signIn struct {
	store *auth.Store
	host  string
	keys  auth.SignIn
	// browser says an approval in the browser made the keys just now, for
	// this computer alone. Keys a person pasted were made before, and may
	// be in use somewhere else.
	browser bool
}

// loginWithBrowser runs the browser sign-in and stores the keys it gets.
// What was asked for is what is stored, or nothing: an answer with no
// identity (a server from before identities), a use-only sign-in that
// comes with an API key, or a plain one with none, is refused and its
// keys are revoked.
func (f *Factory) loginWithBrowser(ctx context.Context, store *auth.Store, host string, open bool, timeout time.Duration, start api.CLIAuthStart) (loginResult, error) {
	b := &browserLogin{
		start:    start,
		client:   api.New(host, ""),
		notify:   f.Printer().Stderr,
		interval: 2 * time.Second,
		timeout:  timeout,
		sleep:    f.Sleep,
	}
	if open {
		b.open = f.OpenBrowser
		if f.personWatches() {
			b.live = overwriteLine(f.Streams.Err)
		}
	}
	p, err := b.run(ctx)
	if err != nil {
		return loginResult{}, err
	}
	in := auth.SignIn{AuthKey: p.AuthKey}
	if p.Identity != nil {
		in.IdentityID = p.Identity.ID
	}
	if p.APIKey != nil {
		in.APIKey = *p.APIKey
	}
	if p.AuthKey == "" || p.Identity == nil || p.Identity.ID == "" {
		return loginResult{}, f.refuseSignIn(ctx, host, in, "the server gave this computer no identity: it is older than this onecli",
			"update the OneCLI server, then sign in again")
	}
	res := loginResult{Identity: &identityRefOut{ID: p.Identity.ID, Name: p.Identity.Name}, AuthKeyExpiresAt: p.AuthKeyExpiresAt}
	if p.APIKeyExpiresAt != nil {
		res.ExpiresAt = *p.APIKeyExpiresAt
	}
	switch {
	case start.UseOnly && in.APIKey != "":
		return loginResult{}, f.refuseSignIn(ctx, host, in, "the server also gave an API key, which --use-only asks not to have",
			"sign in again; without --use-only for a computer that manages too")
	case !start.UseOnly && in.APIKey == "":
		return loginResult{}, f.refuseSignIn(ctx, host, in, "the server gave no API key", "sign in again; with --use-only for a computer that only starts agent sessions")
	}
	return f.storeVerified(ctx, signIn{store: store, host: host, keys: in, browser: true}, res)
}

// rejectedKeyAction is the next step when the API does not know a pasted
// key: by its kind.
func rejectedKeyAction(in auth.SignIn) string {
	if in.APIKey == "" {
		return makeAuthKeyAction
	}
	return makeKeyAction
}

// storeVerified checks the keys of the sign-in against its API, then
// stores them, and fills res with who they are. The agent sessions the
// commands of the sign-in it replaces shared are ended, and the keys of
// that sign-in are turned off when onecli login made them (retireKeys).
func (f *Factory) storeVerified(ctx context.Context, s signIn, res loginResult) (loginResult, error) {
	host, in := s.host, s.keys
	err := f.identify(ctx, host, in, &res)
	switch {
	case err == nil:
	case s.browser && identityPaused(err):
		// A computer that was paused stays paused when it signs in again,
		// and its new auth key reads nothing until it is turned on. The
		// approval named the identity: the keys are good, and stored.
		res.Paused = true
	case s.browser:
		return loginResult{}, f.checkFailed(ctx, s, err)
	case api.IsStatus(err, http.StatusUnauthorized):
		// ERROR, not AUTH_REQUIRED: signing in again would not help.
		return loginResult{}, &cliError{code: exitcode.CodeError, exit: exitcode.Error,
			msg: "invalid key: the server rejected this key", action: rejectedKeyAction(in)}
	default:
		return loginResult{}, keyCheckFail(err)
	}
	if res.Identity != nil {
		in.IdentityID = res.Identity.ID
	}
	// The sign-in this one replaces, and the API it was made at: it is
	// ended and revoked there, never at the API of the new sign-in. None
	// stored, or a file that cannot be read: nothing to retire. Read and
	// replaced in one step: of two sign-ins that finish at once, the
	// later is handed the earlier and turns its keys off.
	old, oldHost, err := s.store.Replace(in, host)
	if err != nil {
		s.keys = in
		return loginResult{}, f.signInNotStored(ctx, s, old, oldHost, err)
	}
	res.Status, res.Manages = "ok", in.APIKey != ""
	// The computer stayed the identity it was: the approval revoked that
	// identity's earlier auth keys itself, and its sessions are the new
	// key's to end. Only an approval does that. A pasted auth key of the
	// identity stored before revoked nothing: the key before is another
	// live key of that identity.
	kept := s.browser && old.AuthKey != "" && old.IdentityID != "" && old.IdentityID == in.IdentityID && sameAPI(oldHost, host)
	enders := sessionEnders(old, oldHost)
	if kept {
		enders[sessionstore.TokenID(old.AuthKey)] = sessionEnder{key: in.AuthKey, api: host}
	}
	f.endStoredSessions(ctx, enders)
	replaced := auth.SignIn{}
	if old.APIKey != in.APIKey {
		replaced.APIKey = old.APIKey
	}
	if old.AuthKey != in.AuthKey && !kept {
		replaced.AuthKey = old.AuthKey
	}
	switch {
	case replaced.Empty():
	case oldHost == "":
		f.Printer().Warn(storedWithNoAPI(replaced))
	default:
		revoked, _ := f.retireKeys(ctx, oldHost, replaced)
		res.PreviousKeyRevoked = revoked > 0
	}
	res.PreviousKeyRevoked = res.PreviousKeyRevoked || (kept && old.AuthKey != in.AuthKey)
	return res, nil
}

// storedWithNoAPI says that the keys of in were stored by an older
// onecli, which recorded no API beside them, so they were sent nowhere
// and are still on.
func storedWithNoAPI(in auth.SignIn) string {
	return "what this computer held before was stored by an older onecli, which did not record its API, so it was not revoked. " +
		"To turn it off, " + turnOffInDashboard(keyNames(in)) + "."
}

// signInNotStored is the end of a sign-in whose keys were good and could
// not be written (cause). The sign-in before may be gone from the files
// by then, so nothing would ever turn its keys off: they are retired
// here. Keys an approval just made for this computer are held by nobody,
// and are revoked too. A pasted key is the person's own, and is left.
func (f *Factory) signInNotStored(ctx context.Context, s signIn, old auth.SignIn, oldHost string, cause error) error {
	var left []string
	switch {
	case old.Empty():
	case oldHost == "":
		left = keyNames(old)
	default:
		_, left = f.retireKeys(ctx, oldHost, old)
	}
	if s.browser {
		_, notRevoked := f.revokeKeys(ctx, s.host, s.keys, func(error) bool { return false })
		left = append(left, notRevoked...)
	}
	e := &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: cause,
		msg:    "the sign-in could not be stored (" + cause.Error() + "), so this computer is signed out",
		action: "make the credentials folder (~/.onecli/credentials) writable by you, then run 'onecli login' again"}
	if len(left) > 0 {
		slices.Sort(left)
		left = slices.Compact(left)
		e.action += ". OneCLI did not confirm that every key is off (" + strings.Join(left, ", ") + "): " + turnOffInDashboard(left)
	}
	return e
}

// keyCheckFail is the error of a key check the API refused or never
// answered: a refusal in the API's words and with its next step (the key
// of a paused identity says how to turn it on).
func keyCheckFail(err error) *cliError {
	if e, ok := errors.AsType[*api.APIError](err); ok {
		ce, _ := errors.AsType[*cliError](apiFail(e))
		ce.msg = "could not check the key: " + ce.msg
		return ce
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: err,
		msg: "could not check the key: " + err.Error(), action: "run 'onecli login' again"}
}

// checkFailed is the end of a browser sign-in whose new keys could not be
// checked. They were made just now for this computer and nobody holds
// them, so they are revoked and nothing is stored. The sign-in stored
// before stays, but when the approval kept this computer's identity it
// revoked that identity's earlier auth keys: the stored one is then off,
// and the answer says so.
func (f *Factory) checkFailed(ctx context.Context, s signIn, err error) error {
	ce := keyCheckFail(err)
	if _, notRevoked := f.revokeKeys(ctx, s.host, s.keys, func(error) bool { return false }); len(notRevoked) > 0 {
		ce.msg += ", so nothing was saved"
		ce.action = "the new keys could not be revoked: " + turnOffInDashboard(notRevoked) + ". Then run 'onecli login' again"
	} else {
		ce.msg += ", so nothing was saved and the new keys were revoked"
	}
	if stored, storedHost, rerr := s.store.Read(); rerr == nil && stored.AuthKey != "" &&
		stored.IdentityID == s.keys.IdentityID && sameAPI(storedHost, s.host) {
		ce.msg += ". This computer's stored auth key was replaced by the approval and no longer works"
	}
	return ce
}

// identify checks the keys of in with one call and fills res with who
// they are: the person of an API key, else the identity of an auth key.
// An auth key that came with an API key was made by the same approval,
// which named its identity.
func (f *Factory) identify(ctx context.Context, host string, in auth.SignIn, res *loginResult) error {
	if in.APIKey != "" {
		me, err := api.New(host, in.APIKey).WhoAmI(ctx)
		if err != nil {
			return err
		}
		res.Email = me.User.Email
		if me.User.Name != nil {
			res.Name = *me.User.Name
		}
		return nil
	}
	self, err := api.New(host, in.AuthKey).Self(ctx)
	if err != nil {
		return err
	}
	res.Identity = &identityRefOut{ID: self.Identity.ID, Name: self.Identity.Name}
	res.AuthKeyExpiresAt = self.AuthKey.ExpiresAt
	if owner := self.Identity.Owner; owner != nil {
		res.Email = owner.Email
		if owner.Name != nil {
			res.Name = *owner.Name
		}
	}
	return nil
}

// refuseSignIn is the end of a browser sign-in that gave other keys than
// the ones asked for: they are revoked and never stored.
func (f *Factory) refuseSignIn(ctx context.Context, host string, got auth.SignIn, why, action string) error {
	e := &cliError{code: exitcode.CodeError, exit: exitcode.Error,
		msg: why + ", so nothing was saved and what it gave was revoked", action: action}
	if _, notRevoked := f.revokeKeys(ctx, host, got, func(error) bool { return false }); len(notRevoked) > 0 {
		e.msg = why + ", so nothing was saved"
		e.action = "what it gave could not be revoked: " + turnOffInDashboard(notRevoked)
	}
	return e
}

// retireKeys turns off the keys of old, each with itself, at the API
// host that made them: the keys a new sign-in replaced on this computer,
// or the ones a sign-out leaves. The server turns a key off only when
// onecli login made it. Any other key may be in use somewhere else: the
// server refuses (409), and it is left as it is, like a key it no longer
// takes (401, 403). It reports how many keys it turned off, and which
// it could not for any other reason: those may still work, and each is a
// warning. The sign-in, or the sign-out, itself worked.
//
// One refusal is not left as it is: the key of a paused identity is
// refused (403) while it is paused, and works again when the identity is
// turned on. It was not turned off, and is reported.
func (f *Factory) retireKeys(ctx context.Context, host string, old auth.SignIn) (revoked int, notRevoked []string) {
	return f.revokeKeys(ctx, host, old, func(err error) bool {
		if identityPaused(err) {
			return false
		}
		return api.IsStatus(err, http.StatusConflict) || api.IsStatus(err, http.StatusUnauthorized) ||
			api.IsStatus(err, http.StatusForbidden)
	})
}

// The names of a sign-in's keys in an answer.
const (
	apiKeyName  = "api_key"
	authKeyName = "auth_key"
)

// keyNames names the keys in holds.
func keyNames(in auth.SignIn) []string {
	var names []string
	if in.APIKey != "" {
		names = append(names, apiKeyName)
	}
	if in.AuthKey != "" {
		names = append(names, authKeyName)
	}
	return names
}

// turnOffInDashboard says where a person turns off the named keys of a
// sign-in by hand, in the dashboard's own labels. An API key has a Revoke
// button. A computer's auth key has none: the computer is removed, and
// its key goes with it. An auth key stored by hand is a vault's
// identity's, revoked under the vault.
func turnOffInDashboard(names []string) string {
	var steps []string
	if slices.Contains(names, apiKeyName) {
		steps = append(steps, "revoke the API key in the dashboard (Settings > API keys)")
	}
	if slices.Contains(names, authKeyName) {
		steps = append(steps, "remove this computer in the dashboard (Settings > API keys, under Your computers), "+
			"or for an auth key of a vault's identity, revoke it under the vault's Identities")
	}
	return strings.Join(steps, ", and ")
}

// revokeKeys asks the API host to turn off each key of in, with that
// key. It reports how many it turned off, and the names of the ones it
// could not for a reason expected does not answer for: each of those is
// said as a warning too.
func (f *Factory) revokeKeys(ctx context.Context, host string, in auth.SignIn, expected func(error) bool) (revoked int, notRevoked []string) {
	for _, k := range []struct {
		key, name, words string
		revoke           func(*api.Client, context.Context) error
	}{
		{in.APIKey, apiKeyName, "the API key", (*api.Client).RevokeOwnKey},
		{in.AuthKey, authKeyName, "the auth key", (*api.Client).RevokeOwnAuthKey},
	} {
		if k.key == "" {
			continue
		}
		err := k.revoke(api.New(host, k.key), ctx)
		if err == nil {
			revoked++
			continue
		}
		if !expected(err) {
			notRevoked = append(notRevoked, k.name)
			f.Printer().Warn("could not revoke " + k.words + " this computer held (" + err.Error() +
				"). To turn it off, " + turnOffInDashboard([]string{k.name}) + ".")
		}
	}
	return revoked, notRevoked
}

// cliAuthClient is the part of the API client the browser sign-in uses.
type cliAuthClient interface {
	StartCLIAuth(ctx context.Context, in api.CLIAuthStart) (*api.CLIAuthSession, error)
	PollCLIAuth(ctx context.Context, code string) (*api.CLIAuthPoll, error)
}

// browserLogin is one browser sign-in: start a session, show or open its
// page, then poll until the person confirms it, it expires, or time runs
// out. It returns the answer that holds the keys, which the server hands
// out once.
type browserLogin struct {
	client   cliAuthClient
	open     func(url string) error // nil: only print the link
	notify   func(msg string)       // where the link and code are shown (stderr)
	live     func(line string)      // rewrites one line in place for a person watching; nil: notes only
	interval time.Duration
	timeout  time.Duration
	sleep    func(time.Duration)
	start    api.CLIAuthStart // what the sign-in asks for, and the labels it sends
}

// browserOpenDelay is how long the code stays on screen before the browser
// opens over it. For a person watching, it is counted down a second at a
// time.
const browserOpenDelay = 3 * time.Second

func (b *browserLogin) run(ctx context.Context) (*api.CLIAuthPoll, error) {
	s, err := b.client.StartCLIAuth(ctx, b.start)
	if err != nil {
		return nil, err
	}
	if err := validate.URL(s.AuthURL); err != nil {
		return nil, fmt.Errorf("the server sent a bad sign-in link: %w", err)
	}
	if s.Code == "" {
		return nil, errors.New("the server sent no sign-in code")
	}
	if err := b.show(ctx, s); err != nil {
		return nil, err
	}
	var waited time.Duration
	lost := false
	for {
		p, err := b.client.PollCLIAuth(ctx, s.Code)
		if _, answered := errors.AsType[*api.APIError](err); err != nil && (answered || ctx.Err() != nil) {
			return nil, err
		}
		switch {
		case err != nil:
			// No answer at all (the connection was lost, the machine
			// slept): the person may still be signing in. Keep waiting
			// until the wait's own end, as `onecli request` does.
			if !lost {
				b.notify("Lost the connection to OneCLI. Still waiting: trying again")
				lost = true
			}
		case p.Status == "ok":
			if err := checkHandedKeys(p); err != nil {
				return nil, err
			}
			return p, nil
		case p.Status == "expired":
			return nil, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "the sign-in link expired or was already used", action: "run 'onecli login' again"}
		case p.Status == "pending":
		default:
			return nil, fmt.Errorf("unexpected sign-in status %q", p.Status)
		}
		if waited >= b.timeout {
			return nil, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "timed out waiting for the browser sign-in", action: "run 'onecli login' again and confirm in the browser"}
		}
		b.sleep(b.interval)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		waited += b.interval
	}
}

// checkHandedKeys refuses an approved sign-in that hands over a key of
// the wrong shape. Which keys it must hand over is the caller's to say.
func checkHandedKeys(p *api.CLIAuthPoll) error {
	if p.AuthKey != "" {
		if err := validate.AuthKey(p.AuthKey); err != nil {
			return fmt.Errorf("the server sent a bad auth key: %w", err)
		}
	}
	if p.APIKey != nil {
		if err := validate.APIKey(*p.APIKey); err != nil {
			return fmt.Errorf("the server sent a bad API key: %w", err)
		}
	}
	return nil
}

// show puts the code in front of the person, then opens the sign-in page.
// The browser waits browserOpenDelay, so the person has read the code
// before the page covers the terminal. For a person watching (live), the
// wait is counted down on one line and the link follows once the browser
// was started; otherwise the whole note is printed first.
func (b *browserLogin) show(ctx context.Context, s *api.CLIAuthSession) error {
	switch {
	case b.open == nil:
		b.notify(signInNote(s.Code, s.AuthURL, false))
		return nil
	case b.live == nil:
		b.notify(signInNote(s.Code, s.AuthURL, true))
		b.sleep(browserOpenDelay)
		if err := ctx.Err(); err != nil {
			return err
		}
		if b.open(s.AuthURL) != nil {
			b.notify("No browser could be opened here. Open the sign-in link above.")
		}
		return nil
	}
	b.notify(codeNote(s.Code) + "\n")
	for left := int(browserOpenDelay / time.Second); left > 0; left-- {
		b.live(fmt.Sprintf("Opening your browser in %ds...", left))
		b.sleep(time.Second)
		if err := ctx.Err(); err != nil {
			b.live("")
			return err
		}
	}
	b.live("")
	label := "Browser opened. If it did not, use this link:"
	if b.open(s.AuthURL) != nil {
		label = "No browser could be opened here. Open this sign-in link:"
	}
	b.notify(label + "\n" + output.Clean(s.AuthURL))
	return nil
}

// overwriteLine returns a function that writes a line over the one it
// wrote before: back to the line's start, the new text, then spaces over
// what is left of the old text and back over them. Only carriage return,
// space and backspace, which every terminal understands: no escape
// sequence that TERM=dumb or the Windows console would print as text.
func overwriteLine(w io.Writer) func(line string) {
	shown := 0
	return func(line string) {
		width := utf8.RuneCountInString(line)
		pad := max(shown-width, 0)
		shown = width
		_, _ = fmt.Fprint(w, "\r"+line+strings.Repeat(" ", pad)+strings.Repeat("\b", pad))
	}
}

// signInNote is what the person reads while the sign-in waits for them.
// The link is last and alone on its line, to copy or to hand on whole.
// opens says a browser is about to be started on the link: otherwise the
// note says to open it.
func signInNote(code, link string, opens bool) string {
	lead, linkLabel := "Open the sign-in link below.", "Sign-in link:"
	if opens {
		lead, linkLabel = "Your browser opens in a moment.", "Browser did not open? Use this link:"
	}
	return fmt.Sprintf("%s %s\n\n%s\n%s", lead, codeNote(code), linkLabel, output.Clean(link))
}

// codeNote asks the person to match the code with the page. The code
// stands alone on its line, written as the approval page writes it: a page
// that shows another code belongs to someone else's terminal.
func codeNote(code string) string {
	return "Check that the page shows this code:\n\n    " + output.Clean(displayCode(code))
}

// displayCode is the short code as a person reads it: two groups of four
// with a dash between, the way the approval page writes it.
func displayCode(code string) string {
	short := shortCode(code)
	if len(short) == 8 {
		return short[:4] + "-" + short[4:]
	}
	return short
}

// shortCode is the part of the code shown to the person, to match with the
// page. The full code stays in the link.
func shortCode(code string) string {
	if len(code) <= 8 {
		return code
	}
	return code[:8]
}

// openBrowser opens url in the system browser. The URL was checked to be
// http(s) and is passed as one argument, never through a shell.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// readKey reads a key (words names its kind): without echo from a
// terminal, else one line of standard input, so nothing after it is taken
// from a pipe.
func (f *Factory) readKey(words string) (string, error) {
	if f.Streams.StdinIsTerminal() {
		key, err := f.Streams.ReadSecret(words + " (input is hidden): ")
		return strings.TrimSpace(key), err
	}
	return f.Streams.ReadLine()
}
