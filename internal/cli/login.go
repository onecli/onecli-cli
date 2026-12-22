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
	"github.com/onecli/onecli-cli/v3/internal/config"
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
	// Device is this device, after a browser sign-in.
	Device *refOut `json:"device,omitempty"`
	// Machine is the machine of a pasted auth key.
	Machine *refOut `json:"machine,omitempty"`
	// Manages says this device manages, not only starts agent sessions.
	Manages bool `json:"manages"`
	// ExpiresAt is the end of the key stored: the device key, or a
	// pasted auth key.
	ExpiresAt string `json:"expires_at,omitempty"`
	// PreviousKeyRevoked says the device key stored here before was
	// turned off: replaced by this sign-in, or its device signed out.
	PreviousKeyRevoked bool `json:"previous_key_revoked,omitempty"`
}

// refOut names a device or a machine.
type refOut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// loginNextSteps are what to try after any sign-in: each only starts
// agent sessions, so every kind of sign-in can run them.
const loginNextSteps = `
Next:
  onecli exec -- <command>                run one command through OneCLI
  onecli run -- claude                    start an agent through OneCLI
  onecli sessions create --services all   a session for a sandbox or a server,
                                          prints its token once
`

var loginView = output.Message(func(r loginResult, st output.Style) string {
	var text string
	switch {
	case r.Email == "" && r.Machine != nil:
		text = st.Success("Signed in as the machine "+r.Machine.Name) + "\n"
	case r.Email == "":
		text = st.Success("Signed in") + "\n"
	case r.Name != "":
		text = st.Success("Signed in as "+r.Name+" ("+r.Email+")") + "\n"
	default:
		text = st.Success("Signed in as "+r.Email) + "\n"
	}
	switch {
	case r.Device != nil && r.Manages:
		text += st.Dim("This device is "+r.Device.Name+": it manages and starts agent sessions.") + "\n"
	case r.Device != nil:
		text += st.Dim("This device is "+r.Device.Name+": it only starts agent sessions (--use-only).") + "\n"
	case r.Machine != nil:
		text += st.Dim("It starts agent sessions and manages nothing.") + "\n"
	}
	switch {
	case r.ExpiresAt != "" && r.Device != nil:
		text += st.Dim("Its device key expires "+r.ExpiresAt+".") + "\n"
	case r.ExpiresAt != "":
		text += st.Dim("Its auth key expires "+r.ExpiresAt+".") + "\n"
	case r.Machine != nil:
		text += st.Dim("Its auth key has no end: it stops by itself after 90 days unused.") + "\n"
	}
	if r.PreviousKeyRevoked {
		text += st.Dim("The device key stored here before is revoked.") + "\n"
	}
	return text + st.Dim(loginNextSteps)
})

// signInLinkLife is how long the server keeps a browser sign-in's link:
// a wait longer than that could only end in "expired".
const signInLinkLife = 5 * time.Minute

// loginTimeout is how long a browser sign-in is waited for by default:
// the link's whole life, also the longest wait --timeout takes.
const loginTimeout = signInLinkLife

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
	// UseOnly asks for a device key that only starts agent sessions.
	UseOnly bool
	// DeviceName names a new device, in place of this computer's hostname.
	DeviceName string
}

