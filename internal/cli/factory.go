package cli

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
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

	printer *output.Printer
	// outputSet is true once --json and --fields were read.
	outputSet bool
	// args is the command line, so a flag error can hide what it repeats.
	args []string
	// updates and updateMode are set when this run checks for updates, for
	// the notice after the command (see startUpdateCheck).
	updates    *update.Updater
	updateMode update.Mode
}

// NewFactory returns the factory of a real run.
func NewFactory(version string) *Factory {
	return &Factory{
		Version:       version,
		Streams:       output.System(os.Getenv),
		Getenv:        os.Getenv,
		GOOS:          runtime.GOOS,
		Sleep:         time.Sleep,
		OpenBrowser:   openBrowser,
		Exec:          syscall.Exec,
		StartDetached: startDetached,
		APIHost:       personAPIHost,
		SessionAPI:    func() *sessionapi.Client { return sessionapi.New(sessionAPIHost()) },
		SignIn:        currentSignIn,
		Updater:       func() (*update.Updater, error) { return newUpdater(version) },
	}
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
//   - starting an agent session (starterKey): the auth key when one is
//     held, else the API key, as a person by hand.
//   - reading (readerClient): the API key when one is held, else the auth
//     key, which reads what its identity reaches.
//   - managing (ownerClient): the API key only. With an auth key alone
//     the command is refused before any call.

// ownerClient is the client for a person's calls, with their API key.
// Without one it fails with the command to sign in.
func (f *Factory) ownerClient() (*api.Client, error) {
	key, err := f.ownerKey()
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// ownerKey is the person's API key, checked for shape. An identity's auth
// key manages nothing: with that alone the answer is FORBIDDEN.
func (f *Factory) ownerKey() (string, error) {
	in := f.SignIn()
	switch {
	case in.APIKey != "":
		return checkedAPIKey(in.APIKey)
	case in.AuthKey != "":
		return "", &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden,
			msg:    "this computer can only start agent sessions: its auth key manages nothing",
			action: actionManageAsPerson}
	}
	return "", notSignedIn()
}

// starterKey is the key that starts an agent session: the auth key when
// one is held, so the session shows this computer as its starter, else
// the API key.
func (f *Factory) starterKey() (string, error) {
	in := f.SignIn()
	switch {
	case in.AuthKey != "":
		return checkedAuthKey(in.AuthKey)
	case in.APIKey != "":
		return checkedAPIKey(in.APIKey)
	}
	return "", notSignedIn()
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

// readerClient is the client for a read both a person and an identity
// may make, and for a change to a session either started: with the API
// key when one is held, else the auth key.
func (f *Factory) readerClient() (*api.Client, error) {
	in := f.SignIn()
	var key string
	var err error
	switch {
	case in.APIKey != "":
		key, err = checkedAPIKey(in.APIKey)
	case in.AuthKey != "":
		key, err = checkedAuthKey(in.AuthKey)
	default:
		err = notSignedIn()
	}
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// keyVarOf names the variable of config.KeyVars that key came from, or ""
// for a stored one.
func (f *Factory) keyVarOf(key string) string {
	for _, name := range config.KeyVars {
		if key != "" && f.Getenv(name) == key {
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
		return "make a new auth key ('onecli identities keys create <identity>', or the vault's Identities page) and set " + keyVar + " to it"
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
func notSignedIn() *cliError {
	if signedIn, named, elsewhere := signInElsewhere(); elsewhere {
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg: "your sign-in is for " + output.Clean(signedIn) + ", and this command goes to " + output.Clean(named) +
				": the key was not sent there",
			action: "to sign in there, run 'onecli login'. To use your sign-in, unset ONECLI_API_HOST or change api-host (onecli config set api-host <api>)"}
	}
	if signInNamesNoAPI() {
		return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg:    "this sign-in was made by an older onecli and does not say which API it is for: the key was not sent",
			action: "onecli login"}
	}
	return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
		msg: "you are not signed in", action: "onecli login"}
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
// named for this run (see signInElsewhere) they are not given, so they
// are never sent there.
func currentSignIn() auth.SignIn {
	if env := auth.FromEnv(); !env.Empty() {
		return env
	}
	in, host := storedSignIn()
	if _, _, elsewhere := signInElsewhere(); elsewhere || host == "" {
		return auth.SignIn{}
	}
	return in
}

// storedSignIn is the sign-in in the credentials folder and the API it
// was made at. Both are empty when nothing is stored, or when a key in
// the environment is used instead: that is then the whole sign-in of the
// run, and the stored one is not used.
func storedSignIn() (in auth.SignIn, apiHost string) {
	if !auth.FromEnv().Empty() {
		return auth.SignIn{}, ""
	}
	store, err := auth.Default()
	if err != nil {
		return auth.SignIn{}, ""
	}
	if in, err = store.Stored(); err != nil {
		return auth.SignIn{}, ""
	}
	return in, store.StoredAPIHost()
}

// signInNamesNoAPI reports that a key is stored with no API beside it: an
// older onecli stored it. It is not used, since nothing says which API it
// is for and it must never be sent to another.
func signInNamesNoAPI() bool {
	in, host := storedSignIn()
	return !in.Empty() && host == ""
}

// signInAPIHost is the API the stored sign-in was made at, or "": nothing
// is stored, or an older onecli stored it with no API beside it.
func signInAPIHost() string {
	_, host := storedSignIn()
	return host
}

// personAPIHost is the API a person's calls go to: the one named for this
// run (ONECLI_API_HOST, then api-host in the config file), else the one
// the stored sign-in was made at, else the hosted default.
func personAPIHost() string {
	if !config.APIHostNamed() {
		if host := signInAPIHost(); host != "" {
			return host
		}
	}
	return config.APIHost()
}

// signInElsewhere reports that the stored sign-in was made at one API
// (signedIn) while another (named) is named for this run. The stored key
// is then not used: it is never sent to an API that did not make it.
func signInElsewhere() (signedIn, named string, elsewhere bool) {
	signedIn = signInAPIHost()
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
