//go:build !windows

package ownerfs

import (
	"errors"
	"fmt"
	"os"
)

// EnsureDir makes dir 0700 if missing, and refuses an existing dir (or a
// link to one) that group or others can write.
func EnsureDir(dir string) error {
	st, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
		// MkdirAll applies the umask. Set the mode the file's safety needs.
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("setting mode on %s: %w", dir, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking %s: %w", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if st.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (mode %04o): run chmod go-w %s, or pick another directory", dir, st.Mode().Perm(), dir)
	}
	return nil
}

// OnlyOwnerWrites reports whether dir exists and group and others cannot
// write it.
func OnlyOwnerWrites(dir string) bool {
	st, err := os.Stat(dir)
	return err == nil && st.IsDir() && st.Mode().Perm()&0o022 == 0
}

// TightenDir makes dir for its owner alone (mode 0700), and tightens one
// that is there with a looser mode.
func TightenDir(dir string) error {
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

// CheckOwnerOnly returns an error unless path is there and nobody but its
// owner has any access to it.
func CheckOwnerOnly(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is open to group or others (mode %04o)", path, st.Mode().Perm())
	}
	return nil
}

// CreateNew makes the file path for writing, and fails when anything is
// there, a link too. With a mode that gives group and others nothing it is
// for its owner alone from the start.
func CreateNew(path string, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
}

// CreateTemp makes a file in dir with a new name that starts with prefix,
// for its owner alone.
func CreateTemp(dir, prefix string) (*os.File, error) { return os.CreateTemp(dir, prefix+"*") }

// Rename puts the file from in the place of to.
func Rename(from, to string) error { return os.Rename(from, to) }

// Remove deletes the file path.
func Remove(path string) error { return os.Remove(path) }
