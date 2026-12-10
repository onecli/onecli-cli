package filelock

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A file is written for its owner alone, whole or not at all: over one
// that was readable by others, and with nothing left beside it.
func TestWriteFileIsPrivateAndWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(dir, "secret", []byte("new")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("content = %q, %v", data, err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("mode = %v, %v", info.Mode().Perm(), err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("the folder holds %d files, want the one written", len(entries))
	}
}

// A write that cannot be made leaves the file as it was, never empty or
// half written.
func TestWriteFileThatFailsLeavesTheOldFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder its owner cannot write to")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := WriteFile(dir, "secret", []byte("new")); err == nil {
		t.Fatal("a write into a folder that takes none was reported as made")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("content = %q, %v", data, err)
	}
}

// The folder is its owner's alone: made so, and tightened when it was
// there with a looser mode.
func TestPrivateDirMakesAndTightens(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no owner-only mode to read back")
	}
	made := filepath.Join(t.TempDir(), "a", "b")
	loose := filepath.Join(t.TempDir(), "loose")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{made, loose} {
		if err := PrivateDir(dir); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v, %v", filepath.Base(dir), info.Mode().Perm(), err)
		}
	}
}

// Readers hold the lock together. A writer waits for them, and they for
// it.
func TestSharedLockExcludesOnlyAWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, err := AcquireShared(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := AcquireShared(path)
	if err != nil {
		t.Fatalf("a second reader was kept out: %v", err)
	}
	wrote := make(chan struct{})
	go func() {
		release, err := Acquire(path)
		if err == nil {
			release()
		}
		close(wrote)
	}()
	select {
	case <-wrote:
		t.Fatal("a writer got the lock while readers held it")
	case <-time.After(100 * time.Millisecond):
	}
	first()
	second()
	<-wrote
}
