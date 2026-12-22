//go:build windows

package ownerfs

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/onecli/onecli-cli/v3/internal/ownerfs/ownerfstest"
)

// setList gives path the access list sddl, apart from the folder above it.
func setList(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	setDACL(t, path, dacl)
}

func setDACL(t *testing.T, path string, dacl *windows.ACL) {
	t.Helper()
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

// openDir is a folder every user of the machine can write to.
func openDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "open to all")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	setList(t, dir, "D:(A;OICI;FA;;;"+user+")(A;OICI;0x1301bf;;;"+users+")")
	return dir
}

// A folder in the person's own home passes as Windows makes it.
func TestAnOrdinaryFolderPasses(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mine")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if !OnlyOwnerWrites(dir) {
		t.Fatal("the folder did not count as private")
	}
}

// Each folder made is for its owner alone, even inside one that is open to
// all, and what is made in it by any program is too.
func TestANewFolderTakesNothingFromTheOneAbove(t *testing.T) {
	above := filepath.Join(openDir(t), "Dana Levi דנה")
	dir := filepath.Join(above, "onecli")
	for _, ensure := range []func(string) error{EnsureDir, TightenDir} {
		if err := ensure(dir); err != nil {
			t.Fatal(err)
		}
		inside := filepath.Join(dir, "plain")
		if err := os.WriteFile(inside, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{above, dir, inside} {
			if err := ownerfstest.CheckOwnerOnly(path); err != nil {
				t.Error(err)
			}
		}
		if err := os.RemoveAll(above); err != nil {
			t.Fatal(err)
		}
	}
}

// A folder others can write is refused and left as it is, and the commands
// in the message make it pass.
func TestAFolderOthersCanWriteIsRefusedAndTheFixWorks(t *testing.T) {
	inherited := filepath.Join(openDir(t), "inside")
	if err := os.Mkdir(inherited, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{openDir(t), inherited} {
		err := EnsureDir(dir)
		if err == nil || !strings.Contains(err.Error(), dir) {
			t.Fatalf("err = %v, want a refusal that names %s", err, dir)
		}
		if OnlyOwnerWrites(dir) {
			t.Fatal("the folder counted as private")
		}
		if EnsureDir(dir) == nil {
			t.Fatal("the refusal changed the folder")
		}
		m := regexp.MustCompile(`run (icacls .*) and then (icacls .*), or pick`).FindStringSubmatch(err.Error())
		if m == nil {
			t.Fatalf("no commands in %q", err)
		}
		for _, line := range m[1:] {
			if out, err := exec.Command("powershell", "-NoProfile", "-Command", line).CombinedOutput(); err != nil {
				t.Fatalf("%s: %v: %s", line, err, out)
			}
		}
		if err := EnsureDir(dir); err != nil {
			t.Fatalf("after the fix: %v", err)
		}
	}
}

// Others may read a folder of agent.env, as with mode 0755: the token file
// has its own list.
func TestAFolderOthersCanReadPasses(t *testing.T) {
	dir := openDir(t)
	user, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	setList(t, dir, "D:(A;OICI;FA;;;"+user+")(A;OICI;0x1200a9;;;"+users+")")
	if err := EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	if ownerfstest.CheckOwnerOnly(dir) == nil {
		t.Fatal("a folder others can read counted as closed to them")
	}
}

func TestAFolderWithNoListIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "no list")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	setDACL(t, dir, nil)
	if err := EnsureDir(dir); err == nil || !strings.Contains(err.Error(), "no access list") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if err := TightenDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := ownerfstest.CheckOwnerOnly(dir); err != nil {
		t.Fatal(err)
	}
}

// When the list cannot be read the answer is no, with the reason.
func TestAListThatCannotBeReadIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "closed")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The owner may enter, list and delete it, but not read its list.
	setList(t, dir, "D:(A;;0x1100a1;;;OW)")
	for name, check := range map[string]func(string) error{"EnsureDir": EnsureDir, "TightenDir": TightenDir} {
		if err := check(dir); err == nil || !strings.Contains(err.Error(), "cannot read who has access to "+dir) {
			t.Errorf("%s: %v, want a refusal that says why", name, err)
		}
	}
	if OnlyOwnerWrites(dir) {
		t.Error("the folder counted as private")
	}
}

