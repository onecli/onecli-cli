//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// The keys a run was given in its environment are its whole sign-in.
// When they cannot be read back after the hand-off, the run has no key:
// it never falls back to the sign-in stored on the computer, which would
// send a job's calls as whoever signed in there.
func TestKeysThatCannotBeReadBackUseNoStoredSignIn(t *testing.T) {
	bin := builtOnecli(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		writeJSON(w, 200, fixMe)
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	dir := filepath.Join(home, ".onecli", "credentials")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"api-key": testKey, "api-host": srv.URL} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(env ...string) (int, string) {
		cmd := exec.Command(bin, "whoami")
		cmd.Env = append([]string{"HOME=" + home, "ONECLI_UPDATE=off", "NO_COLOR=1"}, env...)
		var said bytes.Buffer
		cmd.Stderr = &said
		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), said.String()
		}
		if err != nil {
			t.Fatalf("whoami: %v\n%s", err, said.String())
		}
		return 0, said.String()
	}
	// The stored sign-in works by itself: the fixture is a real one.
	if code, said := run(); code != 0 || calls.Load() == 0 {
		t.Fatalf("the stored sign-in was not used: exit %d\n%s", code, said)
	}
	calls.Store(0)
	// A descriptor that is closed: the keys are lost.
	code, said := run(keyFDVar + "=99")
	if code != exitcode.AuthRequired || !strings.Contains(said, "could not be read back") ||
		!strings.Contains(said, "a stored sign-in is never used in its place") {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	if calls.Load() != 0 || strings.Contains(said, testKey) {
		t.Fatalf("the stored key was sent %d times in place of the lost one", calls.Load())
	}
}

// The browser `onecli login` opens is another process onecli starts. It
// is handed this process's environment as it is, and inherits no key.
func TestLiveNoKeyReachesTheBrowserOpener(t *testing.T) {
	bin := builtOnecli(t)
	h := ownerHarness(t)
	browserSignIn(h, signInAnswer(testKey, testAuthKey))
	const marker = "MARKER_OF_THE_PARENT=seen"
	stubs, seen := t.TempDir(), filepath.Join(t.TempDir(), "opener-env")
	// The opener of each system, found before the real one.
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\nenv > \"$OPENER_SEEN\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const heldKey, heldAuthKey = "oc_key_held_KEY456", "oc_auth_held_AUTH456"
	cmd := exec.Command(bin, "login", "--timeout", "30s")
	searchPath := stubs + string(os.PathListSeparator) + os.Getenv("PATH")
	cmd.Env = []string{
		"HOME=" + t.TempDir(), "PATH=" + searchPath, marker, "OPENER_SEEN=" + seen,
		"ONECLI_API_HOST=" + h.api.srv.URL, "ONECLI_UPDATE=off", "NO_COLOR=1",
		config.APIKeyVar + "=" + heldKey, config.AuthKeyVar + "=" + heldAuthKey,
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("login: %v\n%s", err, out)
	}
	// The opener is started and not waited for: give it a moment to write.
	var data []byte
	var err error
	for wait := 10 * time.Millisecond; wait < 5*time.Second; wait *= 2 {
		if data, err = os.ReadFile(seen); err == nil && strings.Contains(string(data), marker) {
			break
		}
		time.Sleep(wait)
	}
	if err != nil {
		t.Fatalf("the opener was not started: %v", err)
	}
	env := string(data)
	if !strings.Contains(env, marker) {
		t.Fatalf("the opener's environment was not read:\n%s", env)
	}
	for _, secret := range []string{config.APIKeyVar + "=", config.AuthKeyVar + "=", heldKey, heldAuthKey} {
		if strings.Contains(env, secret) {
			t.Fatalf("the opener was started with a key in its environment:\n%s", env)
		}
	}
}

// With no client, the placeholder file for codex is the built-in one, and
// no call is made: a run that holds no API key has nothing to read the
// newer one with.
func TestCodexStubWithNoClientIsTheBuiltInOne(t *testing.T) {
	home, _ := sessionHome(t)
	h := newHarness(t)
	maybeCreateCodexAuthStub(t.Context(), h.factory().Printer(), nil)
	data, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
	if err != nil || string(data) != codexAuthStub() {
		t.Fatalf("stub = %q, %v", data, err)
	}
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}
