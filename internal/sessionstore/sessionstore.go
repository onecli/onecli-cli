// Package sessionstore keeps the short agent sessions a signed-in
// person's commands started, one per vault, so commands run back to back
// reuse one instead of starting a session each time.
//
// The sessions live in one file in the credentials folder, mode 0600,
// written whole under a temporary name and renamed. An exclusive lock on a
// file beside it is held around read, check, start and write, so commands
// started together share one session. It is held around a check of a
// session against its vault too, so those commands take turns at it.
package sessionstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/ownerfs"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

const (
	// FileName is the sessions file in the credentials folder.
	FileName = "sessions.json"
	// lockName is the file locked around a start, and around a check of a
	// session against its vault.
	lockName = "sessions.lock"
	// MinRemaining is how long a session must still last to be reused.
	MinRemaining = 5 * time.Minute
	// Implicit is the vault reference of a session whose vault nobody
	// named: the only vault the key can use.
	Implicit = "*"
)

// Key names one session: the API it came from, the id of the key that
// started it (never the key itself), and the vault's id. Sessions are filed
// by the vault's id, so its id, name and slug share one session.
type Key struct {
	API     string `json:"api"`
	TokenID string `json:"tokenId"`
	Vault   string `json:"vault"`
}

// Alias remembers which vault a reference a person typed (a name, slug or
// id, or Implicit) meant, so the next command finds the vault's session
// with no call. It is kept only while a session for that vault is.
type Alias struct {
	API     string `json:"api"`
	TokenID string `json:"tokenId"`
	Ref     string `json:"ref"`
	VaultID string `json:"vaultId"`
}

// Gateway is where the session reaches the gateway.
type Gateway struct {
	Address string `json:"address"`
	Scheme  string `json:"scheme"`
}

