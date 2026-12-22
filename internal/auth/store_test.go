package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// checkMode fails the test unless path has exactly mode, or on Windows,
// which keeps no mode, unless its access list lets in nobody but its owner.
func checkMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if err := ownerfs.CheckOwnerOnly(path); err != nil {
			t.Error(err)
		}
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != mode {
		t.Errorf("%s: mode %04o, want %04o", filepath.Base(path), got, mode)
	}
}

const (
	testAPIKey    = "oc_key_abc123def456_APISECRET"
	testAuthKey   = "oc_auth_abc123def456_AUTHSECRET"
	testDeviceKey = "oc_device_abc123def456_DEVSECRET"
	testAPI       = "https://api.example.test"
)

// both is a plain sign-in: an API key, an auth key and the identity's id.
var both = SignIn{APIKey: testAPIKey, AuthKey: testAuthKey, DeviceKey: testDeviceKey, DeviceID: "dev_1"}

// files lists the names in dir.
func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		// The lock file holds nothing and stays.
		if e.Name() == lockName {
			continue
		}
		names = append(names, e.Name())
	}
	return names
}

func TestStoreSaveAndLoad(t *testing.T) {
	tests := []struct {
		name  string
		in    SignIn
		files string
	}{
		{name: "every key", in: both, files: "api-host api-key auth-key device device-key"},
		{name: "a browser sign-in", in: SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, files: "api-host device device-key"},
		{name: "auth key only", in: SignIn{AuthKey: testAuthKey, DeviceID: "dev_1"}, files: "api-host auth-key device"},
		{name: "API key only", in: SignIn{APIKey: testAPIKey}, files: "api-host api-key"},
		{name: "a pasted auth key, no identity recorded", in: SignIn{AuthKey: testAuthKey}, files: "api-host auth-key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			store := NewStore(dir)
			if _, _, err := store.Replace(tt.in, testAPI); err != nil {
				t.Fatalf("Save: %v", err)
			}
			if got := strings.Join(files(t, dir), " "); got != tt.files {
				t.Fatalf("files = %q, want %q", got, tt.files)
			}
			// Every file is for its owner alone, the id included.
			for _, name := range files(t, dir) {
				checkMode(t, filepath.Join(dir, name), 0o600)
			}
			got, host, err := store.Read()
			if err != nil || got != tt.in || host != testAPI {
				t.Fatalf("Read = %v at %q, %v", got, host, err)
			}
		})
	}
}

func TestStoreNothingStored(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, host, err := store.Read(); !errors.Is(err, ErrNotSignedIn) || host != "" {
		t.Errorf("Read: want ErrNotSignedIn and no API, got %q, %v", host, err)
	}
	// A folder that is not there holds nothing, and reading makes none.
	missing := filepath.Join(t.TempDir(), "credentials")
	if _, _, err := NewStore(missing).Read(); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("Read of no folder: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading made the folder: %v", err)
	}
	if removed, err := store.Remove(SignIn{}); err != nil || !removed {
		t.Errorf("Remove with nothing stored: %v, %v", removed, err)
	}
}

// An empty key file is no sign-in.
func TestStoreEmptyFilesAreNoSignIn(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "api-key"), nil, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "auth-key"), []byte("\n"), 0o600)
	if _, _, err := NewStore(dir).Read(); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("want ErrNotSignedIn, got %v", err)
	}
}

// A new sign-in leaves nothing of the one before: a use-only sign-in over
// a plain one removes the API key.
func TestStoreSaveRemovesWhatTheNewSignInDoesNotHold(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, _, err := store.Replace(both, "https://one.example.test"); err != nil {
		t.Fatal(err)
	}
	next := SignIn{AuthKey: "oc_auth_next12345678_SECRET"}
	if _, _, err := store.Replace(next, "https://two.example.test"); err != nil {
		t.Fatal(err)
	}
	got, host, err := store.Read()
	if err != nil || got != next || host != "https://two.example.test" {
		t.Fatalf("Read = %v at %q, %v", got, host, err)
	}
	if got := strings.Join(files(t, dir), " "); got != "api-host auth-key" {
		t.Fatalf("files = %q", got)
	}
}

// A key is never there with another sign-in's API beside it. When the
// write stops between two files, after the new API is written and before
// its key is, no key of the sign-in before is left, and the caller is
// handed that sign-in so it can still turn its keys off.
func TestStoreNeverPairsAKeyWithAnotherAPI(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, _, err := store.Replace(both, "https://one.example.test"); err != nil {
		t.Fatal(err)
	}
	stopped := errors.New("the disk is full")
	write := store.writeFile
	store.writeFile = func(dir, name string, data []byte) error {
		if name == "api-key" {
			return stopped
		}
		return write(dir, name, data)
	}
	old, oldHost, err := store.Replace(SignIn{APIKey: "oc_key_next12345678_SECRET"}, "https://two.example.test")
	if !errors.Is(err, stopped) {
		t.Fatalf("Replace = %v, want the write's error", err)
	}
	if old != both || oldHost != "https://one.example.test" {
		t.Fatalf("the sign-in before was not handed back: %v at %q", old, oldHost)
	}
	// The write did stop after the API: it is the new one.
	if got := strings.Join(files(t, dir), " "); got != "api-host" {
		t.Fatalf("files = %q, want the new API alone", got)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "api-host")); string(data) != "https://two.example.test" {
		t.Fatalf("api-host = %q", data)
	}
	if _, _, err := store.Read(); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("Read = %v, want no sign-in", err)
	}
}

func TestStoreRemoveLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, _, err := store.Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Remove(both); err != nil || !removed {
		t.Fatalf("Remove: %v, %v", removed, err)
	}
	if left := files(t, dir); len(left) != 0 {
		t.Fatalf("files left: %v", left)
	}
}

// The sign-in of the environment is the keys of both variables, and
// reading the store never reads the environment.
func TestFromEnvAndReadAreApart(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, _, err := store.Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ONECLI_API_KEY", "oc_key_env123456789_SECRET")
	t.Setenv("ONECLI_AUTH_KEY", "oc_auth_env123456789_SECRET")
	if got, want := FromEnv(), (SignIn{APIKey: "oc_key_env123456789_SECRET", AuthKey: "oc_auth_env123456789_SECRET"}); got != want {
		t.Fatalf("FromEnv = %v", got)
	}
	if stored, _, err := store.Read(); err != nil || stored != both {
		t.Fatalf("Read = %v, %v", stored, err)
	}
	t.Setenv("ONECLI_API_KEY", "")
	t.Setenv("ONECLI_AUTH_KEY", "")
	if !FromEnv().Empty() {
		t.Fatal("FromEnv holds a key with neither variable set")
	}
}

// A key file edited by hand may end with a line ending.
func TestStoreLoadTrimsALineEnding(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "auth-key"), []byte(testAuthKey+"\n"), 0o600)
	got, _, err := NewStore(dir).Read()
	if err != nil || got.AuthKey != testAuthKey {
		t.Fatalf("Read = %v, %v", got, err)
	}
}

// Saving over a file with a looser mode leaves it 0600, and leaves no
// temporary file behind.
func TestStoreSaveTightensTheMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api-key")
	_ = os.WriteFile(path, []byte("oc_key_old123456789_SECRET"), 0o644)
	if _, _, err := NewStore(dir).Replace(SignIn{APIKey: testAPIKey}, testAPI); err != nil {
		t.Fatal(err)
	}
	checkMode(t, path, 0o600)
	if got := strings.Join(files(t, dir), " "); got != "api-host api-key" {
		t.Fatalf("files left: %q", got)
	}
}

// The credentials folder is made for its owner alone.
func TestStoreMakesTheFolderPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Unix modes on Windows")
	}
	dir := filepath.Join(t.TempDir(), "credentials")
	if _, _, err := NewStore(dir).Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	checkMode(t, dir, 0o700)
}

// A folder that was there with a looser mode is tightened.
func TestStoreTightensAFolderThatWasLooser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not Unix modes on Windows")
	}
	dir := filepath.Join(t.TempDir(), "credentials")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewStore(dir).Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	checkMode(t, dir, 0o700)
}

// A sign-in printed by mistake shows no key.
func TestSignInHidesItsKeys(t *testing.T) {
	for _, verb := range []string{"%v", "%s", "%+v", "%#v"} {
		if got := fmt.Sprintf(verb, both); strings.Contains(got, "SECRET") {
			t.Errorf("%s shows a key: %s", verb, got)
		}
	}
}

// A sign-in removes the identity file an older onecli stored, and a
// sign-out does too.
func TestStoreRemovesTheOlderIdentityFile(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	old := []byte("idn_old")
	if err := os.WriteFile(filepath.Join(dir, "identity"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	in := SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	if _, _, err := store.Replace(in, testAPI); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(files(t, dir), " "); got != "api-host device device-key" {
		t.Fatalf("after a sign-in, files = %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity"), old, 0o600); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Remove(in); err != nil || !removed {
		t.Fatalf("Remove: %v, %v", removed, err)
	}
	if got := files(t, dir); len(got) != 0 {
		t.Fatalf("after a sign-out, files = %q", got)
	}
}

// A folder named in ONECLI_CREDENTIALS_DIR holds a sign-in of its own:
// what is stored there is not the home folder's, and the other way round.
// So an app signs in beside a person, and signing one out leaves the other.
func TestDefaultStoreInANamedFolderIsAnotherSignIn(t *testing.T) {
	testhome.Set(t, t.TempDir())
	t.Setenv("ONECLI_ENV", "")
	t.Setenv("ONECLI_CREDENTIALS_DIR", "")
	person, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := person.Replace(SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, testAPI); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ONECLI_CREDENTIALS_DIR", filepath.Join(t.TempDir(), "my-app", "onecli"))
	app, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if in, host, err := app.Read(); !errors.Is(err, ErrNotSignedIn) || !in.Empty() || host != "" {
		t.Fatalf("the app's folder read %+v at %q, %v: want no sign-in", in, host, err)
	}
	const appKey = "oc_device_zzz999yyy888_APPSECRET"
	if _, _, err := app.Replace(SignIn{DeviceKey: appKey, DeviceID: "dev_2"}, testAPI); err != nil {
		t.Fatal(err)
	}
	// Signing the app out leaves the person's sign-in as it was.
	if _, err := app.Remove(SignIn{DeviceKey: appKey, DeviceID: "dev_2"}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("ONECLI_CREDENTIALS_DIR", "")
	again, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	if in, _, err := again.Read(); err != nil || in.DeviceKey != testDeviceKey || in.DeviceID != "dev_1" {
		t.Fatalf("the home folder's sign-in reads %+v, %v: want it untouched", in, err)
	}
}
