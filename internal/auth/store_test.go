package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testAPIKey  = "oc_key_abc123def456_APISECRET"
	testAuthKey = "oc_auth_abc123def456_AUTHSECRET"
	testAPI     = "https://api.example.test"
)

// both is a plain sign-in: an API key, an auth key and the identity's id.
var both = SignIn{APIKey: testAPIKey, AuthKey: testAuthKey, IdentityID: "idn_1"}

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
		{name: "both keys", in: both, files: "api-host api-key auth-key identity"},
		{name: "auth key only", in: SignIn{AuthKey: testAuthKey, IdentityID: "idn_1"}, files: "api-host auth-key identity"},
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
				info, err := os.Stat(filepath.Join(dir, name))
				if err != nil || info.Mode().Perm() != 0o600 {
					t.Errorf("%s: mode %v, %v", name, info.Mode().Perm(), err)
				}
			}
			got, err := store.Load()
			if err != nil || got != tt.in {
				t.Fatalf("Load = %v, %v", got, err)
			}
			if host := store.StoredAPIHost(); host != testAPI {
				t.Fatalf("API = %q", host)
			}
		})
	}
}

func TestStoreNothingStored(t *testing.T) {
	store := NewStore(t.TempDir())
	if _, err := store.Load(); !errors.Is(err, ErrNotSignedIn) {
		t.Errorf("Load: want ErrNotSignedIn, got %v", err)
	}
	if got := store.StoredAPIHost(); got != "" {
		t.Errorf("nothing stored, API %q", got)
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
	if _, err := NewStore(dir).Load(); !errors.Is(err, ErrNotSignedIn) {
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
	got, err := store.Stored()
	if err != nil || got != next {
		t.Fatalf("Stored = %v, %v", got, err)
	}
	if host := store.StoredAPIHost(); host != "https://two.example.test" {
		t.Fatalf("API = %q", host)
	}
	if got := strings.Join(files(t, dir), " "); got != "api-host auth-key" {
		t.Fatalf("files = %q", got)
	}
}

// A key is never there with another sign-in's API beside it: when the
// write stops after the API, no key of the sign-in before is left.
func TestStoreNeverPairsAKeyWithAnotherAPI(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	if _, _, err := store.Replace(both, "https://one.example.test"); err != nil {
		t.Fatal(err)
	}
	// A folder where the key file goes makes its rename fail, after the
	// API was written.
	_ = os.Remove(filepath.Join(dir, "api-key"))
	if err := os.MkdirAll(filepath.Join(dir, "api-key", "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Replace(SignIn{APIKey: "oc_key_next12345678_SECRET"}, "https://two.example.test"); err == nil {
		t.Fatal("Save over a folder succeeded")
	}
	if data, err := os.ReadFile(filepath.Join(dir, "auth-key")); err == nil {
		t.Fatalf("the auth key of the sign-in before is still stored (%d bytes) beside %q", len(data), store.StoredAPIHost())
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

// A key in the environment is the whole sign-in of the run: nothing
// stored is used with it, not even the kind it does not hold.
func TestStoreEnvironmentIsTheWholeSignIn(t *testing.T) {
	tests := []struct {
		name            string
		apiKey, authKey string
		want            SignIn
	}{
		{name: "neither", want: both},
		{name: "API key", apiKey: "oc_key_env123456789_SECRET", want: SignIn{APIKey: "oc_key_env123456789_SECRET"}},
		{name: "auth key", authKey: "oc_auth_env123456789_SECRET", want: SignIn{AuthKey: "oc_auth_env123456789_SECRET"}},
		{name: "both", apiKey: "oc_key_env123456789_SECRET", authKey: "oc_auth_env123456789_SECRET",
			want: SignIn{APIKey: "oc_key_env123456789_SECRET", AuthKey: "oc_auth_env123456789_SECRET"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			if _, _, err := store.Replace(both, testAPI); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ONECLI_API_KEY", tt.apiKey)
			t.Setenv("ONECLI_AUTH_KEY", tt.authKey)
			got, err := store.Load()
			if err != nil || got != tt.want {
				t.Fatalf("Load = %v, %v; want %v", got, err, tt.want)
			}
			// Stored never reads the environment.
			if stored, err := store.Stored(); err != nil || stored != both {
				t.Fatalf("Stored = %v, %v", stored, err)
			}
		})
	}
}

// A key file edited by hand may end with a line ending.
func TestStoreLoadTrimsALineEnding(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "auth-key"), []byte(testAuthKey+"\n"), 0o600)
	got, err := NewStore(dir).Load()
	if err != nil || got.AuthKey != testAuthKey {
		t.Fatalf("Load = %v, %v", got, err)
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
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode().Perm(), err)
	}
	if got := strings.Join(files(t, dir), " "); got != "api-host api-key" {
		t.Fatalf("files left: %q", got)
	}
}

// The credentials folder is made for its owner alone.
func TestStoreMakesTheFolderPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	if _, _, err := NewStore(dir).Replace(both, testAPI); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, %v", info.Mode().Perm(), err)
	}
}

// A sign-in printed by mistake shows no key.
func TestSignInHidesItsKeys(t *testing.T) {
	for _, verb := range []string{"%v", "%s", "%+v", "%#v"} {
		if got := fmt.Sprintf(verb, both); strings.Contains(got, "SECRET") {
			t.Errorf("%s shows a key: %s", verb, got)
		}
	}
}
