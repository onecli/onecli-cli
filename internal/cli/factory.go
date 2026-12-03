package cli

import (
	"os"
	"runtime"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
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
	// AgentAPI is the client for an agent's own calls.
	AgentAPI func() *agentapi.Client
	// PersonKey is the person's stored API key, or "".
	PersonKey func() string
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
		Version:     version,
		Streams:     output.System(os.Getenv),
		Getenv:      os.Getenv,
		GOOS:        runtime.GOOS,
		Sleep:       time.Sleep,
		OpenBrowser: openBrowser,
		APIHost:     config.APIHost,
		AgentAPI:    func() *agentapi.Client { return agentapi.New(agentAPIHost()) },
		PersonKey:   storedAPIKey,
		Updater:     func() (*update.Updater, error) { return newUpdater(version) },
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

// print writes an answer, or with quiet set the bare values of that key.
func (f *Factory) print(v any, view output.View, quiet string) error {
	if quiet != "" {
		return f.Printer().Values(v, quiet)
	}
	return f.Printer().Print(v, view)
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
// file, or "".
func storedAPIKey() string {
	store, err := auth.Default()
	if err != nil {
		return ""
	}
	key, _ := store.Load()
	return key
}
