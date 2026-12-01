package cli

import "github.com/onecli/onecli-cli/v3/internal/exitcode"

// msgWindowsUnsupported is shown by connect, signup, exec and run on Windows.
// The CA bundle those commands write needs the system root certificates as
// PEM, and Go cannot export the Windows root store, so they stop before any
// call to the server.
const msgWindowsUnsupported = "Connecting an agent on Windows is not supported yet. Use WSL."

// checkPlatform returns an error on platforms where an agent cannot connect.
func (f *Factory) checkPlatform() error {
	if f.GOOS == "windows" {
		return &cliError{code: exitcode.CodeError, exit: exitcode.Error,
			msg:    msgWindowsUnsupported,
			action: "install WSL (https://learn.microsoft.com/windows/wsl/install) and run onecli inside it"}
	}
	return nil
}
