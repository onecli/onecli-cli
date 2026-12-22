// Package auth stores this device's sign-in: the device key onecli login
// made, or a key the person pasted (an API key, a machine's auth
// key).
package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
)

// ErrNotSignedIn is returned when no key is stored.
var ErrNotSignedIn = errors.New("no sign-in is stored")

// The files of the credentials folder a sign-in owns.
const (
	// apiKeyFile holds a person's API key, pasted with --api-key -.
	apiKeyFile = "api-key"
	// authKeyFile holds a machine's auth key, pasted with
	// --auth-key -.
	authKeyFile = "auth-key"
	// deviceKeyFile holds the device key a browser sign-in made.
	deviceKeyFile = "device-key"
	// deviceFile holds that device's id, which is not a secret: a new
	// sign-in sends it, so this device stays one device.
	deviceFile = "device"
	// oldIdentityFile is what an older onecli stored beside its keys.
	// Nothing reads it: a sign-in and a sign-out remove it.
	oldIdentityFile = "identity"
	// apiHostFile holds the API the stored keys were made at: the only
	// API they are ever sent to.
	apiHostFile = "api-host"
	// lockName is the file locked around a change of the stored sign-in
	// that depends on what is stored.
	lockName = "sign-in.lock"
)

// SignIn is what a device holds to call OneCLI with: the device key of a
// browser sign-in (it manages, unless it signed in with --use-only, and
// starts agent sessions), an API key (a person: it manages), an auth key
// (a machine: it starts agent sessions), or an API key and an
// auth key from the environment. DeviceID names the device of DeviceKey.
type SignIn struct {
	APIKey    string
	AuthKey   string
	DeviceKey string
	DeviceID  string
}

// Empty reports whether the sign-in holds no key.
func (s SignIn) Empty() bool { return s.APIKey == "" && s.AuthKey == "" && s.DeviceKey == "" }

// String hides the keys from %v and %s.
func (s SignIn) String() string {
	return fmt.Sprintf("sign-in{api key:%t auth key:%t device key:%t device:%s}",
		s.APIKey != "", s.AuthKey != "", s.DeviceKey != "", s.DeviceID)
}

// GoString hides the keys from %#v.
func (s SignIn) GoString() string { return s.String() }

// Store keeps a sign-in in one file per value, mode 0600, in a folder only
// the person can read. A key in the environment is used instead.
type Store struct {
	dir string
	// writeFile writes one file of the folder whole.
	writeFile func(dir, name string, data []byte) error
}

// NewStore returns the store over the credentials folder dir.
func NewStore(dir string) *Store {
	return &Store{dir: dir, writeFile: filelock.WriteFile}
}

// Dir is the credentials folder the store is over.
func (s *Store) Dir() string { return s.dir }

// Default returns the store over this machine's credentials folder,
// ~/.onecli/credentials (credentials-dev with ONECLI_ENV=dev), or the
// folder ONECLI_CREDENTIALS_DIR names.
func Default() (*Store, error) {
	dir, err := config.CredentialsDir()
	if err != nil {
		return nil, err
	}
	return NewStore(dir), nil
}

// FromEnv is the sign-in the environment holds: ONECLI_API_KEY,
// ONECLI_AUTH_KEY, or both. When it is not empty it is the whole sign-in
// of the run, and nothing stored is used: a job never borrows a key from
// a home folder that happens to hold one.
func FromEnv() SignIn {
	return SignIn{APIKey: config.APIKeyFromEnv(), AuthKey: config.AuthKeyFromEnv()}
}

// Read returns the stored sign-in with the API it was made at, never the
// environment's. Both are read as one step, so a key is never paired with
// the API of a sign-in stored a moment later. apiHost is "" when none is
// recorded: an older onecli stored the sign-in. With no key stored the
// error is ErrNotSignedIn.
func (s *Store) Read() (in SignIn, apiHost string, err error) {
	if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
		return SignIn{}, "", ErrNotSignedIn
	}
	// A folder that cannot be written to (a read-only mount) has no lock
	// to take, and no writer to wait for.
	if release, err := filelock.AcquireShared(filepath.Join(s.dir, lockName)); err == nil {
		defer release()
	}
	return s.read()
}

