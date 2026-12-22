package cli

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/skill"
	"github.com/onecli/onecli-cli/v3/internal/update"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// Factory holds what commands depend on: the streams, the environment and
// the API clients. Main builds the real one; tests build one with fakes.
// Commands reach the outside world only through it.
type Factory struct {
	// Version is this build's version, stamped by the release.
	Version string
	// Streams are stdin, stdout and stderr.
	Streams *output.Streams
	// Getenv reads the environment.
	Getenv func(string) string
	// GOOS is the platform the CLI runs on.
	GOOS string
	// Sleep waits between polls.
	Sleep func(time.Duration)
	// OpenBrowser opens a URL in the system browser.
	OpenBrowser func(url string) error
	// APIHost is the API a person's calls go to.
	APIHost func() string
	// SessionAPI is the client for an agent's own calls.
	SessionAPI func() *sessionapi.Client
	// SignIn is what this run may call the API with: the keys of the
	// environment, else the stored ones. Empty when there is none.
	SignIn func() auth.SignIn
	// Exec replaces this process with the command of `onecli run`.
	Exec func(binary string, args, env []string) error
	// StartDetached starts this binary again with args, in the background.
	StartDetached func(args ...string) error
	// Updater is what replaces this binary with another release. It fails
	// with update.ErrNotRelease for a build from source.
	Updater func() (*update.Updater, error)

	// Skills is what keeps the OneCLI skill in the agents' skills folders,
	// read from the API at apiHost (see syncSkill and ensureSkill).
	Skills func(apiHost string) (*skill.Syncer, error)

	// CallWay tells, before exec runs a command, how its calls reach the
	// gateway at u: as a proxy, or in its address form where the proxy
	// path is blocked here. target is the host:port its probe names.
	CallWay func(ctx context.Context, u localproxy.Upstream, target string) localproxy.Way

	// stored reads the stored sign-in, once for the run (see
	// storedSignIn).
	stored  func() storedSignIn
	printer *output.Printer
	// outputSet is true once --json and --fields were read.
	outputSet bool
	// helpErr is an unknown command word given with --help: help printed
	// nothing, and the run fails with it.
	helpErr error
	// args is the command line, so a flag error can hide what it repeats.
	args []string
	// updates and updateMode are set when this run checks for updates, for
	// the notice after the command (see startUpdateCheck).
	updates    *update.Updater
	updateMode update.Mode
}

// NewFactory returns the factory of a real run.
func NewFactory(version string) *Factory {
	f := &Factory{
		Version:       version,
		Streams:       output.System(os.Getenv),
		Getenv:        os.Getenv,
		GOOS:          runtime.GOOS,
		Sleep:         time.Sleep,
		OpenBrowser:   openBrowser,
		Exec:          syscall.Exec,
		StartDetached: startDetached,
		Updater:       func() (*update.Updater, error) { return newUpdater(version) },
		stored:        sync.OnceValue(readStoredSignIn),
	}
	f.APIHost, f.SignIn = f.personAPIHost, f.currentSignIn
	f.SessionAPI = func() *sessionapi.Client { return sessionapi.New(f.sessionAPIHost()) }
	f.Skills = func(apiHost string) (*skill.Syncer, error) { return newSkillSyncer(version, apiHost) }
	f.CallWay = func(ctx context.Context, u localproxy.Upstream, target string) localproxy.Way {
		return localproxy.Detect(ctx, u, target, http.ProxyFromEnvironment)
	}
	return f
}

// Printer is how this run writes answers, set from --json and --fields
// before a command runs.
func (f *Factory) Printer() *output.Printer {
	if f.printer == nil {
		f.printer = output.NewPrinter(f.Streams, output.ModeAuto, nil)
	}
	return f.printer
}

// setPrinter fixes how this run writes answers.
func (f *Factory) setPrinter(mode output.Mode, fields []string) {
	f.printer = output.NewPrinter(f.Streams, mode, fields)
}

// Which credential a command uses is decided here and nowhere else:
//
//   - managing (ownerClient): the API key when one is held, else the
//     device key. With a machine's auth key alone the command is refused
//     before any call. A use-only device key is refused by the server
//     (403 key_permission), and that is said in plain words (apiFail).
//   - starting an agent session (starterKey): the auth key when one is
//     held, else the device key, else the API key, as a person by hand.
//   - reading (readerClient): as managing, then the auth key, which reads
//     what its machine reaches.

