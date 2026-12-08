//go:build !windows

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"syscall"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// keyFDVar names the descriptor a re-started onecli reads the person's
// key from (see keepKeyOutOfProcessEnv). Its value is a number, never a
// secret.
const keyFDVar = "ONECLI_KEY_FD"

// maxHandedKey bounds what is read from the descriptor.
const maxHandedKey = 4096

// keepKeyOutOfProcessEnv keeps the person's key out of what other
// processes can read of this one. A process's first environment stays
// readable by every process of the same user for as long as it lives
// (/proc/<pid>/environ on Linux, sysctl KERN_PROCARGS2 on macOS), and
// unsetting the variable later does not change that. So a command that
// `onecli exec` starts, which gets no key in its own environment, could
// still read the key from its parent, this process.
//
// When the key comes in ONECLI_API_KEY, onecli therefore starts itself
// again, once, with the variable gone, and hands itself the key through a
// pipe. The new process puts it back in its own memory only: a variable
// set after a process started is in no place another process can read.
//
// It cannot hide the key from a shell further up that still holds the
// variable: that is the caller's to keep (see help topic "environment").
// When the re-start fails, onecli says so on stderr and goes on as it
// was started.
func keepKeyOutOfProcessEnv() {
	if fd := os.Getenv(keyFDVar); fd != "" {
		_ = os.Unsetenv(keyFDVar)
		takeHandedKey(fd)
		return
	}
	key := os.Getenv(config.APIKeyVar)
	if key == "" {
		return
	}
	if err := restartWithoutKey(key); err != nil {
		// Never silent: the key is still where a command can read it.
		fmt.Fprintln(os.Stderr, "onecli: warning: could not take "+config.APIKeyVar+" out of this process's environment ("+
			err.Error()+"). A command onecli starts can read the key from it.")
	}
}

// restartWithoutKey replaces this process with itself, the key variable
// gone and the key on a pipe. It returns only when that failed.
func restartWithoutKey(key string) error {
	if len(key) > maxHandedKey {
		return errors.New("the key is too long")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	_, werr := w.WriteString(key)
	if cerr := w.Close(); werr != nil || cerr != nil {
		return errors.Join(werr, cerr)
	}
	// The read end must outlive the exec: the pipe is made close-on-exec.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, r.Fd(), syscall.F_SETFD, 0); errno != 0 {
		return errno
	}
	env := append(stripKey(os.Environ(), config.APIKeyVar), keyFDVar+"="+strconv.Itoa(int(r.Fd())))
	return syscall.Exec(self, os.Args, env)
}

// takeHandedKey reads the key from the descriptor fd names, closes it,
// and sets it for this process. A key that could not be read is said:
// the command would otherwise only say nobody is signed in.
func takeHandedKey(fd string) {
	key, err := readHandedKey(fd)
	if err != nil {
		fmt.Fprintln(os.Stderr, "onecli: warning: could not read "+config.APIKeyVar+" back after taking it out of the environment ("+
			err.Error()+"): this run has no key")
		return
	}
	_ = os.Setenv(config.APIKeyVar, key)
}

// readHandedKey reads the key from the descriptor fd names and closes it.
func readHandedKey(fd string) (string, error) {
	n, err := strconv.Atoi(fd)
	if err != nil || n < 3 {
		return "", errors.New(keyFDVar + " does not name a descriptor")
	}
	f := os.NewFile(uintptr(n), "onecli-key")
	if f == nil {
		return "", errors.New(keyFDVar + " does not name a descriptor")
	}
	defer func() { _ = f.Close() }()
	key, err := io.ReadAll(io.LimitReader(f, maxHandedKey))
	if err != nil {
		return "", err
	}
	if len(key) == 0 {
		return "", errors.New("nothing was handed over")
	}
	return string(key), nil
}