// read is Read, for a caller that holds the lock.
func (s *Store) read() (in SignIn, apiHost string, err error) {
	for _, file := range []struct {
		name string
		into *string
	}{{apiKeyFile, &in.APIKey}, {authKeyFile, &in.AuthKey}, {deviceKeyFile, &in.DeviceKey}, {deviceFile, &in.DeviceID}, {apiHostFile, &apiHost}} {
		if *file.into, err = s.readFile(file.name); err != nil {
			return SignIn{}, "", err
		}
	}
	if in.Empty() {
		return SignIn{}, "", ErrNotSignedIn
	}
	return in, apiHost, nil
}

// readFile is the content of the file name, or "" when there is none.
func (s *Store) readFile(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("reading the %s file: %w", name, err)
	}
	// A file edited by hand may end with a line ending.
	return strings.TrimSpace(string(data)), nil
}

// lock takes the exclusive lock of the stored sign-in, waiting for it.
// It is held for file work only: never across a call to a server or the
// wait for a browser sign-in.
func (s *Store) lock() (func(), error) {
	if err := filelock.PrivateDir(s.dir); err != nil {
		return nil, fmt.Errorf("creating the credentials folder: %w", err)
	}
	release, err := filelock.Acquire(filepath.Join(s.dir, lockName))
	if err != nil {
		return nil, fmt.Errorf("locking the stored sign-in: %w", err)
	}
	return release, nil
}

// Replace stores in, made at apiHost, and returns the sign-in it replaced
// with the API that one was made at (both empty when nothing was stored).
// Reading the one and storing the other is one step, across processes
// too: of two sign-ins that finish at once, the later replaces the
// earlier and is handed it, so each sign-in replaced is seen by exactly
// one caller, which turns its keys off. A stored sign-in that cannot be
// read is replaced, and returned as empty.
//
// When storing fails the sign-in before may be gone already: it is
// returned with the error, so its keys can still be turned off.
func (s *Store) Replace(in SignIn, apiHost string) (old SignIn, oldHost string, err error) {
	release, err := s.lock()
	if err != nil {
		return SignIn{}, "", err
	}
	defer release()
	if old, oldHost, err = s.read(); err != nil {
		old, oldHost = SignIn{}, ""
	}
	return old, oldHost, s.save(in, apiHost)
}

// Remove deletes the stored sign-in and the API recorded beside it, when
// what is stored is still was: the sign-in the caller read, and has
// turned off since. With no sign-in stored any more there is nothing left
// to remove, and that is the same end. It reports false, and removes
// nothing, when another sign-in was stored meanwhile: that one is live,
// and nothing turned it off.
func (s *Store) Remove(was SignIn) (removed bool, err error) {
	release, err := s.lock()
	if err != nil {
		return false, err
	}
	defer release()
	now, _, err := s.read()
	switch {
	case errors.Is(err, ErrNotSignedIn):
	case err != nil:
		return false, err
	case now != was:
		return false, nil
	}
	// The keys go first, for the reason save gives.
	return true, s.remove(append(signInFiles, apiHostFile)...)
}

// save stores in, made at apiHost, over any sign-in stored before. Called
// with the lock held. Each file is written whole (filelock.WriteFile).
// Every key of the sign-in before goes first and the API is written
// next: a key is never there with another sign-in's API beside it.
func (s *Store) save(in SignIn, apiHost string) error {
	if err := s.remove(signInFiles...); err != nil {
		return err
	}
	for _, file := range []struct{ name, content string }{
		{apiHostFile, apiHost}, {apiKeyFile, in.APIKey}, {authKeyFile, in.AuthKey},
		{deviceKeyFile, in.DeviceKey}, {deviceFile, in.DeviceID},
	} {
		if file.content == "" && file.name != apiHostFile {
			continue
		}
		if err := s.writeFile(s.dir, file.name, []byte(file.content)); err != nil {
			return fmt.Errorf("writing the %s file: %w", file.name, err)
		}
	}
	return nil
}

// signInFiles are the files of a sign-in besides its API: a new sign-in
// and a sign-out remove all of them, the ones an older onecli wrote too,
// and the record of a sign-up the keys were made by.
var signInFiles = []string{apiKeyFile, authKeyFile, deviceKeyFile, deviceFile, oldIdentityFile, signupFile}

// remove deletes the named files. One that is not there is not an error.
func (s *Store) remove(names ...string) error {
	var errs []error
	for _, name := range names {
		if err := ownerfs.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing the %s file: %w", name, err))
		}
	}
	return errors.Join(errs...)
}