// ownerClient is the client for a person's calls: their API key, else
// this device's key. Without either it fails with the command to sign in.
func (f *Factory) ownerClient() (*api.Client, error) {
	key, err := f.ownerKey()
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// ownerKey is the key a person's calls are made with, checked for shape.
// A machine's auth key manages nothing: with that alone the answer is
// FORBIDDEN.
func (f *Factory) ownerKey() (string, error) {
	in := f.SignIn()
	switch {
	case in.APIKey != "":
		return checkedAPIKey(in.APIKey)
	case in.DeviceKey != "":
		return checkedDeviceKey(in.DeviceKey)
	case in.AuthKey != "":
		return "", &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden,
			msg:    "this sign-in holds a machine's auth key, which only starts agent sessions and manages nothing",
			action: actionManageAsPerson}
	}
	return "", f.notSignedIn()
}

// starterKey is the key that starts an agent session: the auth key when
// one is held, so the session shows its machine as its starter, else the
// device key, so it shows this device, else the API key.
func (f *Factory) starterKey() (string, error) {
	in := f.SignIn()
	switch {
	case in.AuthKey != "":
		return checkedAuthKey(in.AuthKey)
	case in.DeviceKey != "":
		return checkedDeviceKey(in.DeviceKey)
	case in.APIKey != "":
		return checkedAPIKey(in.APIKey)
	}
	return "", f.notSignedIn()
}

// starterClient is the client that starts an agent session, with
// starterKey.
func (f *Factory) starterClient() (*api.Client, error) {
	key, err := f.starterKey()
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// readerClient is the client for a read a person, a device and a machine
// may all make, and for a change to a session either started: with the
// API key when one is held, else the device key, else the auth key.
func (f *Factory) readerClient() (*api.Client, error) {
	in := f.SignIn()
	var key string
	var err error
	switch {
	case in.APIKey != "":
		key, err = checkedAPIKey(in.APIKey)
	case in.DeviceKey != "":
		key, err = checkedDeviceKey(in.DeviceKey)
	case in.AuthKey != "":
		key, err = checkedAuthKey(in.AuthKey)
	default:
		err = f.notSignedIn()
	}
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// keyVarOf names the variable of config.KeyVars that key came from, or ""
// for a stored one.
func keyVarOf(key string) string {
	for _, name := range config.KeyVars {
		if key != "" && config.KeyFromEnv(name) == key {
			return name
		}
	}
	return ""
}

// deadKeyAction is the next step when a key no longer works, by where it
// came from (keyVarOf): signing in again replaces a stored one, and never
// one a variable holds.
func deadKeyAction(keyVar string) string {
	switch keyVar {
	case config.AuthKeyVar:
		return "make a new auth key ('onecli machines keys create <machine>', or the vault's machines in the dashboard) and set " + keyVar + " to it"
	case config.APIKeyVar:
		return "make a new API key in the dashboard (Settings > API keys) and set " + keyVar + " to it"
	}
	return "run 'onecli login'"
}

// checkedAPIKey is key when it has the shape of an API key. Any other
// value is never sent.
func checkedAPIKey(key string) (string, error) {
	if validate.APIKey(key) != nil {
		return "", &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg:    "the API key this run holds is not a OneCLI API key",
			action: "sign in again: 'onecli login'. An auth key goes in " + config.AuthKeyVar + ", never " + config.APIKeyVar}
	}
	return key, nil
}

// checkedDeviceKey is key when it has the shape of a device key. Any
// other value is never sent.
func checkedDeviceKey(key string) (string, error) {
	if validate.DeviceKey(key) != nil {
		return "", &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "the device key this device holds is not a OneCLI device key", action: "sign in again: 'onecli login'"}
	}
	return key, nil
}

// checkedAuthKey is key when it has the shape of an auth key. Any other
// value is never sent.
func checkedAuthKey(key string) (string, error) {
	if validate.AuthKey(key) != nil {
		return "", &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg:    "the auth key this run holds is not a OneCLI auth key",
			action: "sign in again: 'onecli login'. An API key goes in " + config.APIKeyVar + ", never " + config.AuthKeyVar}
	}
	return key, nil
}

// notSignedIn is the failure of a command that needs a sign-in and has
// none it may use, with what to do about it.
func (f *Factory) notSignedIn() *cliError {
	fail := func(msg, action string) *cliError {
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: msg, action: action}
	}
	if lost := config.EnvKeysLost(); lost != "" {
		return fail("the key this run was given in its environment could not be read back ("+lost+
			"), and a stored sign-in is never used in its place", "run the command again")
	}
	st := f.storedSignIn()
	if errors.Is(st.err, config.ErrCredentialsDir) {
		return credentialsDirFail(st.err)
	}
	if st.err != nil {
		return fail("the stored sign-in could not be read ("+st.err.Error()+"), so no key was sent",
			"make the files of the credentials folder readable by you, or sign in again: 'onecli login'")
	}
	if signedIn, named, elsewhere := f.signInElsewhere(); elsewhere {
		return fail("your sign-in is for "+output.Clean(signedIn)+", and this command goes to "+output.Clean(named)+
			": the key was not sent there",
			"to sign in there, run 'onecli login'. To use your sign-in, unset ONECLI_API_HOST or change api-host (onecli config set api-host <api>)")
	}
	// A key stored with no API beside it: an older onecli stored it. It is
	// not used, since nothing says which API it is for and it must never
	// be sent to another.
	if !st.in.Empty() && st.host == "" {
		return fail("this sign-in was made by an older onecli and does not say which API it is for: the key was not sent", "onecli login")
	}
	return fail("you are not signed in", actionSignIn)
}

