package auth

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Replace hands back what it replaced, with the API that was made at.
func TestStoreReplaceReturnsWhatItReplaced(t *testing.T) {
	store := NewStore(t.TempDir())
	old, oldHost, err := store.Replace(both, "https://one.example.test")
	if err != nil || !old.Empty() || oldHost != "" {
		t.Fatalf("the first sign-in replaced %v at %q (%v)", old, oldHost, err)
	}
	next := SignIn{AuthKey: "oc_auth_next12345678_SECRET", IdentityID: "idn_2"}
	old, oldHost, err = store.Replace(next, "https://two.example.test")
	if err != nil || old != both || oldHost != "https://one.example.test" {
		t.Fatalf("the second sign-in replaced %v at %q (%v)", old, oldHost, err)
	}
	if got, host, _ := store.Read(); got != next || host != "https://two.example.test" {
		t.Fatalf("stored %v at %q", got, host)
	}
}

// Remove takes away only the sign-in the caller read. One stored since is
// live, and nothing turned it off: it stays, whole.
func TestStoreRemoveLeavesASignInStoredMeanwhile(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, _, err := store.Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	read, _, _ := store.Read()
	next := SignIn{APIKey: "oc_key_next12345678_SECRET", AuthKey: "oc_auth_next12345678_SECRET", IdentityID: "idn_2"}
	if _, _, err := store.Replace(next, "https://two.example.test"); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Remove(read); err != nil || removed {
		t.Fatalf("Remove took a sign-in it did not read: %v, %v", removed, err)
	}
	if got, host, _ := store.Read(); got != next || host != "https://two.example.test" {
		t.Fatalf("stored %v at %q", got, host)
	}
	if removed, err := store.Remove(next); err != nil || !removed {
		t.Fatalf("Remove: %v, %v", removed, err)
	}
	if _, _, err := store.Read(); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("after Remove: %v", err)
	}
}

// Two sign-outs at once: the second finds nothing stored, which is the end
// it wanted, and not a sign-in that landed meanwhile.
func TestStoreRemoveTwiceIsRemoved(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, _, err := store.Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if removed, err := store.Remove(both); err != nil || !removed {
			t.Fatalf("Remove: %v, %v", removed, err)
		}
	}
}

// A stored sign-in that cannot be read is an error, never "another
// sign-in was stored".
func TestStoreRemoveSaysAFileItCannotRead(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, _, err := store.Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	// A folder where a key file is cannot be read as one.
	if err := os.Remove(filepath.Join(dir, "identity")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "identity"), 0o700); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Remove(both); err == nil || removed {
		t.Fatalf("Remove = %v, %v, want the read error", removed, err)
	}
	if _, _, err := store.Read(); err == nil || errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Read = %v, want the read error", err)
	}
}

// signInOf is the n-th sign-in a test makes: its three values and its API
// all carry n, so a mix of two sign-ins shows.
func signInOf(n string) (SignIn, string) {
	return SignIn{APIKey: "oc_key_" + n, AuthKey: "oc_auth_" + n, IdentityID: "idn_" + n}, "https://" + n + ".example.test"
}

// whole fails the test unless in and host are one sign-in of signInOf,
// and returns its n ("" for an empty one).
func whole(t *testing.T, in SignIn, host string) string {
	t.Helper()
	if in.Empty() && host == "" {
		return ""
	}
	n := strings.TrimPrefix(in.IdentityID, "idn_")
	if want, wantHost := signInOf(n); in != want || host != wantHost {
		// Errorf: a caller may be on another goroutine than the test's.
		t.Errorf("a mix of sign-ins: %#v with keys of %q and %q at %q", in, in.APIKey, in.AuthKey, host)
	}
	return n
}

// chain fails the test unless the sign-ins replaced form one chain over
// the sign-ins made: one call replaced nothing, every other replaced
// exactly another call's sign-in, none was skipped and none seen twice,
// and the one nobody replaced is the one stored.
func chain(t *testing.T, store *Store, made, replaced []string) {
	t.Helper()
	stored, host, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	last := whole(t, stored, host)
	seen := map[string]int{}
	for _, n := range replaced {
		seen[n]++
	}
	if seen[""] != 1 {
		t.Errorf("%d calls replaced nothing, want exactly the first", seen[""])
	}
	for _, n := range made {
		want := 1
		if n == last {
			want = 0
		}
		if seen[n] != want {
			t.Errorf("sign-in %s was handed to %d calls, want %d", n, seen[n], want)
		}
	}
	if len(replaced) != len(made) {
		t.Errorf("%d sign-ins made, %d answers", len(made), len(replaced))
	}
}

