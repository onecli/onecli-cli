package auth

import (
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

// The record is kept for its owner alone, and read back as it was.
func TestSignupRecordIsPrivateAndReadBack(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if _, ok := s.ReadSignup(); ok {
		t.Fatal("a record was read from an empty folder")
	}
	if err := s.SaveSignup(testSignup()); err != nil {
		t.Fatal(err)
	}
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
	if err := s.ForgetSignup(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ReadSignup(); ok {
		t.Fatal("the record was kept")
	}
}

// Commands that change the record at the same moment all keep their
// change, and one for another key's record changes nothing.
func TestSignupRecordChangesDoNotOverwriteEachOther(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.SaveSignup(testSignup()); err != nil {
		t.Fatal(err)
	}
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
	first := SignIn{DeviceKey: "oc_device_abc_one", DeviceID: "dev_1"}
	for name, replace := range map[string]func() error{
		"a new sign-in": func() error {
			_, _, err := s.Replace(SignIn{APIKey: "oc_key_x_two"}, "https://api.example.com")
			return err
		},
		"a sign-out": func() error { _, err := s.Remove(first); return err },
	} {
		if _, _, err := s.Replace(first, "https://api.example.com"); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveSignup(testSignup()); err != nil {
			t.Fatal(err)
		}
		if err := replace(); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.ReadSignup(); ok {
			t.Errorf("%s kept the record", name)
		}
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