// Windows' own folder belongs to neither the user nor its administrators.
// This only reads it.
func TestAFolderOfAnotherOwnerIsRefused(t *testing.T) {
	dir := os.Getenv("SystemRoot")
	if dir == "" {
		t.Skip("SystemRoot is not set")
	}
	if err := EnsureDir(dir); err == nil || !strings.Contains(err.Error(), "belongs to") {
		t.Fatalf("err = %v, want a refusal for its owner", err)
	}
}

// Tightening closes the folder and the files that were open through it.
func TestTightenDirClosesAnOpenFolder(t *testing.T) {
	dir := openDir(t)
	inside := filepath.Join(dir, "old key")
	if err := os.WriteFile(inside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ownerfstest.CheckOwnerOnly(inside) == nil {
		t.Fatal("the file was not open to begin with, so this proves nothing")
	}
	if err := TightenDir(dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, inside} {
		if err := ownerfstest.CheckOwnerOnly(path); err != nil {
			t.Error(err)
		}
	}
}

// A token file is closed from the start in a folder that is open to all.
func TestANewFileTakesNothingFromItsFolder(t *testing.T) {
	dir := openDir(t)
	first, err := CreateNew(filepath.Join(dir, "token"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	second, err := CreateTemp(dir, "token.")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*os.File{first, second} {
		if err := ownerfstest.CheckOwnerOnly(f.Name()); err != nil {
			t.Error(err)
		}
		if _, err := f.WriteString("x"); err != nil {
			t.Error(err)
		}
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}
	if f, err := CreateNew(first.Name(), 0o600); err == nil {
		_ = f.Close()
		t.Fatal("a file that was there was opened again")
	} else if !os.IsExist(err) {
		t.Fatalf("err = %v, want one that says it exists", err)
	}
}

// A temporary folder is closed from the start where the system's own is
// open to all.
func TestMkdirTempTakesNothingFromASharedFolder(t *testing.T) {
	shared := openDir(t)
	t.Setenv("TMP", shared)
	t.Setenv("TEMP", shared)
	first, err := MkdirTemp("onecli-")
	if err != nil {
		t.Fatal(err)
	}
	second, err := MkdirTemp("onecli-")
	if err != nil {
		t.Fatal(err)
	}
	if first == second || filepath.Dir(first) != shared {
		t.Fatalf("made %s and %s, want two in %s", first, second, shared)
	}
	if err := ownerfstest.CheckOwnerOnly(first); err != nil {
		t.Error(err)
	}
}

// hold keeps path open the way another onecli reading it does.
func hold(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestAFileInUseIsReplacedAndRemovedOnceItIsFree(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "old")
	for path, text := range map[string]string{from: "new", to: "old"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f := hold(t, to)
	if err := os.Rename(from, to); err == nil {
		t.Fatal("Windows replaced an open file at once, so this proves nothing")
	} else if !inUse(err) {
		t.Fatalf("err = %v, which is not tried again", err)
	}
	time.AfterFunc(200*time.Millisecond, func() { _ = f.Close() })
	if err := Rename(from, to); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "new" {
		t.Fatalf("content = %q, %v", data, err)
	}
	f = hold(t, to)
	time.AfterFunc(200*time.Millisecond, func() { _ = f.Close() })
	if err := Remove(to); err != nil {
		t.Fatal(err)
	}
}

// One that stays open is given up on, and the old file is whole.
func TestAFileThatStaysInUseIsAnError(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "old")
	for path, text := range map[string]string{from: "new", to: "old"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hold(t, to)
	if err := Rename(from, to); err == nil {
		t.Fatal("the rename was reported as made")
	}
	if data, err := os.ReadFile(to); err != nil || string(data) != "old" {
		t.Fatalf("content = %q, %v", data, err)
	}
}