// Many sign-ins that finish at once in one process: each sees exactly
// the one before it, and the files hold one whole sign-in.
func TestStoreReplaceIsOneStepForManyCallers(t *testing.T) {
	store := NewStore(t.TempDir())
	const callers = 64
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		made     []string
		replaced []string
	)
	for i := range callers {
		n := "a" + strconv.Itoa(i)
		made = append(made, n)
		wg.Go(func() {
			// Another store over the same folder, as another process has.
			in, host := signInOf(n)
			old, oldHost, err := NewStore(store.dir).Replace(in, host)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			replaced = append(replaced, whole(t, old, oldHost))
		})
	}
	wg.Wait()
	chain(t, store, made, replaced)
}

// replaceHelperVar makes this test binary a second process that signs in:
// it holds the folder, the name of the process and how many sign-ins.
const replaceHelperVar = "ONECLI_TEST_REPLACE_HELPER"

// TestMain runs the helper process of TestStoreReplaceIsOneStepForTwoProcesses.
func TestMain(m *testing.M) {
	if spec := os.Getenv(replaceHelperVar); spec != "" {
		os.Exit(replaceHelper(spec))
	}
	os.Exit(m.Run())
}

// replaceHelper stores count sign-ins in dir, and prints for each the one
// it replaced: "<made> <replaced> <its API>".
func replaceHelper(spec string) int {
	parts := strings.Split(spec, "|")
	dir, name := parts[0], parts[1]
	count, _ := strconv.Atoi(parts[2])
	out := bufio.NewWriter(os.Stdout)
	defer func() { _ = out.Flush() }()
	for i := range count {
		n := name + strconv.Itoa(i)
		in, host := signInOf(n)
		old, oldHost, err := NewStore(dir).Replace(in, host)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// The line holds no key: only what tells one sign-in from another.
		mixed := old != SignIn{} && old != func() SignIn { s, _ := signInOf(strings.TrimPrefix(old.IdentityID, "idn_")); return s }()
		_, _ = fmt.Fprintf(out, "%s %q %q %t\n", n, old.IdentityID, oldHost, mixed)
	}
	return 0
}

// Two real processes that sign in at once, many times: the lock is the
// system's, so it holds between them as it does between two terminals.
func TestStoreReplaceIsOneStepForTwoProcesses(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Skip("no path to the test binary:", err)
	}
	dir := t.TempDir()
	const each = 40
	names := []string{"p", "q"}
	outs := make([]bytes.Buffer, len(names))
	cmds := make([]*exec.Cmd, len(names))
	for i, name := range names {
		cmd := exec.Command(self) //nolint:gosec // G204: this test binary
		cmd.Env = append(os.Environ(), replaceHelperVar+"="+dir+"|"+name+"|"+strconv.Itoa(each))
		cmd.Stdout, cmd.Stderr = &outs[i], os.Stderr
		cmds[i] = cmd
	}
	for _, cmd := range cmds {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	var made, replaced []string
	for i := range outs {
		for line := range strings.Lines(outs[i].String()) {
			var n, identity, host string
			var mixed bool
			if _, err := fmt.Sscanf(line, "%s %q %q %t", &n, &identity, &host, &mixed); err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			old := strings.TrimPrefix(identity, "idn_")
			if _, wantHost := signInOf(old); mixed || (old != "" && host != wantHost) || (old == "" && host != "") {
				t.Fatalf("a process replaced a mix of sign-ins: %q", line)
			}
			made, replaced = append(made, n), append(replaced, old)
		}
	}
	if len(made) != each*len(names) {
		t.Fatalf("%d sign-ins made, want %d", len(made), each*len(names))
	}
	chain(t, NewStore(dir), made, replaced)
}
