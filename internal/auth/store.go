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

// Save stores key, replacing any key stored before. The file is written
// whole under a temporary name, then renamed, so it is never seen half
// written or with a looser mode.
func (s *Store) Save(key string) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating the credentials folder: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, fileName+".*")
	if err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if _, err := tmp.WriteString(key); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path()); err != nil {
		return fmt.Errorf("writing the API key file: %w", err)
	}
	return nil
}

// Delete removes the stored key. ErrAPIKeyNotFound when there is none.
func (s *Store) Delete() error {
	err := os.Remove(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return ErrAPIKeyNotFound
	}
	return err
}

func (s *Store) path() string { return filepath.Join(s.dir, fileName) }
