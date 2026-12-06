// Package vaultsession keeps the short-lived vault sessions a signed-in
// person's key was exchanged for, so commands run back to back reuse one
// instead of asking the server each time.
//
// The sessions live in one file in the credentials folder, mode 0600,
// written whole under a temporary name and renamed. An exclusive lock on a
// file beside it is held around read, check, mint and write, so commands
// started together share one mint.
package vaultsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
)

const (
	// FileName is the sessions file in the credentials folder.
	FileName = "sessions.json"
	// lockName is the file locked around a mint.
	lockName = "sessions.lock"
	// MinRemaining is how long a session must still last to be reused.
	MinRemaining = 5 * time.Minute
	// Implicit is the vault reference of a session whose vault nobody
	// named: the only vault the key can use.
	Implicit = "*"
)

// Key names one session: the API it came from, the id of the key that
// minted it (never the key itself), and the vault as the person named it.
type Key struct {
	API     string `json:"api"`
	TokenID string `json:"tokenId"`
	Vault   string `json:"vault"`
}

// Gateway is where the session reaches the gateway.
type Gateway struct {
	Address string `json:"address"`
	Scheme  string `json:"scheme"`
}

// Session is one vault session: an agent credential for one vault, and
// what a command needs to use it without asking the server again.
type Session struct {
	Key
	AgentID    string    `json:"agentId"`
	VaultID    string    `json:"vaultId"`
	VaultName  string    `json:"vaultName"`
	Credential string    `json:"credential"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Gateway    Gateway   `json:"gateway"`
	// CAPEM is the gateway's certificate, fetched once when minted.
	CAPEM string `json:"caPem"`
}

// String hides the credential from %v and %s.
func (s Session) String() string {
	return fmt.Sprintf("session{vault:%s agent:%s expires:%s}", s.VaultID, s.AgentID, s.ExpiresAt.Format(time.RFC3339))
}

// GoString hides the credential from %#v.
func (s Session) GoString() string { return s.String() }

// Fresh reports whether the session lasts at least MinRemaining more.
func (s Session) Fresh() bool { return time.Until(s.ExpiresAt) >= MinRemaining }

// Check refuses a session that is not plainly safe to use: a credential
// that is not one, a gateway that is not http(s) host:port, or no
// certificate.
func (s Session) Check() error {
	if !agentenv.ValidCredential(s.Credential) {
		return errors.New("the server's answer had no agent credential that is safe to use")
	}
	if s.Gateway.Scheme != "http" && s.Gateway.Scheme != "https" {
		return errors.New("the server's answer had a gateway scheme that is not http or https")
	}
	if host, port, err := net.SplitHostPort(s.Gateway.Address); err != nil || host == "" || port == "" ||
		strings.ContainsAny(s.Gateway.Address, "/@ \t\r\n") {
		return errors.New("the server's answer had a gateway address that is not host:port")
	}
	if !agentenv.HasCertificate([]byte(s.CAPEM)) {
		return errors.New("the gateway's certificate is not a PEM certificate")
	}
	if s.ExpiresAt.IsZero() {
		return errors.New("the server's answer had no expiry")
	}
	return nil
}

// TokenID is the id inside a key, oc_key_<id>_<secret>, or "" when the
// key does not have that shape. It names the key without its secret.
func TokenID(key string) string {
	rest, ok := strings.CutPrefix(key, "oc_key_")
	if !ok {
		return ""
	}
	id, _, ok := strings.Cut(rest, "_")
	if !ok {
		return ""
	}
	return id
}

// Store is the sessions file in one folder.
type Store struct {
	dir string
}

// NewStore returns the store over the credentials folder dir.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// Lookup returns the session for k when one is stored and still fresh.
// It makes no network call and takes no lock.
func (s *Store) Lookup(k Key) (Session, bool) {
	for _, e := range s.read() {
		if e.Key == k && e.Fresh() {
			return e, true
		}
	}
	return Session{}, false
}

// Get returns the fresh session for k, or one mint makes. The mint runs
// under an exclusive lock, after the file is read once more, so callers
// that race share the first one's session. Sessions that expired are
// dropped when the file is written.
func (s *Store) Get(ctx context.Context, k Key, mint func(context.Context) (Session, error)) (Session, error) {
	if e, ok := s.Lookup(k); ok {
		return e, nil
	}
	unlock, err := s.lock()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	if e, ok := s.Lookup(k); ok {
		return e, nil
	}
	e, err := mint(ctx)
	if err != nil {
		return Session{}, err
	}
	e.Key = k
	if err := s.save(e); err != nil {
		return Session{}, err
	}
	return e, nil
}

// Clear removes every stored session. None stored is not an error.
func (s *Store) Clear() error {
	err := os.Remove(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// read returns the stored sessions. A missing or unreadable file holds
// none: the worst case is one more mint.
func (s *Store) read() []Session {
	data, err := os.ReadFile(s.path())
	if err != nil {
		return nil
	}
	var file struct {
		Sessions []Session `json:"sessions"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	return file.Sessions
}

// save writes e in place of any session with its key, without the ones
// that expired. Called with the lock held.
func (s *Store) save(e Session) error {
	now := time.Now()
	kept := slices.DeleteFunc(s.read(), func(o Session) bool {
		return o.Key == e.Key || !o.ExpiresAt.After(now)
	})
	data, err := json.MarshalIndent(struct {
		Sessions []Session `json:"sessions"`
	}{append(kept, e)}, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the vault sessions: %w", err)
	}
	return writeFile(s.dir, FileName, data)
}

// lock takes the exclusive lock beside the sessions file, waiting for it.
func (s *Store) lock() (func(), error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating the credentials folder: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.dir, lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("locking the vault sessions: %w", err)
	}
	if err := lockFile(f); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("locking the vault sessions: %w", err)
	}
	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

func (s *Store) path() string { return filepath.Join(s.dir, FileName) }

// writeFile writes name in dir whole, mode 0600, under a temporary name
// then renamed, so it is never seen half written or with a looser mode.
func writeFile(dir, name string, data []byte) error {
	tmp, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return fmt.Errorf("writing the vault sessions: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the vault sessions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing the vault sessions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing the vault sessions: %w", err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("writing the vault sessions: %w", err)
	}
	return nil
}