// Session is one agent session a sign-in started: its token for one
// vault, and what a command needs to use it without asking the server
// again.
type Session struct {
	Key
	SessionID string    `json:"sessionId"`
	VaultID   string    `json:"vaultId"`
	VaultName string    `json:"vaultName"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	Gateway   Gateway   `json:"gateway"`
	// CAPEM is the gateway's certificates, fetched when started and
	// replaced when the gateway's change (see ReplaceCA).
	CAPEM string `json:"caPem"`
	// ServicesSyncedAt is when the session was last given what its vault
	// gained: when it started, or when a command last checked.
	ServicesSyncedAt time.Time `json:"servicesSyncedAt,omitzero"`
	// SeenServices are the ids of the vault's services the session was
	// already checked against. Only a service that is not among them is
	// new to the session: one a person took out of it is, and stays out.
	// Empty until the first check when the start listed no services, and
	// for a session an older onecli stored.
	SeenServices []string `json:"seenServices,omitempty"`
}

// String hides the token from %v and %s.
func (s Session) String() string {
	return fmt.Sprintf("session{vault:%s id:%s expires:%s}", s.VaultID, s.SessionID, s.ExpiresAt.Format(time.RFC3339))
}

// GoString hides the token from %#v.
func (s Session) GoString() string { return s.String() }

// Fresh reports whether the session lasts at least MinRemaining more.
func (s Session) Fresh() bool { return s.Token != "" && time.Until(s.ExpiresAt) >= MinRemaining }

// Live reports whether the session holds a token and has not run out. One
// that is live and not fresh can still be extended.
func (s Session) Live() bool { return s.Token != "" && time.Now().Before(s.ExpiresAt) }

// Check refuses a session that is not plainly safe to use: a token
// that is not one, a gateway scheme that is not http or https, or no
// certificate. The gateway's address is checked by the run that uses
// it, which may have been given another.
func (s Session) Check() error {
	if !sessionenv.ValidToken(s.Token) {
		return errors.New("the server's answer had no agent session token that is safe to use")
	}
	if s.Gateway.Scheme != "http" && s.Gateway.Scheme != "https" {
		return errors.New("the server's answer had a gateway scheme that is not http or https")
	}
	if !sessionenv.HasCertificate([]byte(s.CAPEM)) {
		return errors.New("the gateway's certificate is not a PEM certificate")
	}
	if s.ExpiresAt.IsZero() {
		return errors.New("the server's answer had no expiry")
	}
	return nil
}

// TokenID is the id inside a key, or "" when the key does not have that
// shape. It names the key without its secret, so an identity's shared
// session is filed and found like a person's.
func TokenID(key string) string {
	for _, prefix := range validate.KeyPrefixes {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		id, _, ok := strings.Cut(rest, "_")
		if !ok {
			return ""
		}
		return id
	}
	return ""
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
	return s.read().fresh(k, "")
}

// VaultOf is the fresh session of the vault ref meant, for the key tokenID
// on api, when a command remembered which vault that was. It makes no
// network call and takes no lock.
func (s *Store) VaultOf(api, tokenID, ref string) (Session, bool) {
	f := s.read()
	for _, a := range f.Aliases {
		if a.API == api && a.TokenID == tokenID && a.Ref == ref {
			if e, ok := f.fresh(Key{API: api, TokenID: tokenID, Vault: a.VaultID}, ""); ok {
				return e, true
			}
		}
	}
	return Session{}, false
}

// Options tune Get.
type Options struct {
	// Alias is the reference the person typed for the vault, remembered
	// with the session (see Alias). "" remembers none.
	Alias string
	// Avoid is a token not to hand back: the one the gateway refused. A
	// stored session with it counts as none.
	Avoid string
}

// Get returns the fresh session for k, or the one start gives. start runs
// under an exclusive lock, after the file is read once more, so callers
// that race share the first one's session. It is handed the stored
// session that is running low but still live, to extend rather than
// start another (the zero Session with none). Sessions that expired are
// dropped when the file is written.
func (s *Store) Get(ctx context.Context, k Key, o Options, start func(context.Context, Session) (Session, error)) (Session, error) {
	f := s.read()
	if e, ok := f.fresh(k, o.Avoid); ok && f.knows(k, o.Alias) {
		return e, nil
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	f = s.read()
	e, ok := f.fresh(k, o.Avoid)
	if ok && f.knows(k, o.Alias) {
		return e, nil
	}
	if !ok {
		if e, err = start(ctx, f.live(k, o.Avoid)); err != nil {
			return Session{}, err
		}
		e.Key = k
	}
	if err := s.save(f, e, o.Alias); err != nil {
		return Session{}, err
	}
	return e, nil
}

// Drop removes k's stored session when it holds token, one the gateway
// refused. A session another command already put in its place is
// kept.
func (s *Store) Drop(ctx context.Context, k Key, token string) error {
	return s.change(ctx, func(f *file) bool {
		n := len(f.Sessions)
		f.Sessions = slices.DeleteFunc(f.Sessions, func(o Session) bool { return o.Key == k && o.Token == token })
		return len(f.Sessions) != n
	})
}

// Forget removes k's stored session whatever token it holds, and with it
// every reference remembered for its vault: the vault is gone, or no
// longer the key's.
func (s *Store) Forget(ctx context.Context, k Key) error {
	return s.change(ctx, func(f *file) bool {
		n := len(f.Sessions)
		f.Sessions = slices.DeleteFunc(f.Sessions, func(o Session) bool { return o.Key == k })
		return len(f.Sessions) != n
	})
}

// Follow runs check on k's stored session with token, and records what it
// returns: when the session was checked against the services of its
// vault, and seen as the services it has now been checked against. A nil
// seen is a check that learned nothing: what was seen before is kept. A
// zero time is no check, and nothing is recorded.
//
// check runs under the exclusive lock, after the file is read once more,
// as a start does in Get. Of callers that race, each is handed the
// session as the one before left it, so none works from what was seen
// before another's check, or records over it. check is not run when the
// session is gone or holds another token, or when ctx ends before its
// turn comes.
func (s *Store) Follow(ctx context.Context, k Key, token string, check func(Session) (at time.Time, seen []string)) error {
	return s.change(ctx, func(f *file) bool {
		i := slices.IndexFunc(f.Sessions, func(o Session) bool { return o.Key == k && o.Token == token })
		if i < 0 {
			return false
		}
		at, seen := check(f.Sessions[i])
		if at.IsZero() {
			return false
		}
		f.Sessions[i].ServicesSyncedAt = at
		if seen != nil {
			f.Sessions[i].SeenServices = seen
		}
		return true
	})
}

// ReplaceCA puts fresh in place of the gateway's certificates of k's stored
// session, when it still holds token and the certificates held: of two
// refreshes at once, the one that read later is not undone by the other.
// fresh is fetched before the call, so the lock is never held across one.
func (s *Store) ReplaceCA(ctx context.Context, k Key, token, held, fresh string) error {
	return s.change(ctx, func(f *file) bool {
		i := slices.IndexFunc(f.Sessions, func(o Session) bool {
			return o.Key == k && o.Token == token && o.CAPEM == held
		})
		if i < 0 || held == fresh {
			return false
		}
		f.Sessions[i].CAPEM = fresh
		return true
	})
}

// change reads the stored sessions, applies fn and writes them back when
// fn reports a change, all under the lock. It gives up with the context's
// error when ctx ends before the lock is its own.
func (s *Store) change(ctx context.Context, fn func(*file) bool) error {
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	f := s.read()
	if !fn(&f) {
		return nil
	}
	return s.write(f)
}

// All is every stored session that is still live. It makes no network
// call and takes no lock.
func (s *Store) All() []Session {
	return slices.DeleteFunc(s.read().Sessions, func(o Session) bool { return !o.Live() })
}

// Clear removes every stored session. None stored is not an error. It takes
// its turn on the lock, or a change that read the file before would write
// the sessions back. When ctx ends first it removes them all the same: a
// sign-out leaves no token here.
func (s *Store) Clear(ctx context.Context) error {
	if unlock, err := s.lock(ctx); err == nil {
		defer unlock()
	}
	err := ownerfs.Remove(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// file is the sessions file's content.
type file struct {
	Sessions []Session `json:"sessions"`
	Aliases  []Alias   `json:"aliases,omitempty"`
}

// fresh is the stored session for k that is still fresh and does not hold
// the token avoid.
func (f file) fresh(k Key, avoid string) (Session, bool) {
	for _, e := range f.Sessions {
		if e.Key == k && e.Fresh() && (avoid == "" || e.Token != avoid) {
			return e, true
		}
	}
	return Session{}, false
}

// live is the stored session for k that is still live and does not hold
// the token avoid, or the zero Session.
func (f file) live(k Key, avoid string) Session {
	for _, e := range f.Sessions {
		if e.Key == k && e.Live() && (avoid == "" || e.Token != avoid) {
			return e
		}
	}
	return Session{}
}

// knows reports whether ref is remembered for k's vault ("" always is).
func (f file) knows(k Key, ref string) bool {
	return ref == "" || slices.Contains(f.Aliases, Alias{API: k.API, TokenID: k.TokenID, Ref: ref, VaultID: k.Vault})
}

// read returns the stored sessions. A missing or unreadable file holds
// none: the worst case is one more session.
func (s *Store) read() file {
	data, err := os.ReadFile(s.path())
	if err != nil {
		return file{}
	}
	var f file
	if json.Unmarshal(data, &f) != nil {
		return file{}
	}
	return f
}

// save writes e in place of any session with its key, without the ones
// that expired, and remembers alias for its vault. An alias whose vault
// has no session left is dropped. Called with the lock held, with f as
// read under it.
func (s *Store) save(f file, e Session, alias string) error {
	now := time.Now()
	kept := slices.DeleteFunc(f.Sessions, func(o Session) bool {
		return o.Key == e.Key || !o.ExpiresAt.After(now)
	})
	kept = append(kept, e)
	f.Sessions = kept
	if alias != "" {
		f.Aliases = slices.DeleteFunc(f.Aliases, func(a Alias) bool {
			return a.API == e.API && a.TokenID == e.TokenID && a.Ref == alias
		})
		f.Aliases = append(f.Aliases, Alias{API: e.API, TokenID: e.TokenID, Ref: alias, VaultID: e.Vault})
	}
	return s.write(f)
}

// write stores f whole, without the aliases whose vault has no session
// left. Called with the lock held.
func (s *Store) write(f file) error {
	f.Aliases = slices.DeleteFunc(f.Aliases, func(a Alias) bool {
		return !slices.ContainsFunc(f.Sessions, func(o Session) bool {
			return o.API == a.API && o.TokenID == a.TokenID && o.Vault == a.VaultID
		})
	})
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the stored sessions: %w", err)
	}
	if err := filelock.WriteFile(s.dir, FileName, data); err != nil {
		return fmt.Errorf("writing the stored sessions: %w", err)
	}
	return nil
}

// lock takes the exclusive lock beside the sessions file. A start and a
// check of a vault call the server under it (see Get and Follow), so the
// wait for it can be long: it ends when ctx does, with the context's
// error, and a command with a time limit keeps it.
func (s *Store) lock(ctx context.Context) (func(), error) {
	if err := filelock.PrivateDir(s.dir); err != nil {
		return nil, fmt.Errorf("creating the credentials folder: %w", err)
	}
	release, err := filelock.AcquireContext(ctx, filepath.Join(s.dir, lockName))
	if err != nil {
		return nil, fmt.Errorf("locking the stored sessions: %w", err)
	}
	return release, nil
}

func (s *Store) path() string { return filepath.Join(s.dir, FileName) }