func newLoginCmd(f *Factory) *cobra.Command {
	o := &loginOptions{f: f}
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign this device in with your browser",
		Long: `Sign this device in. It shows a code, then opens the dashboard in your
browser a few seconds later: check that the page shows the same code. Once
you confirm there, the server makes this a device of yours and
hands over its device key, once. The device key manages your vaults,
services, agent sessions and keys, and starts agent sessions as this
device ('onecli run'). It lasts 90 days.

It is stored in ~/.onecli/credentials (device-key, mode 0600), with the
device's id (device). ONECLI_AUTH_KEY or ONECLI_API_KEY, when set, is the
whole sign-in of a run: nothing stored is used with it.

An app that signs in apart from your own sign-in on this computer names its
own folder in ONECLI_CREDENTIALS_DIR, on every command it runs. It is then
another device of yours: signing one out leaves the other signed in. The
settings in ~/.onecli/config.json stay shared, so it names its API too,
in ONECLI_API_HOST.

With --use-only, the device key only starts agent sessions: this device
manages nothing.

The API you sign in at is stored beside the key (api-host), and it is
sent only there. A later command with no API named goes to that API. With
another API named, in ONECLI_API_HOST or the config file, the stored key
is not sent: sign in there.

With --auth-key -, it stores an auth key you already have instead (one made
for a machine, for a server or a CI runner), read from standard
input. With --api-key -, an API key of yours. A key is never an argument:
ps and your shell history would show it.

The browser sign-in says which agent signs in (--kind, else guessed from
the environment), and names this device by its hostname, or by
--device-name. A device that signed in before keeps its name.

Signing in again keeps this device and replaces its device key. It ends
the agent sessions your sign-in's commands shared on this computer, and
signs out the device stored here before if it was another one. A key you
pasted is only removed, never revoked.`,
		Example: `  onecli login
  onecli login --use-only
  onecli login --no-open
  onecli login --no-open --kind codex
  onecli login --use-only --device-name "my-laptop · my-app"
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
	fl.DurationVar(&o.Timeout, "timeout", loginTimeout, "How long to wait for the browser sign-in, at most 5m: a sign-in link lasts 5 minutes")
	fl.BoolVar(&o.DryRun, "dry-run", false, "Show what would happen, without signing in")
	fl.BoolVar(&o.UseOnly, "use-only", false, "Ask for a device key that only starts agent sessions, and manages nothing")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent signs in: claude, codex, cursor, hermes, jcode, opencode, openclaw (unset: guessed)")
	fl.StringVar(&o.DeviceName, "device-name", "", "The `name` a new device gets, at most 64 characters (unset: this computer's hostname)")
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
	}{{"--no-open", o.NoOpen}, {"--kind", o.Kind != ""}, {"--use-only", o.UseOnly}, {"--device-name", o.DeviceName != ""}} {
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
		return auth.SignIn{}, validationErr("invalid " + p.words + ": an API key starts with oc_key_, and an auth key with oc_auth_. " +
			"A device key (oc_device_) is made only by 'onecli login' in the browser")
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
	switch {
	case paste != nil:
		if in, err = paste.read(f, o); err != nil {
			return err
		}
	case o.Timeout <= 0:
		return validationErr("--timeout must be positive")
	case o.Timeout > signInLinkLife:
		return validationErr("a sign-in link lasts 5 minutes: --timeout can be at most 5m")
	}
	host := f.APIHost()
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	// A device's name follows a session's rule: the server checks it the same way.
	if err := checkSessionName(o.DeviceName); err != nil {
		return validationErr("invalid --device-name: at most 64 characters, not only spaces, and no control character")
	}
	// Before the wait for the browser: a folder that cannot be found is
	// said now, not after the server made a key nobody can store.
	store, err := auth.Default()
	if err != nil {
		return err
	}
	start := api.CLIAuthStart{UseOnly: o.UseOnly}
	if paste == nil {
		start.Kind, start.DeviceName, start.DeviceID = f.agentKind(o.Kind), machineName(), storedDeviceAt(store, host)
		if o.DeviceName != "" {
			start.DeviceName = o.DeviceName
		}
	}
	if o.DryRun {
		detail := map[string]any{"browser": paste == nil, "api": host}
		if paste == nil {
			detail["request"] = map[string]any{"method": "POST", "path": "/v1/auth/cli/session", "body": start}
		}
		return f.Printer().DryRun("Would sign in and store the verified key", detail)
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

// storedDeviceAt is the id of the device this one signed in as at the API
// host, or "". A new sign-in there sends it, so this stays one device. It
// is a hint, never a credential: the server keeps the device only for the
// person it belongs to.
func storedDeviceAt(store *auth.Store, host string) string {
	if in, storedHost, err := store.Read(); err == nil && sameAPI(storedHost, host) {
		return in.DeviceID
	}
	return ""
}

// signIn is a sign-in about to be stored: its key, checked for shape,
// the API host it is good at, and the store it goes to.
type signIn struct {
	store *auth.Store
	host  string
	keys  auth.SignIn
	// browser says an approval in the browser made the device key just
	// now, for this device alone. A key a person pasted was made before,
	// and may be in use somewhere else.
	browser bool
}

// loginWithBrowser runs the browser sign-in and stores the device key it
// gets. An answer with no device is refused, and its key turned off.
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
	in := auth.SignIn{DeviceKey: p.DeviceKey}
	if p.Device == nil || p.Device.ID == "" {
		return loginResult{}, f.refuseSignIn(ctx, host, in, "the server named no device: it is older than this onecli",
			"update the OneCLI server, then sign in again")
	}
	in.DeviceID = p.Device.ID
	res := loginResult{Device: &refOut{ID: p.Device.ID, Name: p.Device.Name}, Manages: p.Manages, ExpiresAt: p.DeviceKeyExpiresAt}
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

// storeVerified checks the key of the sign-in against its API, then
// stores it, and fills res with who it is. The agent sessions the
// commands of the sign-in it replaces shared are ended, and that sign-in's
// device is signed out when it was another device (retireKeys).
func (f *Factory) storeVerified(ctx context.Context, s signIn, res loginResult) (loginResult, error) {
	host, in := s.host, s.keys
	err := f.identify(ctx, host, in, &res)
	switch {
	case err == nil:
	case s.browser:
		return loginResult{}, f.checkFailed(ctx, s, err)
	case api.IsStatus(err, http.StatusUnauthorized):
		// ERROR, not AUTH_REQUIRED: signing in again would not help.
		return loginResult{}, &cliError{code: exitcode.CodeError, exit: exitcode.Error,
			msg: "invalid key: the server rejected this key", action: rejectedKeyAction(in)}
	default:
		return loginResult{}, keyCheckFail(err)
	}
	// The sign-in this one replaces, and the API it was made at: it is
	// ended and signed out there, never at the API of the new sign-in.
	// None stored, or a file that cannot be read: nothing to retire. Read
	// and replaced in one step: of two sign-ins that finish at once, the
	// later is handed the earlier and turns its key off.
	old, oldHost, err := s.store.Replace(in, host)
	if err != nil {
		return loginResult{}, f.signInNotStored(ctx, s, old, oldHost, err)
	}
	res.Status = "ok"
	if !s.browser {
		res.Manages = in.APIKey != ""
	}
	// This stayed the device it was: the approval replaced the device's
	// key itself, and its sessions are the new key's to end.
	kept := s.browser && old.DeviceKey != "" && old.DeviceID != "" && old.DeviceID == in.DeviceID && sameAPI(oldHost, host)
	enders := sessionEnders(old, oldHost)
	if kept {
		enders[sessionstore.TokenID(old.DeviceKey)] = sessionEnder{key: in.DeviceKey, api: host}
	}
	f.endStoredSessions(ctx, enders)
	switch {
	case old.DeviceKey == "" || old.DeviceKey == in.DeviceKey:
	case kept:
		res.PreviousKeyRevoked = true
	case oldHost == "":
		f.Printer().Warn(storedWithNoAPI())
	default:
		revoked, _ := f.retireKeys(ctx, oldHost, old)
		res.PreviousKeyRevoked = revoked
	}
	return res, nil
}

// storedWithNoAPI says that the device key stored before had no API
// recorded beside it, so it was sent nowhere and is still on.
func storedWithNoAPI() string {
	return "the device key stored here before did not record its API, so it was not signed out. To turn it off, " +
		turnOffInDashboard([]string{deviceKeyName}) + "."
}

// credentialsFolderShown names the folder this run's sign-in is kept in,
// for the next step of an error that could not write there: the folder
// ONECLI_CREDENTIALS_DIR names, else the default one as a person writes it.
func credentialsFolderShown() string {
	if dir, err := config.NamedCredentialsDir(); err == nil && dir != "" {
		return output.Clean(dir)
	}
	if config.IsDev() {
		return "~/.onecli/credentials-dev"
	}
	return "~/.onecli/credentials"
}

// signInNotStored is the end of a sign-in whose key was good and could
// not be written (cause). The sign-in before may be gone from the files
// by then, so nothing would ever turn its device key off: it is retired
// here. A device key an approval just made is held by nobody, and is
// turned off too. A pasted key is the person's own, and is left.
func (f *Factory) signInNotStored(ctx context.Context, s signIn, old auth.SignIn, oldHost string, cause error) error {
	var left []string
	switch {
	case old.DeviceKey == "":
	case oldHost == "":
		left = []string{deviceKeyName}
	default:
		_, left = f.retireKeys(ctx, oldHost, old)
	}
	if s.browser {
		_, notRevoked := f.revokeKeys(ctx, s.host, s.keys, func(error) bool { return false })
		left = append(left, notRevoked...)
	}
	e := &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: cause,
		msg:    "the sign-in could not be stored (" + cause.Error() + "), so this device is signed out",
		action: "make the credentials folder (" + credentialsFolderShown() + ") writable by you, then run 'onecli login' again"}
	if len(left) > 0 {
		slices.Sort(left)
		left = slices.Compact(left)
		e.action += ". OneCLI did not confirm that every device key is off: " + turnOffInDashboard(left)
	}
	return e
}

// keyCheckFail is the error of a key check the API refused or never
// answered: a refusal in the API's words and with its next step.
func keyCheckFail(err error) *cliError {
	if e, ok := errors.AsType[*api.APIError](err); ok {
		ce, _ := errors.AsType[*cliError](apiFail(e))
		ce.msg = "could not check the key: " + ce.msg
		return ce
	}
	return &cliError{code: exitcode.CodeError, exit: exitcode.Error, cause: err,
		msg: "could not check the key: " + err.Error(), action: "run 'onecli login' again"}
}

// checkFailed is the end of a browser sign-in whose new device key could
// not be checked. It was made just now for this device and nobody holds
// it, so it is turned off and nothing is stored. The sign-in stored
// before stays, but when the approval kept this device it replaced the
// device's key: the stored one is then off, and the answer says so.
func (f *Factory) checkFailed(ctx context.Context, s signIn, err error) error {
	ce := keyCheckFail(err)
	if _, notRevoked := f.revokeKeys(ctx, s.host, s.keys, func(error) bool { return false }); len(notRevoked) > 0 {
		ce.msg += ", so nothing was saved"
		ce.action = "the new device key could not be turned off: " + turnOffInDashboard(notRevoked) + ". Then run 'onecli login' again"
	} else {
		ce.msg += ", so nothing was saved and the new device was signed out"
	}
	if stored, storedHost, rerr := s.store.Read(); rerr == nil && stored.DeviceKey != "" &&
		stored.DeviceID == s.keys.DeviceID && sameAPI(storedHost, s.host) {
		ce.msg += ". This device's stored key was replaced by the approval and no longer works"
	}
	return ce
}

// identify checks the key of in with one call and fills res with who it
// is: the device of a device key (GET /v2/identity, then its person,
// when it can read them), the person of an API key, else the machine of
// an auth key.
func (f *Factory) identify(ctx context.Context, host string, in auth.SignIn, res *loginResult) error {
	switch {
	case in.DeviceKey != "":
		client := api.New(host, in.DeviceKey)
		self, err := client.Self(ctx)
		if err != nil {
			return err
		}
		if self.Identity.Kind != api.SelfKindDevice || (in.DeviceID != "" && self.Identity.ID != in.DeviceID) {
			return errors.New("the server's answer named another identity than this device")
		}
		res.Device = &refOut{ID: self.Identity.ID, Name: self.Identity.Name}
		if self.Key.ExpiresAt != nil {
			res.ExpiresAt = *self.Key.ExpiresAt
		}
		// The person is a nicety: the key was checked above.
		if me, err := client.WhoAmI(ctx); err == nil {
			res.Email = me.User.Email
			if me.User.Name != nil {
				res.Name = *me.User.Name
			}
		}
		return nil
	case in.APIKey != "":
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
	res.Machine = &refOut{ID: self.Identity.ID, Name: self.Identity.Name}
	if self.Key.ExpiresAt != nil {
		res.ExpiresAt = *self.Key.ExpiresAt
	}
	return nil
}

// refuseSignIn is the end of a browser sign-in that gave something other
// than what was asked for: its device key is turned off and never stored.
func (f *Factory) refuseSignIn(ctx context.Context, host string, got auth.SignIn, why, action string) error {
	e := &cliError{code: exitcode.CodeError, exit: exitcode.Error,
		msg: why + ", so nothing was saved and the device key it gave was turned off", action: action}
	if _, notRevoked := f.revokeKeys(ctx, host, got, func(error) bool { return false }); len(notRevoked) > 0 {
		e.msg = why + ", so nothing was saved"
		e.action = "the device key it gave could not be turned off: " + turnOffInDashboard(notRevoked)
	}
	return e
}

// retireKeys signs out the device of old's device key, with that key, at
// the API host that made it: the device a new sign-in replaced here, or
// the one a sign-out leaves. A key the server no longer takes (401, 403)
// is off already, and left as it is. Pasted keys (an API key, an auth
// key) may be in use somewhere else: they are never turned off here. It
// reports whether the device was signed out, and the key it could not
// sign out for any other reason, which may still work, as a warning. The
// sign-in, or the sign-out, itself worked.
func (f *Factory) retireKeys(ctx context.Context, host string, old auth.SignIn) (revoked bool, notRevoked []string) {
	n, notRevoked := f.revokeKeys(ctx, host, old, func(err error) bool {
		return api.IsStatus(err, http.StatusUnauthorized) || api.IsStatus(err, http.StatusForbidden)
	})
	return n > 0, notRevoked
}

// The names of a sign-in's keys in an answer.
const (
	apiKeyName    = "api_key"
	authKeyName   = "auth_key"
	deviceKeyName = "device_key"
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
	if in.DeviceKey != "" {
		names = append(names, deviceKeyName)
	}
	return names
}

// turnOffInDashboard says how a person turns off the named keys by hand.
// A device key goes with its device, signed out from another device or
// in the dashboard. An API key has a Revoke button. An auth key is
// revoked under its machine.
func turnOffInDashboard(names []string) string {
	var steps []string
	if slices.Contains(names, deviceKeyName) {
		steps = append(steps, "sign this device out: 'onecli devices sign-out <device>' from another signed-in device, or in the dashboard under Account > Devices")
	}
	if slices.Contains(names, apiKeyName) {
		steps = append(steps, "revoke the API key in the dashboard (Settings > API keys)")
	}
	if slices.Contains(names, authKeyName) {
		steps = append(steps, "revoke the auth key under its machine ('onecli machines keys revoke')")
	}
	return strings.Join(steps, ", and ")
}

// revokeKeys asks the API host to sign out the device of in's device key,
// with that key. It reports how many it turned off (0 or 1), and the
// name of the one it could not for a reason expected does not answer
// for, which is said as a warning too.
func (f *Factory) revokeKeys(ctx context.Context, host string, in auth.SignIn, expected func(error) bool) (revoked int, notRevoked []string) {
	if in.DeviceKey == "" {
		return 0, nil
	}
	err := api.New(host, in.DeviceKey).SignOutThisDevice(ctx)
	switch {
	case err == nil:
		return 1, nil
	case expected(err):
		return 0, nil
	}
	f.Printer().Warn("could not sign out the device this device key is of (" + err.Error() +
		"). To turn it off, " + turnOffInDashboard([]string{deviceKeyName}) + ".")
	return 0, []string{deviceKeyName}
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
			// until the wait's own end.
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
				msg: "the sign-in link expired or was already used: a sign-in link lasts 5 minutes", action: actionNobodyAnswered}
		case p.Status == "pending":
		default:
			return nil, fmt.Errorf("unexpected sign-in status %q", p.Status)
		}
		if waited >= b.timeout {
			return nil, &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "timed out waiting for the browser sign-in", action: actionNobodyAnswered}
		}
		b.sleep(b.interval)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		waited += b.interval
	}
}

// actionNobodyAnswered is the next step after a browser sign-in nobody
// confirmed: again with a person, or the way in that needs none.
const actionNobodyAnswered = "run 'onecli login' again and confirm in the browser. With no person here, run 'onecli signup --computer agent': it needs none"

// checkHandedKeys refuses an approved sign-in that hands over no device
// key, or one of the wrong shape.
func checkHandedKeys(p *api.CLIAuthPoll) error {
	if err := validate.DeviceKey(p.DeviceKey); err != nil {
		return fmt.Errorf("the server sent a bad device key: %w", err)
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
