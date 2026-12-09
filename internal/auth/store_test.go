package auth

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	// Save
	if err := store.Save("oc_test123", "https://api.example.test"); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Verify file permissions
	info, err := os.Stat(filepath.Join(dir, "api-key"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file permissions = %o, want 0600", perm)
	}

	// Load
	key, err := store.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if key != "oc_test123" {
		t.Errorf("Load = %q, want %q", key, "oc_test123")
	}
}

func TestStoreLoadNotFound(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	_, err := store.Load()
	if !errors.Is(err, ErrAPIKeyNotFound) {
		t.Errorf("expected ErrAPIKeyNotFound, got %v", err)
	}
}

func TestStoreDeleteRemovesFile(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	_ = store.Save("oc_test123", "https://api.example.test")
	if err := store.Delete(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	_, err := store.Load()
	if !errors.Is(err, ErrAPIKeyNotFound) {
		t.Errorf("after delete, Load should return ErrAPIKeyNotFound, got %v", err)
	}
}

func TestStoreDeleteWhenNothingStored(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	err := store.Delete()
	if !errors.Is(err, ErrAPIKeyNotFound) {
		t.Errorf("expected ErrAPIKeyNotFound, got %v", err)
	}
}

func TestStoreSaveOverwrites(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	_ = store.Save("oc_first", "https://api.example.test")
	_ = store.Save("oc_second", "https://api.example.test")

	key, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if key != "oc_second" {
		t.Errorf("got %q, want %q", key, "oc_second")
	}
}

func TestStoreLoadEmptyFileReturnsNotFound(t *testing.T) {
	dir := t.TempDir()
	// Write empty file
	_ = os.WriteFile(filepath.Join(dir, "api-key"), []byte(""), 0o600)

	store := NewStore(dir)
	_, err := store.Load()
	if !errors.Is(err, ErrAPIKeyNotFound) {
		t.Errorf("empty file should return ErrAPIKeyNotFound, got %v", err)
	}
}

func TestStoreEnvVarTakesPrecedence(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	_ = store.Save("oc_fromfile", "https://api.example.test")
	t.Setenv("ONECLI_API_KEY", "oc_fromenv")

	key, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if key != "oc_fromenv" {
		t.Errorf("got %q, want env var value %q", key, "oc_fromenv")
	}
}

// A key file edited by hand may end with a line ending.
func TestStoreLoadTrimsALineEnding(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "api-key"), []byte("oc_test123\n"), 0o600)
	key, err := NewStore(dir).Load()
	if err != nil || key != "oc_test123" {
		t.Fatalf("Load = %q, %v", key, err)
	}
}

// Saving over a file with a looser mode leaves it 0600, and leaves no
// temporary file behind.
func TestStoreSaveTightensTheMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api-key")
	_ = os.WriteFile(path, []byte("oc_old"), 0o644)
	if err := NewStore(dir).Save("oc_new", "https://api.example.test"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", info.Mode().Perm(), err)
	}
	// The key and the API it was made at, and nothing else.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("files left: %v", entries)
	}
	if info, err := os.Stat(filepath.Join(dir, "api-host")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("api-host: %v, %v", info, err)
	}
}

// The API a key was made at is stored beside it, replaced with it, and
// removed with it.
func TestStoreKeepsTheAPIBesideTheKey(t *testing.T) {
	store := NewStore(t.TempDir())
	if got := store.StoredAPIHost(); got != "" {
		t.Fatalf("no key stored, API %q", got)
	}
	if err := store.Save("oc_first", "https://one.example.test"); err != nil {
		t.Fatal(err)
	}
	if got := store.StoredAPIHost(); got != "https://one.example.test" {
		t.Fatalf("API = %q", got)
	}
	if err := store.Save("oc_second", "https://two.example.test"); err != nil {
		t.Fatal(err)
	}
	key, _ := store.Stored()
	if got := store.StoredAPIHost(); key != "oc_second" || got != "https://two.example.test" {
		t.Fatalf("key %q, API %q", key, got)
	}
	if err := store.Delete(); err != nil {
		t.Fatal(err)
	}
	if got := store.StoredAPIHost(); got != "" {
		t.Fatalf("after Delete the API is still %q", got)
	}
}

// The credentials folder is made for its owner alone.
func TestStoreMakesTheFolderPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	if err := NewStore(dir).Save("oc_new", "https://api.example.test"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode = %v, %v", info.Mode().Perm(), err)
	}
}
