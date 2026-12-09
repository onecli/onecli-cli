// Package auth stores the person's API key on this machine.
package auth

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// ErrAPIKeyNotFound is returned when no API key is stored.
var ErrAPIKeyNotFound = errors.New("API key not found")

// fileName is the key's file in the credentials folder.
const fileName = "api-key"

// apiFileName is the file, beside the key's, that holds the API the
// stored key was made at: the only API it is ever sent to.
const apiFileName = "api-host"

// Store keeps the API key in one file, mode 0600, in a folder only the
// person can read. ONECLI_API_KEY, when set, is used instead.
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

// Load returns the API key: ONECLI_API_KEY, else the stored one.
func (s *Store) Load() (string, error) {
	if v := config.APIKeyFromEnv(); v != "" {
		return v, nil
	}
	return s.Stored()
}

// Stored returns the key stored in the file, never ONECLI_API_KEY: the one
// a new sign-in replaces.
func (s *Store) Stored() (string, error) {
	data, err := os.ReadFile(s.path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrAPIKeyNotFound
		}
		return "", fmt.Errorf("reading the API key file: %w", err)
	}
	// A file edited by hand may end with a line ending.
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", ErrAPIKeyNotFound
	}
	return key, nil
}

// StoredAPIHost returns the API the stored key was made at, or "" when
// none is recorded: no key is stored, or an older onecli stored it.
func (s *Store) StoredAPIHost() string {
	data, err := os.ReadFile(filepath.Join(s.dir, apiFileName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// Save stores key, made at apiHost, replacing any key stored before. Each
// file is written whole under a temporary name, then renamed, so it is
// never seen half written or with a looser mode. The API is written
// first: a key is never there with another key's API beside it.
func (s *Store) Save(key, apiHost string) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating the credentials folder: %w", err)
	}
	// The old key goes before the API changes, for the same reason.
	if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if err := s.write(apiFileName, apiHost); err != nil {
		return err
	}
	return s.write(fileName, key)
}

// write puts content in the file name of the folder, mode 0600.
func (s *Store) write(name, content string) error {
	tmp, err := os.CreateTemp(s.dir, name+".*")
	if err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.dir, name)); err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	return nil
}

// Delete removes the stored key and the API recorded beside it.
// ErrAPIKeyNotFound when there is no key.
func (s *Store) Delete() error {
	err := os.Remove(s.path())
	if rerr := os.Remove(filepath.Join(s.dir, apiFileName)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && err == nil {
		err = rerr
	}
	if errors.Is(err, os.ErrNotExist) {
		return ErrAPIKeyNotFound
	}
	return err
}

func (s *Store) path() string { return filepath.Join(s.dir, fileName) }
