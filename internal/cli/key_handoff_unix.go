//go:build !windows

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// keyFDVar names the descriptor a re-started onecli reads its keys from
// (see keepKeyOutOfProcessEnv). Its value is a number, never a secret.
const keyFDVar = "ONECLI_KEY_FD"

// maxHandedKeys bounds what is written to and read from the descriptor.
const maxHandedKeys = 8192

// keepKeyOutOfProcessEnv keeps the keys of this run out of what other
// processes can read of this one. A process's first environment stays
// readable by every process of the same user for as long as it lives
// (/proc/<pid>/environ on Linux, sysctl KERN_PROCARGS2 on macOS), and
// unsetting a variable later does not change that. So a command that
// `onecli exec` starts, which gets no key in its own environment, could
// still read one from its parent, this process.
//
// When a key comes in a variable of config.KeyVars, onecli therefore
// starts itself again, once, with those variables gone, and hands itself
// the keys through a pipe. The new process keeps them in its own memory
// only (config.TakeKeysFromEnv), which no other process can read and no
// process it starts inherits.
//
// It cannot hide a key from a shell further up that still holds the
// variable: that is the caller's to keep (see help topic "environment").
// When the re-start fails, onecli says so on stderr and goes on as it
// was started. Either way the variables leave this process's environment
// here, so nothing it starts inherits a key.
func keepKeyOutOfProcessEnv() {
	if fd := os.Getenv(keyFDVar); fd != "" {
		_ = os.Unsetenv(keyFDVar)
		config.TakeKeysFromEnv(takeHandedKeys(fd))
		return
	}
	defer config.TakeKeysFromEnv(nil)
	keys := map[string]string{}
	for _, name := range config.KeyVars {
		if v := os.Getenv(name); v != "" {
			keys[name] = v
		}
	}
	if len(keys) == 0 {
		return
	}
	if err := restartWithoutKeys(keys); err != nil {
		// Never silent: the keys are still where a command can read them.
		fmt.Fprintln(os.Stderr, "onecli: warning: could not take "+keyVarNames(keys)+" out of this process's environment ("+
			err.Error()+"). A command onecli starts can read the key from it.")
	}
}

// keyVarNames names the variables of keys, in the order of config.KeyVars.
func keyVarNames(keys map[string]string) string {
	var names []string
	for _, name := range config.KeyVars {
		if _, ok := keys[name]; ok {
			names = append(names, name)
		}
	}
	return strings.Join(names, " and ")
}

// restartWithoutKeys replaces this process with itself, the key variables
// gone and the keys (variable to value) on a pipe. It returns only when
// that failed.
func restartWithoutKeys(keys map[string]string) error {
	data, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	if len(data) > maxHandedKeys {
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
	_, werr := w.Write(data)
	if cerr := w.Close(); werr != nil || cerr != nil {
		return errors.Join(werr, cerr)
	}
	// The read end must outlive the exec: the pipe is made close-on-exec.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, r.Fd(), syscall.F_SETFD, 0); errno != 0 {
		return errno
	}
	env := append(config.WithoutKeys(os.Environ()), keyFDVar+"="+strconv.Itoa(int(r.Fd())))
	return syscall.Exec(self, os.Args, env)
}

// takeHandedKeys reads the keys from the descriptor fd names and closes
// it. Keys that could not be read are said, and the run then has no
// sign-in at all (lostEnvKeys): the keys it was given are the whole
// sign-in, and a stored one never stands in for them.
func takeHandedKeys(fd string) map[string]string {
	keys, err := readHandedKeys(fd)
	if err != nil {
		lostEnvKeys = err.Error()
		fmt.Fprintln(os.Stderr, "onecli: warning: could not read the key back after taking it out of the environment ("+
			err.Error()+"): this run has no key, and uses no stored one")
		return nil
	}
	return keys
}

// readHandedKeys reads the keys from the descriptor fd names and closes
// it. Only the variables of config.KeyVars are taken from it.
func readHandedKeys(fd string) (map[string]string, error) {
	n, err := strconv.Atoi(fd)
	if err != nil || n < 3 {
		return nil, errors.New(keyFDVar + " does not name a descriptor")
	}
	f := os.NewFile(uintptr(n), "onecli-key")
	if f == nil {
		return nil, errors.New(keyFDVar + " does not name a descriptor")
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxHandedKeys))
	if err != nil {
		return nil, err
	}
	var handed map[string]string
	if err := json.Unmarshal(data, &handed); err != nil {
		return nil, errors.New("nothing that can be read was handed over")
	}
	keys := map[string]string{}
	for _, name := range config.KeyVars {
		if v := handed[name]; v != "" {
			keys[name] = v
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("nothing was handed over")
	}
	return keys, nil
}
