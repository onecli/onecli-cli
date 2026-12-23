package cli

import "github.com/onecli/onecli-cli/v3/internal/exitcode"

// msgWindowsUnsupported is shown by connect and run on Windows. run
// replaces this process with the agent, and connect writes files for a
// Unix shell, so they stop before any call to the server. exec works there.
const msgWindowsUnsupported = "'onecli run' and 'onecli connect' do not work on Windows yet. Use 'onecli exec', or WSL."

// checkPlatform returns an error on platforms where run and connect do
// not work.
func (f *Factory) checkPlatform() error {
	if f.GOOS == "windows" {
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error,
			msg:    msgWindowsUnsupported,
			action: "install WSL (https://learn.microsoft.com/windows/wsl/install) and run onecli inside it"}
	}
	return nil
}
