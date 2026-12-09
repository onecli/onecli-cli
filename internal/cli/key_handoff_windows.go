//go:build windows

package cli

// keepKeyOutOfProcessEnv does nothing on Windows: a process cannot
// replace itself there, and another process's environment is not read
// through a file. See the Unix build.
func keepKeyOutOfProcessEnv() {}
