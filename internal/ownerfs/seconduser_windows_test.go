//go:build windows

package ownerfs_test

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// secondUserVar lets the test below make a local Windows account, and
// remove it again. Only a throwaway machine should set it to 1, as the CI
// workflow does. It needs an administrator.
const secondUserVar = "ONECLI_TEST_SECOND_USER"

func icacls(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("icacls", args...).CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v: %s", err, out)
	}
}

// secondUser makes a local account that is in no group but Users, and
// returns a token to act as it.
func secondUser(t *testing.T) windows.Token {
	t.Helper()
	name := "oc-test-" + rand.Text()[:8]
	// 14 characters: net user asks a question for a longer one.
	password := "aA1!" + rand.Text()[:10]
	// The command is not shown on failure: it holds the password.
	if out, err := exec.Command("net", "user", name, password, "/add").CombinedOutput(); err != nil {
		t.Fatalf("making a local account: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("net", "user", name, "/delete").CombinedOutput(); err != nil {
			t.Errorf("removing the local account %s: %v: %s", name, err, out)
		}
	})
	var args [3]*uint16
	for i, s := range []string{name, ".", password} {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			t.Fatal(err)
		}
		args[i] = p
	}
	const (
		logonNetwork    = 3 // gives a token a thread can take on
		providerDefault = 0
	)
	var token windows.Token
	ok, _, err := windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW").Call(
		uintptr(unsafe.Pointer(args[0])), uintptr(unsafe.Pointer(args[1])), uintptr(unsafe.Pointer(args[2])),
		logonNetwork, providerDefault, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		t.Fatalf("signing in as the local account: %v", err)
	}
	t.Cleanup(func() { _ = token.Close() })
	return token
}

// as runs do with the rights of token.
func as(t *testing.T, token windows.Token, do func()) {
	t.Helper()
	runtime.LockOSThread()
	if err := windows.SetThreadToken(nil, token); err != nil {
		runtime.UnlockOSThread()
		t.Fatalf("acting as the local account: %v", err)
	}
	defer func() {
		// A thread that cannot be given back stays locked, and ends with
		// this goroutine.
		if err := windows.RevertToSelf(); err != nil {
			t.Errorf("acting as this user again: %v", err)
			return
		}
		runtime.UnlockOSThread()
	}()
	do()
}

// Another user of the machine cannot read the sign-in, the sessions or
// agent.env, nor add a file beside them. The values are made up.
func TestASecondUserCannotReadAToken(t *testing.T) {
	if os.Getenv(secondUserVar) != "1" {
		t.Skip(secondUserVar + " is not 1: this test makes a local Windows account")
	}
	base := t.TempDir()
	// The account can read and write here, so only what onecli sets on its
	// own folders and files keeps it out.
	icacls(t, base, "/grant", "*S-1-1-0:(OI)(CI)M")
	control := filepath.Join(base, "control")
	if err := os.WriteFile(control, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	creds, envDir := filepath.Join(base, "credentials"), filepath.Join(base, "onecli")
	in := auth.SignIn{DeviceKey: "oc_device_test_NOTAKEY", DeviceID: "dev_1"}
	if _, _, err := auth.NewStore(creds).Replace(in, "https://api.example.test"); err != nil {
		t.Fatal(err)
	}
	key := sessionstore.Key{API: "https://api.example.test", TokenID: "tok1", Vault: "Team"}
	if _, err := sessionstore.NewStore(creds).Get(t.Context(), key, sessionstore.Options{},
		func(context.Context, sessionstore.Session) (sessionstore.Session, error) {
			return sessionstore.Session{Token: "oc_agent_NOTATOKEN", VaultID: "vlt_1", ExpiresAt: time.Now().Add(time.Hour)}, nil
		}); err != nil {
		t.Fatal(err)
	}
	envFile, err := sessionenv.Write(envDir, sessionenv.Settings{
		Token: "oc_agent_NOTATOKEN", Scheme: "http", Address: "gateway.example.test:10255",
		CAFile: filepath.Join(envDir, sessionenv.CAFileName), BundleFile: filepath.Join(envDir, sessionenv.CABundleFileName),
	})
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{filepath.Join(creds, "device-key"), filepath.Join(creds, sessionstore.FileName), envFile}
	token := secondUser(t)

	refused := func(what string, err error) {
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Errorf("%s: %v, want access denied", what, err)
		}
	}
	tryAll := func() {
		as(t, token, func() {
			if _, err := os.ReadFile(control); err != nil {
				t.Errorf("the account cannot read an open file, so this proves nothing: %v", err)
			}
			for _, path := range secrets {
				_, err := os.ReadFile(path)
				refused("reading "+filepath.Base(path), err)
				f, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err == nil {
					_ = f.Close()
				}
				refused("writing "+filepath.Base(path), err)
			}
		})
	}
	tryAll()
	as(t, token, func() {
		for _, dir := range []string{creds, envDir} {
			refused("adding a file to "+filepath.Base(dir), os.WriteFile(filepath.Join(dir, "planted"), []byte("x"), 0o600))
		}
	})

	// With the folders open for reading the files stay closed: their own
	// list protects them too.
	for _, dir := range []string{creds, envDir} {
		icacls(t, dir, "/grant", "*S-1-1-0:(OI)(CI)RX")
	}
	tryAll()
}
