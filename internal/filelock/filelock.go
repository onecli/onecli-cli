// Package filelock is the file work the stores of the credentials folder
// share: a lock that makes a read and a write of files one step across
// processes, the private folder they live in, and the write of one file
// whole.
package filelock

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// Acquire takes the exclusive lock on the file at path, made (mode 0600)
// when it is not there, and waits for it while another process or
// another call here holds it. The folder must exist. The returned func
// gives the lock back. The lock is the system's, so it is given back too
// when the process dies.
//
// Hold it for file work only, never across a call to a server or a wait
// for a person: everything else that needs the lock waits that long.
func Acquire(path string) (release func(), err error) { return acquire(path, true) }

// AcquireContext is Acquire for a lock that may be held long, by a caller
// that must be done by a time: it waits only until ctx ends, and then
// returns the context's error. The lock, when it comes after that, is
// given back at once.
func AcquireContext(ctx context.Context, path string) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type taken struct {
		release func()
		err     error
	}
	got := make(chan taken)
	go func() {
		release, err := Acquire(path)
		select {
		case got <- taken{release, err}:
		case <-ctx.Done():
			if err == nil {
				release()
			}
		}
	}()
	select {
	case t := <-got:
		return t.release, t.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// AcquireShared takes the lock at path for reading: any number of readers
// hold it together, and none while a writer holds it with Acquire. What a
// reader sees under it is one state, never half of a change.
func AcquireShared(path string) (release func(), err error) { return acquire(path, false) }

func acquire(path string, exclusive bool) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f, exclusive); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

// PrivateDir makes the folder dir for its owner alone (mode 0700), and
// tightens one that is there with a looser mode.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// WriteFile writes the file name of dir whole, mode 0600: under a
// temporary name, flushed to the disk, then renamed. So it is never seen
// half written or with a looser mode, and a power loss leaves the file as
// it was before or as it is after, never empty.
func WriteFile(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := writeAndSync(tmp, data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("putting the file in place: %w", err)
	}
	return nil
}

func writeAndSync(f *os.File, data []byte) error {
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}
