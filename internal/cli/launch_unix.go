//go:build !windows

package cli

import "os/exec"

// childCommand is the command that starts binary with args (args[0] is the
// name it was called by).
func childCommand(binary string, args []string) (*exec.Cmd, error) {
	cmd := exec.Command(binary, args[1:]...)
	cmd.Args[0] = args[0]
	return cmd, nil
}

// startChild starts cmd. There is nothing to let go of when it has ended:
// the terminal and the shell end a command and its parent together.
func startChild(cmd *exec.Cmd) (ended func(), err error) { return func() {}, cmd.Start() }
