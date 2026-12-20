package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/filelock"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// signupFile holds what this machine keeps of the sign-up it made with
// 'onecli signup'. It goes with the sign-in: a new sign-in and a sign-out
// remove it.
const signupFile = "signup.json"

// Signup is this machine's own record of the account it signed up for.
// The server forgets an unclaimed account at its end, so the record is
// what says afterwards that there was one. ClaimURL is a secret: it is
// what the agent hands to its person, and nobody else.
type Signup struct {
	// API and TokenID say whose record this is: the API the account was
	// made at, and the id inside its key (never the key).
	API     string `json:"api"`
	TokenID string `json:"tokenId"`
	// Computer is whose computer the agent said this is: person or agent.
	Computer string `json:"computer,omitempty"`

	ClaimURL  string    `json:"claimUrl"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
	// VaultID is the vault the key worked in when the record was last
	// written: the unclaimed account's until the claim is learned.
	VaultID string `json:"vaultId"`
	// Claimed says the claim was learned: the device and the vault stored
	// here are the person's.
	Claimed bool `json:"claimed,omitempty"`

	// Said is the state the agent was last told, and SaidAt when. A
	// state is told once, then at most every half hour until the claim.
	Said   string    `json:"said,omitempty"`
	SaidAt time.Time `json:"saidAt,omitzero"`
	// Connected are the asked services the agent was told are connected.
	Connected []string `json:"connected,omitempty"`
}

// String hides the claim link from %v and %s.
func (s Signup) String() string {
	return fmt.Sprintf("sign-up{key:%s said:%s claimed:%t}", s.TokenID, s.Said, s.Claimed)
}

// GoString hides the claim link from %#v.
func (s Signup) GoString() string { return s.String() }

// ReadSignup returns the stored record of a sign-up, if there is one that
// can be read. The file is written whole, so no lock is taken.
func (s *Store) ReadSignup() (Signup, bool) {
	data, err := s.readFile(signupFile)
	if err != nil || data == "" {
		return Signup{}, false
	}
	var rec Signup
	if json.Unmarshal([]byte(data), &rec) != nil {
		return Signup{}, false
	}
	return rec, true
}

// ErrSignInChanged is returned when the stored sign-in is no longer the
// one the caller read: another command stored or removed one meanwhile.
var ErrSignInChanged = errors.New("the stored sign-in changed")

// StoreSignup stores the sign-in in that a sign-up made at apiHost, with
// its record rec, in place of the sign-in was: the one the caller read
// before it asked the server, empty for none. The check and both writes
// are one step, across processes too, so a key is never stored beside
// the record of another sign-up. When what is stored is no longer was,
// nothing is written and the error is ErrSignInChanged: that sign-in is
// live, and is not this caller's to replace.
//
// replaced runs once both are written, in the same step: it removes what
// was saved for the sign-in before, and must not remove what a command
// saves for a sign-in stored after this one. It does file work only.
//
// When a write fails nothing stays stored, the sign-in before neither:
// what was written goes in the same step. The caller does not keep the
// account, and a key left here would read as a sign-in that works nowhere.
func (s *Store) StoreSignup(was, in SignIn, apiHost string, rec Signup, replaced func()) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	now, _, err := s.read()
	switch {
	case err != nil && !errors.Is(err, ErrNotSignedIn):
		return err
	case now != was:
		return ErrSignInChanged
	}
	if err = s.save(in, apiHost); err == nil {
		err = s.writeSignup(rec)
	}
	if err != nil {
		return errors.Join(err, s.remove(append(signInFiles, apiHostFile)...))
	}
	replaced()
	return nil
}

// UpdateSignup changes the stored record of the sign-up whose key has the
// id tokenID. Reading it and writing it back is one step, across
// processes too: two commands that change it at once both keep their
// change. With no such record stored, nothing is written and change does
// not run: a sign-in stored since replaced it. So change may also save,
// with file work only, what belongs to this sign-up alone.
func (s *Store) UpdateSignup(tokenID string, change func(*Signup)) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	rec, ok := s.ReadSignup()
	if !ok || rec.TokenID != tokenID {
		return nil
	}
	change(&rec)
	return s.writeSignup(rec)
}

// ForgetSignup removes the stored record of the sign-up whose key has the
// id tokenID. The sign-in stays. The record of a sign-up stored since is
// left: it holds that one's claim link.
func (s *Store) ForgetSignup(tokenID string) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	if rec, ok := s.ReadSignup(); !ok || rec.TokenID != tokenID {
		return nil
	}
	return s.remove(signupFile)
}

// writeSignup writes the record whole. Called with the lock held.
func (s *Store) writeSignup(rec Signup) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the %s file: %w", signupFile, err)
	}
	if err := s.writeFile(s.dir, signupFile, data); err != nil {
		return fmt.Errorf("writing the %s file: %w", signupFile, err)
	}
	return nil
}

// MoveDevice records that the device key key now belongs to the device
// id: a claim moved it to a device of the person who claimed. With no
// sign-in stored, or another key stored meanwhile, nothing is written.
func (s *Store) MoveDevice(key, id string) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	in, _, err := s.read()
	switch {
	case errors.Is(err, ErrNotSignedIn):
		return nil
	case err != nil:
		return err
	case in.DeviceKey != key || in.DeviceID == id:
		return nil
	}
	if err := s.writeFile(s.dir, deviceFile, []byte(id)); err != nil {
		return fmt.Errorf("writing the %s file: %w", deviceFile, err)
	}
	return nil
}

// SignInOf is the sign-in that holds key alone: in the device-key file
// for a device key, in the auth-key file for a machine's auth key.
func SignInOf(key string) SignIn {
	if strings.HasPrefix(key, validate.AuthKeyPrefix) {
		return SignIn{AuthKey: key}
	}
	return SignIn{DeviceKey: key}
}

// ReplaceSignupKey stores newKey in place of oldKey, the key of the
// sign-up whose record has the id tokenID: the person chose the other
// kind at the claim, and the server handed the key of that kind. The key
// goes in its own file (see SignInOf), the old one and its device id go,
// and the record is kept under the new key's id, newTokenID. Checking
// what is stored and writing are one step, across processes too. When
// the stored sign-in no longer holds oldKey, or the record is another
// sign-up's, nothing is written and the error is ErrSignInChanged.
func (s *Store) ReplaceSignupKey(tokenID, oldKey, newKey, newTokenID string) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()
	in, apiHost, err := s.read()
	if err != nil {
		return err
	}
	rec, ok := s.ReadSignup()
	if (in.DeviceKey != oldKey && in.AuthKey != oldKey) || !ok || rec.TokenID != tokenID {
		return ErrSignInChanged
	}
	rec.TokenID = newTokenID
	if err := s.save(SignInOf(newKey), apiHost); err != nil {
		return err
	}
	return s.writeSignup(rec)
}

// signupChangeLock is the lock a change made of what the sign-up asks
// for is held under, apart from the sign-in's own lock.
const signupChangeLock = "signup-change.lock"

// LockSignupChange takes the lock that makes reading what the sign-up
// asks for and sending the longer list one step across commands: of two
// commands that each add a service at once, the later reads the list
// with the earlier's service in it. It is held across the calls to the
// server, so it is a lock of its own and waits only until ctx ends.
func (s *Store) LockSignupChange(ctx context.Context) (func(), error) {
	if err := filelock.PrivateDir(s.dir); err != nil {
		return nil, fmt.Errorf("creating the credentials folder: %w", err)
	}
	release, err := filelock.AcquireContext(ctx, filepath.Join(s.dir, signupChangeLock))
	if err != nil {
		return nil, fmt.Errorf("waiting for another command that changes the sign-up: %w", err)
	}
	return release, nil
}

// signupKeyLock is the lock the exchange of a sign-up's key for the one
// of the kind chosen at the claim is held under.
const signupKeyLock = "signup-key.lock"

// LockSignupKey takes the lock that makes collecting a sign-up's new key
// and storing it one step across commands: the server hands the key
// once, and the old one stops working. It is held across the call to the
// server, so it is a lock of its own and waits only until ctx ends.
func (s *Store) LockSignupKey(ctx context.Context) (func(), error) {
	if err := filelock.PrivateDir(s.dir); err != nil {
		return nil, fmt.Errorf("creating the credentials folder: %w", err)
	}
	release, err := filelock.AcquireContext(ctx, filepath.Join(s.dir, signupKeyLock))
	if err != nil {
		return nil, fmt.Errorf("waiting for another command that stores this sign-up's new key: %w", err)
	}
	return release, nil
}
