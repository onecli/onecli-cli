package cli

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
)

// signedOut fails the test when anything of a sign-in is still stored.
func signedOut(t *testing.T) {
	t.Helper()
	for _, name := range []string{"api-key", "auth-key", "identity", "api-host"} {
		if _, err := os.Stat(storedFile(t, name)); !os.IsNotExist(err) {
			t.Errorf("logout left %s", name)
		}
	}
}

// Signing out turns off the stored keys onecli login made, each with
// itself, then removes everything stored. A key the server will not turn
// off (one stored by hand, or one already dead) is removed all the same,
// and nothing about it is said. Only a failure the person can act on is a
// warning.
func TestLogoutTurnsOffTheKeysLoginMade(t *testing.T) {
	const warning = "could not revoke"
	for _, tc := range []struct {
		name string
		in   auth.SignIn
		// status is what both revoke routes answer.
		status int
		warned bool
	}{
		{name: "both keys of a plain sign-in", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"}, status: 204},
		{name: "the auth key of a use-only sign-in", in: auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"}, status: 204},
		{name: "an API key from before identities", in: auth.SignIn{APIKey: testKey}, status: 204},
		{name: "keys stored by hand are refused", in: auth.SignIn{APIKey: testKey, AuthKey: testVaultAuthKey}, status: 409},
		{name: "keys the server no longer takes", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey}, status: 401},
		{name: "keys of a paused identity", in: auth.SignIn{AuthKey: testAuthKey}, status: 403},
		{name: "a server error warns", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey}, status: 500, warned: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey = tc.in.APIKey, tc.in.AuthKey
			storeSignIn(t, h, tc.in)
			for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
				h.api.on(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) })
			}
			h.ok("logout")
			for route, key := range map[string]string{"DELETE /v2/me/key": tc.in.APIKey, "DELETE /v2/identity/auth-key": tc.in.AuthKey} {
				calls := h.api.callsTo(route)
				if (len(calls) == 1) != (key != "") || (key != "" && calls[0].Auth != "Bearer "+key) {
					t.Fatalf("%s calls = %+v, want one with the stored key: %v", route, calls, key != "")
				}
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned != tc.warned {
				t.Fatalf("warned = %v, want %v\nstderr: %s", warned, tc.warned, h.stderr)
			}
			if got := h.object(); got["status"] != "ok" {
				t.Fatalf("logout = %s", h.stdout)
			}
			signedOut(t)
			h.mustNotContain(testKey, testAuthKey, testVaultAuthKey)
		})
	}
}

// Nothing stored is not an error, and no call is made.
func TestLogoutWithNothingStored(t *testing.T) {
	h := ownerHarness(t)
	h.key = ""
	h.ok("logout")
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("calls = %+v", h.api.allCalls())
	}
}

// A key the environment holds is not stored, so signing out does not turn
// it off: only what is stored is.
func TestLogoutLeavesAKeyOfTheEnvironment(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv(config.AuthKeyVar, testVaultAuthKey)
	h.key, h.authKey = "", testVaultAuthKey
	storeSignIn(t, h, auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"})
	h.ok("logout")
	calls := h.api.callsTo("DELETE /v2/identity/auth-key")
	if len(calls) != 1 || calls[0].Auth != "Bearer "+testAuthKey {
		t.Fatalf("revokes = %+v, want the stored key alone", calls)
	}
	signedOut(t)
}

// A sign-in an older onecli stored names no API: its key is sent nowhere,
// and it is removed.
func TestLogoutSendsNoKeyWithNoAPIRecorded(t *testing.T) {
	h := ownerHarness(t)
	h.key = ""
	storeSignIn(t, h, auth.SignIn{APIKey: testKey})
	if err := os.Remove(storedFile(t, "api-host")); err != nil {
		t.Fatal(err)
	}
	h.ok("logout")
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("the key was sent: %+v", h.api.allCalls())
	}
	signedOut(t)
}

// A sign-in that lands while logout is turning the old keys off (another
// terminal finished 'onecli login') is live, and nothing turned it off:
// logout removes only the sign-in it read, leaves the new one whole, and
// says so.
func TestLogoutLeavesASignInStoredMeanwhile(t *testing.T) {
	h := ownerHarness(t)
	old := auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"}
	h.key, h.authKey = old.APIKey, old.AuthKey
	storeSignIn(t, h, old)
	fresh := auth.SignIn{APIKey: "oc_key_fresh_KEY111", AuthKey: "oc_auth_fresh_KEY222", IdentityID: "idn_9"}
	h.api.on("DELETE /v2/identity/auth-key", func(w http.ResponseWriter, _ *http.Request) {
		storeSignIn(t, h, fresh)
		w.WriteHeader(204)
	})
	h.ok("logout")
	for name, want := range map[string]string{"api-key": fresh.APIKey, "auth-key": fresh.AuthKey, "identity": fresh.IdentityID, "api-host": h.api.srv.URL} {
		if stored(t, name) != want {
			t.Errorf("%s is not the new sign-in's", name)
		}
	}
	if !strings.Contains(h.stderr.String(), "signed in again while it signed out") {
		t.Fatalf("stderr = %s", h.stderr)
	}
	// The keys logout read were turned off, and no other.
	for route, key := range map[string]string{"DELETE /v2/me/key": old.APIKey, "DELETE /v2/identity/auth-key": old.AuthKey} {
		if c := h.api.callsTo(route); len(c) != 1 || c[0].Auth != "Bearer "+key {
			t.Fatalf("%s = %+v", route, c)
		}
	}
	h.mustNotContain(fresh.APIKey, fresh.AuthKey, testKey, testAuthKey)
}
