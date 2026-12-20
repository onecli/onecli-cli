package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testSignup() Signup {
	return Signup{API: "https://api.example.com", TokenID: "abc", ClaimURL: "https://app.example.com/claim#oc_claim_SECRET",
		Code: "KTRM-DQWX", ExpiresAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC), VaultID: "vlt_u"}
}

// testSignedUp is the sign-in testSignup is the record of.
var testSignedUp = SignIn{DeviceKey: "oc_device_abc_one", DeviceID: "dev_1"}

// signUp stores testSignedUp and its record over whatever s holds.
func signUp(t *testing.T, s *Store) {
	t.Helper()
	was, _, err := s.Read()
	if err != nil && !errors.Is(err, ErrNotSignedIn) {
		t.Fatal(err)
	}
	if err := s.StoreSignup(was, testSignedUp, testSignup().API, testSignup(), func() {}); err != nil {
		t.Fatal(err)
	}
}

// The record is kept for its owner alone, and read back as it was.
func TestSignupRecordIsPrivateAndReadBack(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if _, ok := s.ReadSignup(); ok {
		t.Fatal("a record was read from an empty folder")
	}
	signUp(t, s)
	got, ok := s.ReadSignup()
	if !ok || fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", testSignup()) || got.ClaimURL != testSignup().ClaimURL || !got.ExpiresAt.Equal(testSignup().ExpiresAt) {
		t.Fatalf("read %#v, %t", got, ok)
	}
	if info, err := os.Stat(filepath.Join(dir, signupFile)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("mode %v, %v", info.Mode().Perm(), err)
	}
	if text := fmt.Sprintf("%v %+v %#v", got, got, got); strings.Contains(text, "SECRET") {
		t.Fatalf("the claim link is shown: %s", text)
	}
}

// Commands that change the record at the same moment all keep their
// change, and one for another key's record changes nothing.
func TestSignupRecordChangesDoNotOverwriteEachOther(t *testing.T) {
	s := NewStore(t.TempDir())
	signUp(t, s)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			_ = NewStore(s.dir).UpdateSignup("abc", func(r *Signup) { r.Connected = append(r.Connected, fmt.Sprint(i)) })
		})
	}
	wg.Wait()
	if err := s.UpdateSignup("other", func(r *Signup) { r.Claimed = true }); err != nil {
		t.Fatal(err)
	}
	got, _ := s.ReadSignup()
	if len(got.Connected) != 20 || got.Claimed {
		t.Fatalf("record %#v with %d changes", got, len(got.Connected))
	}
}

// The record goes with the sign-in it belongs to: a new sign-in and a
// sign-out remove it.
func TestSignupRecordGoesWithItsSignIn(t *testing.T) {
	s := NewStore(t.TempDir())
	for name, replace := range map[string]func() error{
		"a new sign-in": func() error {
			_, _, err := s.Replace(SignIn{APIKey: "oc_key_x_two"}, "https://api.example.com")
			return err
		},
		"a sign-out": func() error { _, err := s.Remove(testSignedUp); return err },
	} {
		signUp(t, s)
		if err := replace(); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.ReadSignup(); ok {
			t.Errorf("%s kept the record", name)
		}
	}
}

// A sign-up's key and its record are stored as one step, in place of the
// sign-in the caller read. Of sign-ups that finish at the same moment one
// is stored, whole, and the others are told the sign-in changed. So is
// one that read a sign-in another command replaced since.
func TestStoreSignupNeverPairsAKeyWithAnotherRecord(t *testing.T) {
	s := NewStore(t.TempDir())
	const n = 20
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			rec := testSignup()
			rec.TokenID = fmt.Sprintf("id%d", i)
			in := SignIn{DeviceKey: "oc_device_" + rec.TokenID + "_one", DeviceID: "dev_1"}
			errs[i] = NewStore(s.dir).StoreSignup(SignIn{}, in, rec.API, rec, func() {})
		})
	}
	wg.Wait()
	stored := 0
	for _, err := range errs {
		switch {
		case err == nil:
			stored++
		case !errors.Is(err, ErrSignInChanged):
			t.Fatal(err)
		}
	}
	in, _, err := s.Read()
	rec, ok := s.ReadSignup()
	if stored != 1 || err != nil || !ok || in.DeviceKey != "oc_device_"+rec.TokenID+"_one" {
		t.Fatalf("%d stored, the key %v beside the record of %q, %v", stored, in, rec.TokenID, err)
	}

	later := SignIn{APIKey: "oc_key_x_two"}
	if _, _, err := s.Replace(later, "https://two.example.com"); err != nil {
		t.Fatal(err)
	}
	ran := false
	if err := s.StoreSignup(in, testSignedUp, testSignup().API, testSignup(), func() { ran = true }); !errors.Is(err, ErrSignInChanged) || ran {
		t.Fatalf("a sign-up over a sign-in stored since: %v, and what it replaces was removed: %t", err, ran)
	}
	now, host, err := s.Read()
	if _, ok := s.ReadSignup(); ok || err != nil || now != later || host != "https://two.example.com" {
		t.Fatalf("stored %v at %q with a record %t, %v", now, host, ok, err)
	}
}

