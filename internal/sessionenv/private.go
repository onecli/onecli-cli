package sessionenv

import (
	"errors"
	"fmt"
	"os"

	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
)

// WriteFileFresh writes data to path through a fresh file made next to it
// (never written through an existing file or link), then renames it in.
// With mode 0600 the file is for its owner alone, on Windows too.
func WriteFileFresh(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".new"
	if err := ownerfs.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clearing %s: %w", tmp, err)
	}
	f, err := ownerfs.CreateNew(tmp, mode)
	if err != nil {
		return fmt.Errorf("creating %s: %w", tmp, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("writing %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("closing %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("setting mode on %s: %w", tmp, err)
	}
	if err := ownerfs.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("moving %s into place: %w", path, err)
	}
	return nil
}

// EnsurePrivateDir makes dir for its owner alone if missing, and refuses an
// existing dir (or a link to one) that others can write. Everything kept
// next to agent.env (the gateway certificate too) goes through it: anyone
// who can write the dir could swap those files for their own. On Windows it
// also refuses a dir whose access list cannot be read.
func EnsurePrivateDir(dir string) error { return ownerfs.EnsureDir(dir) }

// PrivateDir reports whether dir exists and others cannot write it. A file
// read from a dir that fails this may have been planted.
func PrivateDir(dir string) bool { return ownerfs.OnlyOwnerWrites(dir) }
