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
	// APINamed reports whether an API is named for this CLI (the
	// variable or the config file), as opposed to the hosted default
	// that APIHost falls back to.
	APINamed func() bool
	// SessionAPI is the client for an agent's own calls.
	SessionAPI func() *sessionapi.Client
	// PersonKey is the person's stored API key, or "".
	PersonKey func() string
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
		APINamed:      func() bool { return config.APIHostNamed() || signInAPIHost() != "" },
		SessionAPI:    func() *sessionapi.Client { return sessionapi.New(sessionAPIHost()) },
		PersonKey:     storedAPIKey,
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

// ownerClient is the client for a person's calls, with their stored key.
// Without one it fails with AUTH_REQUIRED and the command to sign in.
func (f *Factory) ownerClient() (*api.Client, error) {
	key, err := f.ownerKey()
	if err != nil {
		return nil, err
	}
	return api.New(f.APIHost(), key), nil
}

// ownerKey is the person's stored API key, checked for shape.
func (f *Factory) ownerKey() (string, error) {
	key := f.PersonKey()
	if key == "" {
		if signedIn, named, elsewhere := signInElsewhere(); elsewhere {
			return "", &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg: "your sign-in is for " + output.Clean(signedIn) + ", and this command goes to " + output.Clean(named) +
					": the key was not sent there",
				action: "to sign in there, run 'onecli login'. To use your sign-in, unset ONECLI_API_HOST or change api-host (onecli config set api-host <api>)"}
		}
		if signInNamesNoAPI() {
			return "", &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
				msg:    "this sign-in was made by an older onecli and does not say which API it is for: the key was not sent",
				action: "onecli login"}
		}
		return "", &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
			msg: "you are not signed in", action: "onecli login"}
	}
	if err := validate.APIKey(key); err != nil {
		return "", &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "the stored API key is not a OneCLI key", action: "onecli login"}
	}
	return key, nil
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

// storedAPIKey is the API key from ONECLI_API_KEY or the credential
// file, or "". A stored key is good only at the API its sign-in was made
// at: when another API is named for this run (see signInElsewhere) it is
// not given, so it is never sent there.
func storedAPIKey() string {
	store, err := auth.Default()
	if err != nil {
		return ""
	}
	if _, _, elsewhere := signInElsewhere(); elsewhere || signInNamesNoAPI() {
		return ""
	}
	key, _ := store.Load()
	return key
}

// signInNamesNoAPI reports that a key is stored with no API beside it: an
// older onecli stored it. It is not used, since nothing says which API it
// is for and it must never be sent to another. ONECLI_API_KEY, when set,
// is used instead and is not a stored sign-in.
func signInNamesNoAPI() bool {
	if config.APIKeyFromEnv() != "" {
		return false
	}
	store, err := auth.Default()
	if err != nil {
		return false
	}
	key, _ := store.Stored()
	return key != "" && store.StoredAPIHost() == ""
}

// signInAPIHost is the API the stored sign-in was made at, or "": no key
// is stored, an older onecli stored it with no API beside it, or
// ONECLI_API_KEY is set, which is used instead of the stored sign-in.
func signInAPIHost() string {
	if config.APIKeyFromEnv() != "" {
		return ""
	}
	store, err := auth.Default()
	if err != nil {
		return ""
	}
	if key, _ := store.Stored(); key == "" {
		return ""
	}
	return store.StoredAPIHost()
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