// canPrompt reports whether a question may be asked: a person watches the
// terminal (see personWatches) and can type the answer there.
func (f *Factory) canPrompt() bool {
	return f.Streams.CanPrompt() && f.personWatches()
}

// personWatches reports whether a person reads stderr as it is written:
// it is a terminal, no JSON was asked for, it is not CI, and no agent runs
// the command (an agent's terminal is read by a program, all at once).
func (f *Factory) personWatches() bool {
	if !f.Streams.StderrIsTerminal() || f.Printer().ForcedJSON() {
		return false
	}
	return f.Getenv("CI") == "" && detectKind(f.Getenv) == ""
}

// currentSignIn is the sign-in of this run: the keys of the environment
// (ONECLI_API_KEY, ONECLI_AUTH_KEY), else the stored ones. Stored keys
// are good only at the API their sign-in was made at: when another API is
// named for this run (see signInElsewhere), or none is recorded beside
// them, they are not given, so they are never sent anywhere else.
func (f *Factory) currentSignIn() auth.SignIn {
	// Keys the environment held and that were lost leave no sign-in: a
	// key in the environment is the whole sign-in, so the stored one
	// never stands in for it.
	if config.EnvKeysLost() != "" {
		return auth.SignIn{}
	}
	if env := auth.FromEnv(); !env.Empty() {
		return env
	}
	st := f.storedSignIn()
	if _, _, elsewhere := f.signInElsewhere(); elsewhere || st.host == "" {
		return auth.SignIn{}
	}
	return st.in
}

// storedSignIn is the sign-in in the credentials folder with the API it
// was made at ("" when an older onecli stored it), or why it could not be
// read. All empty when nothing is stored.
type storedSignIn struct {
	in   auth.SignIn
	host string
	err  error
}

// storedSignIn is what the credentials folder holds, read once for the
// run: every question a command asks about the sign-in gets one answer,
// also while another terminal signs in. It is empty when a key in the
// environment is used instead: that is then the whole sign-in of the
// run, and the stored one is not used.
func (f *Factory) storedSignIn() storedSignIn {
	if f.stored == nil {
		f.stored = sync.OnceValue(readStoredSignIn)
	}
	return f.stored()
}

func readStoredSignIn() storedSignIn {
	if config.EnvKeysLost() != "" || !auth.FromEnv().Empty() {
		return storedSignIn{}
	}
	store, err := auth.Default()
	if err != nil {
		return storedSignIn{err: err}
	}
	in, host, err := store.Read()
	if errors.Is(err, auth.ErrNotSignedIn) {
		return storedSignIn{}
	}
	return storedSignIn{in: in, host: host, err: err}
}

// personAPIHost is the API a person's calls go to: the one named for this
// run (ONECLI_API_HOST, then api-host in the config file), else the one
// the stored sign-in was made at, else the hosted default.
func (f *Factory) personAPIHost() string {
	if !config.APIHostNamed() {
		if host := f.storedSignIn().host; host != "" {
			return host
		}
	}
	return config.APIHost()
}

// signInElsewhere reports that the stored sign-in was made at one API
// (signedIn) while another (named) is named for this run. The stored key
// is then not used: it is never sent to an API that did not make it.
func (f *Factory) signInElsewhere() (signedIn, named string, elsewhere bool) {
	signedIn = f.storedSignIn().host
	if signedIn == "" || !config.APIHostNamed() {
		return "", "", false
	}
	named = config.APIHost()
	return signedIn, named, !sameAPI(signedIn, named)
}

// sameAPI reports whether a and b name the same API address.
func sameAPI(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
}

// useSignIn makes in the stored sign-in of the rest of this run: a sign-up
// replaced its key in the credentials folder, and the commands after
// must not send the old one, which works nowhere now.
func (f *Factory) useSignIn(in auth.SignIn) {
	st := f.storedSignIn()
	st.in = in
	f.stored = func() storedSignIn { return st }
	// The run's sign-in held the old key: it holds the new one in its
	// place, and keeps a person's API key it held beside it.
	now := f.SignIn()
	now.DeviceKey, now.DeviceID, now.AuthKey = in.DeviceKey, in.DeviceID, in.AuthKey
	f.SignIn = func() auth.SignIn { return now }
}
