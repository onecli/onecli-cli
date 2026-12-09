// Package auth stores this computer's sign-in: the person's API key, its
// identity's auth key, or both.
package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// ErrNotSignedIn is returned when no key is stored.
var ErrNotSignedIn = errors.New("no sign-in is stored")

// The files of the credentials folder a sign-in owns.
const (
	// apiKeyFile holds the person's API key.
	apiKeyFile = "api-key"
	// authKeyFile holds the auth key of this computer's identity.
	authKeyFile = "auth-key"
	// identityFile holds that identity's id, which is not a secret: a new
	// sign-in sends it, so the computer stays one identity.
	identityFile = "identity"
	// apiHostFile holds the API the stored keys were made at: the only
	// API they are ever sent to.
	apiHostFile = "api-host"
)

// SignIn is what a computer holds to call OneCLI with: an API key (a
// person: it manages), an auth key (an identity: it starts agent
// sessions), or both. IdentityID names the identity of AuthKey when the
// sign-in recorded it.
type SignIn struct {
	APIKey     string
	AuthKey    string
	IdentityID string
}

// Empty reports whether the sign-in holds no key.
func (s SignIn) Empty() bool { return s.APIKey == "" && s.AuthKey == "" }

// String hides the keys from %v and %s.
func (s SignIn) String() string {
	return fmt.Sprintf("sign-in{api key:%t auth key:%t identity:%s}", s.APIKey != "", s.AuthKey != "", s.IdentityID)
}

// GoString hides the keys from %#v.
func (s SignIn) GoString() string { return s.String() }

// Store keeps a sign-in in one file per value, mode 0600, in a folder only
// the person can read. A key in the environment is used instead.
type Store struct {
	dir string
}

// NewStore returns the store over the credentials folder dir.
func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

// Default returns the store over this machine's credentials folder,
// ~/.onecli/credentials (credentials-dev with ONECLI_ENV=dev).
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

// Load returns the sign-in of this run: the environment's, else the
// stored one.
func (s *Store) Load() (SignIn, error) {
	if env := FromEnv(); !env.Empty() {
		return env, nil
	}
	return s.Stored()
}

// Stored returns the sign-in stored in the files, never the
// environment's: the one a new sign-in replaces.
func (s *Store) Stored() (SignIn, error) {
	var in SignIn
	for name, into := range map[string]*string{apiKeyFile: &in.APIKey, authKeyFile: &in.AuthKey, identityFile: &in.IdentityID} {
		v, err := s.read(name)
		if err != nil {
			return SignIn{}, err
		}
		*into = v
	}
	if in.Empty() {
		return SignIn{}, ErrNotSignedIn
	}
	return in, nil
}

// StoredAPIHost returns the API the stored keys were made at, or "" when
// none is recorded: nothing is stored, or an older onecli stored it.
func (s *Store) StoredAPIHost() string {
	host, _ := s.read(apiHostFile)
	return host
}

// read is the content of the file name, or "" when there is none.
func (s *Store) read(name string) (string, error) {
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

// Save stores in, made at apiHost, replacing any sign-in stored before.
// Each file is written whole under a temporary name, then renamed, so it
// is never seen half written or with a looser mode. Every key of the
// sign-in before goes first and the API is written next: a key is never
// there with another sign-in's API beside it.
func (s *Store) Save(in SignIn, apiHost string) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating the credentials folder: %w", err)
	}
	if err := s.remove(apiKeyFile, authKeyFile, identityFile); err != nil {
		return err
	}
	if err := s.write(apiHostFile, apiHost); err != nil {
		return err
	}
	for _, file := range []struct{ name, content string }{
		{apiKeyFile, in.APIKey}, {authKeyFile, in.AuthKey}, {identityFile, in.IdentityID},
	} {
		if file.content == "" {
			continue
		}
		if err := s.write(file.name, file.content); err != nil {
			return err
		}
	}
	return nil
}

// write puts content in the file name of the folder, mode 0600.
func (s *Store) write(name, content string) error {
	fail := func(err error) error { return fmt.Errorf("writing the %s file: %w", name, err) }
	tmp, err := os.CreateTemp(s.dir, name+".*")
	if err != nil {
		return fail(err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fail(err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		return fail(err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.dir, name)); err != nil {
		return fail(err)
	}
	return nil
}

// remove deletes the named files. One that is not there is not an error.
func (s *Store) remove(names ...string) error {
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing the %s file: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// Delete removes the stored sign-in and the API recorded beside it. The
// keys go first, for the reason Save gives.
func (s *Store) Delete() error {
	return s.remove(apiKeyFile, authKeyFile, identityFile, apiHostFile)
}
