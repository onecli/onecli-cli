// Package claim is how the runs of onecli agree on which one starts a
// background job: the run that creates the claim file starts it, and the
// job gives the claim back when it ends. The update check, the skill
// sync and the refresh of the gateway's certificates claim this way.
package claim

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Take creates the claim file at path, in a folder made for its owner
// alone when it is not there, and reports whether this run now holds the
// claim. A claim never given back (its job died) lapses once it is ttl
// old at now, and is then taken over.
func Take(path string, now time.Time, ttl time.Duration) bool {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false
	}
	for range 2 {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f.Close() == nil
		}
		fi, statErr := os.Stat(path)
		if !errors.Is(err, fs.ErrExist) || statErr != nil || now.Sub(fi.ModTime()) < ttl {
			return false
		}
		_ = os.Remove(path) // a job that died: take its claim over
	}
	return false
}

// Release gives back the claim at path.
func Release(path string) {
	_ = os.Remove(path)
}
