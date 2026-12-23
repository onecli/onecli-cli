//go:build !windows

// Package ownerfstest checks who has access to a file a test made. It does
// not use ownerfs, which is what it is there to check.
package ownerfstest

import (
	"os"
	"testing"
)

// CheckMode fails the test unless path has exactly mode.
func CheckMode(t testing.TB, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("%s: mode %04o, want %04o", path, got, mode)
	}
}
