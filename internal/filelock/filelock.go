// Package filelock makes a read and a write of files one step across
// processes: the stores of the credentials folder take it around a change
// that depends on what is stored.
package filelock

import (
	"os"
)

// Acquire takes the exclusive lock on the file at path, made (mode 0600)
// when it is not there, and waits for it while another process or
// another call here holds it. The folder must exist. The returned func
// gives the lock back. The lock is the system's, so it is given back too
// when the process dies.
//
// Hold it for file work only, never across a call to a server or a wait
// for a person: everything else that needs the lock waits that long.
func Acquire(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}