// What a sign-up removes of the sign-in before goes in the step that
// stores it: the sign-up is stored by then, and no other command can
// store a sign-in until it is done.
func TestStoreSignupRemovesWhatItReplacesInTheSameStep(t *testing.T) {
	s := NewStore(t.TempDir())
	var otherErr error
	other := make(chan struct{})
	err := s.StoreSignup(SignIn{}, testSignedUp, testSignup().API, testSignup(), func() {
		if in, _, err := s.read(); err != nil || in != testSignedUp {
			t.Errorf("stored %v when the step ran, %v", in, err)
		}
		go func() {
			defer close(other)
			_, _, otherErr = NewStore(s.dir).Replace(SignIn{APIKey: "oc_key_x_two"}, "https://two.example.com")
		}()
		select {
		case <-other:
			t.Error("another sign-in was stored while the step ran")
		case <-time.After(100 * time.Millisecond):
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if <-other; otherErr != nil {
		t.Fatal(otherErr)
	}
}

// A sign-up that cannot be stored whole leaves nothing stored: its account
// is not kept, so a key left without its device or its record would read
// as a sign-in that works nowhere. The write that fails is the device
// after the key, or the record after both.
func TestStoreSignupLeavesNothingWhenAWriteFails(t *testing.T) {
	stopped := errors.New("the disk is full")
	for _, failing := range []string{deviceFile, signupFile} {
		s := NewStore(t.TempDir())
		signUp(t, s)
		write := s.writeFile
		s.writeFile = func(dir, name string, data []byte) error {
			if name == failing {
				return stopped
			}
			return write(dir, name, data)
		}
		next := SignIn{DeviceKey: "oc_device_def_two", DeviceID: "dev_2"}
		if err := s.StoreSignup(testSignedUp, next, testSignup().API, Signup{TokenID: "def"}, func() {
			t.Errorf("%s: the step for a stored sign-up ran", failing)
		}); !errors.Is(err, stopped) {
			t.Fatalf("%s: StoreSignup = %v, want the write's error", failing, err)
		}
		if got := files(t, s.dir); len(got) != 0 {
			t.Fatalf("%s: files left: %q", failing, got)
		}
		if _, _, err := s.Read(); !errors.Is(err, ErrNotSignedIn) {
			t.Fatalf("%s: Read = %v, want no sign-in", failing, err)
		}
	}
}

// The record goes only for the sign-up it is of. A command that learns
// late that its sign-up is over leaves the record of one stored since,
// which holds that one's claim link.
func TestForgetSignupLeavesTheRecordOfAnotherSignup(t *testing.T) {
	s := NewStore(t.TempDir())
	signUp(t, s)
	if err := s.ForgetSignup("def"); err != nil {
		t.Fatal(err)
	}
	if rec, ok := s.ReadSignup(); !ok || rec.ClaimURL != testSignup().ClaimURL {
		t.Fatalf("the record of another sign-up was removed: %v, %v", rec, ok)
	}
	if err := s.ForgetSignup(testSignup().TokenID); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ReadSignup(); ok {
		t.Fatal("the record is kept")
	}
	if in, _, err := s.Read(); err != nil || in != testSignedUp {
		t.Fatalf("stored %v, %v", in, err)
	}
}

// A claim moves the key to another device: the id changes, the key does
// not, and another key stored meanwhile is left alone. With no sign-in
// stored there is nothing to move.
func TestMoveDevice(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.MoveDevice("oc_device_abc_one", "dev_p"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read(); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("a device was stored with no sign-in: %v", err)
	}
	in := SignIn{DeviceKey: "oc_device_abc_one", DeviceID: "dev_u"}
	if _, _, err := s.Replace(in, "https://api.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveDevice("oc_device_other_key", "dev_x"); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveDevice(in.DeviceKey, "dev_p"); err != nil {
		t.Fatal(err)
	}
	got, host, err := s.Read()
	if err != nil || got != (SignIn{DeviceKey: in.DeviceKey, DeviceID: "dev_p"}) || host != "https://api.example.com" {
		t.Fatalf("stored %v at %q, %v", got, host, err)
	}
}

// The key a switched claim hands over replaces the sign-up's own key
// only: with another key stored since, or the record of another
// sign-up, nothing is written and the error says the sign-in changed.
func TestReplaceSignupKeyOnlyReplacesItsOwnKey(t *testing.T) {
	const newKey, newID = "oc_auth_mch_two", "mch"
	for name, tc := range map[string]struct {
		tokenID, oldKey string
	}{
		"another key is stored":    {tokenID: "abc", oldKey: "oc_device_other_one"},
		"another sign-up's record": {tokenID: "other", oldKey: testSignedUp.DeviceKey},
	} {
		t.Run(name, func(t *testing.T) {
			s := NewStore(t.TempDir())
			signUp(t, s)
			if err := s.ReplaceSignupKey(tc.tokenID, tc.oldKey, newKey, newID); !errors.Is(err, ErrSignInChanged) {
				t.Fatalf("err = %v, want ErrSignInChanged", err)
			}
			in, host, err := s.Read()
			rec, ok := s.ReadSignup()
			if err != nil || in != testSignedUp || host != testSignup().API || !ok || rec.TokenID != "abc" {
				t.Fatalf("stored %v at %q with the record of %q (%t), %v", in, host, rec.TokenID, ok, err)
			}
		})
	}
	s := NewStore(t.TempDir())
	signUp(t, s)
	if err := s.ReplaceSignupKey("abc", testSignedUp.DeviceKey, newKey, newID); err != nil {
		t.Fatal(err)
	}
	in, _, err := s.Read()
	rec, _ := s.ReadSignup()
	if err != nil || in != (SignIn{AuthKey: newKey}) || rec.TokenID != newID {
		t.Fatalf("stored %v with the record of %q, %v", in, rec.TokenID, err)
	}
}

// The lock of a change to what the sign-up asks for is held by one
// command at a time: another waits, and gives up when its time is up.
func TestLockSignupChangeIsHeldByOne(t *testing.T) {
	s := NewStore(t.TempDir())
	release, err := s.LockSignupChange(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := NewStore(s.dir).LockSignupChange(ctx); err == nil {
		t.Fatal("a second command took the lock while the first held it")
	}
	release()
	again, err := NewStore(s.dir).LockSignupChange(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	again()
}
