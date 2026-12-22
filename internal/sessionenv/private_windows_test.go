//go:build windows

package sessionenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A token is never written to, nor trusted from, a folder other users of
// the machine can write to.
func TestWriteRefusesADirOtherUsersCanWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if PrivateDir(dir) {
		t.Fatal("a missing dir counted as private")
	}
	if err := EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if !PrivateDir(dir) {
		t.Fatal("a dir onecli made did not count as private")
	}
	// The Users group, by its id: its name is not the same in every language.
	if out, err := exec.Command("icacls", dir, "/grant", "*S-1-5-32-545:(OI)(CI)M").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
	if PrivateDir(dir) {
		t.Fatal("a dir other users can write counted as private")
	}
	if _, err := Write(dir, good()); err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "icacls") {
		t.Fatalf("err = %v, want a refusal that names the dir and the fix", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatal("agent.env was written")
	}
}
