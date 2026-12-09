package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/auth"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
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
		// status is what both revoke routes answer, and issue the reason
		// a refusal gives, if any.
		status int
		issue  string
		warned bool
		// notRevoked is keys_not_revoked: the keys that may still work.
		notRevoked string
	}{
		{name: "both keys of a plain sign-in", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"}, status: 204},
		{name: "the auth key of a use-only sign-in", in: auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"}, status: 204},
		{name: "an API key from before identities", in: auth.SignIn{APIKey: testKey}, status: 204},
		{name: "keys stored by hand are refused", in: auth.SignIn{APIKey: testKey, AuthKey: testVaultAuthKey}, status: 409},
		{name: "keys the server no longer takes", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey}, status: 401},
		{name: "a key the server refuses for good", in: auth.SignIn{AuthKey: testAuthKey}, status: 403},
		// A paused identity's key works again when the identity is turned
		// on: it was not turned off, and is named.
		{name: "the key of a paused identity", in: auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"}, status: 403, issue: wireIdentityPaused,
			warned: true, notRevoked: "auth_key"},
		{name: "a server error warns", in: auth.SignIn{APIKey: testKey, AuthKey: testAuthKey}, status: 500, warned: true, notRevoked: "api_key,auth_key"},
		{name: "a server error for an auth key alone", in: auth.SignIn{AuthKey: testAuthKey}, status: 503, warned: true, notRevoked: "auth_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey = tc.in.APIKey, tc.in.AuthKey
			storeSignIn(t, h, tc.in)
			for _, route := range []string{"DELETE /v2/me/key", "DELETE /v2/identity/auth-key"} {
				h.api.on(route, func(w http.ResponseWriter, _ *http.Request) {
					if tc.issue != "" {
						writeV2Error(w, tc.status, "forbidden", "Refused.", map[string]string{"issue": tc.issue})
						return
					}
					w.WriteHeader(tc.status)
				})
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
			// Read by an agent: what was not turned off is in the answer,
			// as a list that is empty, never absent, when all went well.
			got := h.object()
			notRevoked, isList := got["keys_not_revoked"].([]any)
			names := make([]string, len(notRevoked))
			for i, n := range notRevoked {
				names[i], _ = n.(string)
			}
			if got["status"] != "ok" || !isList || strings.Join(names, ",") != tc.notRevoked {
				t.Fatalf("logout = %s", h.stdout)
			}
			// And said to a person in one line.
			h.terminal()
			storeSignIn(t, h, tc.in)
			h.ok("logout")
			if said := strings.Contains(h.stdout.String(), "Not revoked: "+strings.ReplaceAll(tc.notRevoked, ",", ", ")+"."); said != (tc.notRevoked != "") {
				t.Fatalf("text = %s", h.stdout)
			}
			h.inTTY, h.outTTY, h.errTTY = false, false, false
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
	// It was sent nowhere, so it is still on: that is said, never passed
	// over as a clean sign-out.
	if got := fmt.Sprint(h.object()["keys_not_revoked"]); got != "[api_key]" {
		t.Fatalf("keys_not_revoked = %s", got)
	}
	if said := h.stderr.String(); !strings.Contains(said, "stored by an older onecli") || !strings.Contains(said, "Settings > API keys") {
		t.Fatalf("stderr = %s", said)
	}
	signedOut(t)
	h.mustNotContain(testKey)
}

// With no server at all the keys are removed all the same, and both are
// named as not confirmed off. A refused connection is not an answer of
// the API, so it is its own case.
func TestLogoutWithTheAPIDown(t *testing.T) {
	h := ownerHarness(t)
	in := auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"}
	h.key, h.authKey = in.APIKey, in.AuthKey
	storeSignIn(t, h, in)
	h.api.srv.Close()
	h.ok("logout")
	got := h.object()
	if got["status"] != "ok" || fmt.Sprint(got["keys_not_revoked"]) != "[api_key auth_key]" {
		t.Fatalf("logout = %s", h.stdout)
	}
	signedOut(t)
	h.mustNotContain(testKey, testAuthKey)
}

// A dry run shows the sessions it would end and the keys it would turn
// off, and does none of it.
func TestLogoutDryRunChangesNothing(t *testing.T) {
	h := ownerHarness(t)
	in := auth.SignIn{APIKey: testKey, AuthKey: testAuthKey, IdentityID: "idn_2"}
	h.key, h.authKey = in.APIKey, in.AuthKey
	storeSignIn(t, h, in)
	shareSession(t, h.api.srv.URL, testAuthKey, "ses_shared")
	h.ok("logout", "--dry-run")
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a dry run called the API: %+v", h.api.allCalls())
	}
	got := h.object()
	payload, _ := got["payload"].(map[string]any)
	if got["dry_run"] != true || fmt.Sprint(payload["keys"]) != "[api_key auth_key]" || fmt.Sprint(payload["sessions"]) != "[ses_shared]" ||
		payload["api"] != h.api.srv.URL {
		t.Fatalf("dry run = %s", h.stdout)
	}
	var paths []string
	requests, _ := payload["requests"].([]any)
	for _, r := range requests {
		req, _ := r.(map[string]any)
		paths = append(paths, fmt.Sprint(req["method"], " ", req["path"]))
	}
	if want := "DELETE /v2/agent-sessions/ses_shared,DELETE /v2/identity/auth-key,DELETE /v2/me/key"; strings.Join(paths, ",") != want {
		t.Fatalf("requests = %v, want %s", paths, want)
	}
	if stored(t, "api-key") != testKey || stored(t, "auth-key") != testAuthKey || len(sharedSessionIDs(t)) != 1 {
		t.Fatal("a dry run removed something")
	}
	h.mustNotContain(testKey, testAuthKey)
}

// shareSession files a session as the commands of the sign-in with key
// at the API apiHost share it.
func shareSession(t *testing.T, apiHost, key, id string) {
	t.Helper()
	dir, err := config.CredentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	k := sessionstore.Key{API: apiHost, TokenID: sessionstore.TokenID(key), Vault: "vlt_1"}
	_, err = sessionstore.NewStore(dir).Get(t.Context(), k, sessionstore.Options{}, func(context.Context, sessionstore.Session) (sessionstore.Session, error) {
		return sessionstore.Session{SessionID: id, VaultID: "vlt_1", Token: testRunToken, ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// sharedSessionIDs are the ids of the sessions filed on this computer.
func sharedSessionIDs(t *testing.T) []string {
	t.Helper()
	dir, err := config.CredentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range sessionstore.NewStore(dir).All() {
		ids = append(ids, s.SessionID)
	}
	return ids
}

// A session is ended at the API its key is good at and nowhere else. One
// filed under the key's id at another API is not ended: the key is never
// sent there, whatever the sessions file says, and the session is named.
func TestLogoutSendsNoKeyToASessionsOtherAPI(t *testing.T) {
	h := ownerHarness(t)
	h.key = testKey
	storeSignIn(t, h, auth.SignIn{APIKey: testKey})
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.WriteHeader(204)
	}))
	t.Cleanup(other.Close)
	shareSession(t, other.URL, testKey, "ses_elsewhere")
	h.ok("logout")
	if reached.Load() != 0 {
		t.Fatal("the key was sent to an API that did not make it")
	}
	if got := fmt.Sprint(h.object()["sessions_not_ended"]); got != "[ses_elsewhere]" {
		t.Fatalf("sessions_not_ended = %s", got)
	}
	if len(sharedSessionIDs(t)) != 0 {
		t.Fatal("logout left the sessions file")
	}
}

// A sign-in that lands while logout is turning the old keys off (another
// terminal finished 'onecli login') is live, and nothing turned it off:
// logout removes only the sign-in it read and leaves the new one whole.
// The computer is still signed in, so that is an error, with what to do.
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
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "logout")
	if !strings.Contains(e.Error, "signed in again while it signed out") || !strings.Contains(e.Error, "still signed in") ||
		!strings.Contains(e.Error, "The sign-in before it was turned off") || e.Action != "run 'onecli logout' again" {
		t.Fatalf("error = %+v", e)
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("a sign-out was printed: %s", h.stdout)
	}
	for name, want := range map[string]string{"api-key": fresh.APIKey, "auth-key": fresh.AuthKey, "identity": fresh.IdentityID, "api-host": h.api.srv.URL} {
		if stored(t, name) != want {
			t.Errorf("%s is not the new sign-in's", name)
		}
	}
	// The keys logout read were turned off, and no other.
	for route, key := range map[string]string{"DELETE /v2/me/key": old.APIKey, "DELETE /v2/identity/auth-key": old.AuthKey} {
		if c := h.api.callsTo(route); len(c) != 1 || c[0].Auth != "Bearer "+key {
			t.Fatalf("%s = %+v", route, c)
		}
	}
	h.mustNotContain(fresh.APIKey, fresh.AuthKey, testKey, testAuthKey)
}

// When the sign-in that landed meanwhile stays and the old keys could not
// be turned off either, the error says both: nothing is called off that
// is not.
func TestLogoutMeanwhileSaysKeysItCouldNotTurnOff(t *testing.T) {
	h := ownerHarness(t)
	old := auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"}
	h.key, h.authKey = "", old.AuthKey
	storeSignIn(t, h, old)
	h.api.on("DELETE /v2/identity/auth-key", func(w http.ResponseWriter, _ *http.Request) {
		storeSignIn(t, h, auth.SignIn{AuthKey: "oc_auth_fresh_KEY222", IdentityID: "idn_9"})
		w.WriteHeader(500)
	})
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "logout")
	if strings.Contains(e.Error, "was turned off") || !strings.Contains(e.Error, "did not confirm that its keys are off (auth_key)") {
		t.Fatalf("error = %+v", e)
	}
}

// Where a person turns a key off by hand is said in the dashboard's own
// labels. An API key has a Revoke button. A computer's auth key has none:
// the computer is removed.
func TestAKeyLeftOnNamesItsPlaceInTheDashboard(t *testing.T) {
	api := turnOffInDashboard([]string{apiKeyName})
	if api != "revoke the API key in the dashboard (Settings > API keys)" {
		t.Errorf("API key: %q", api)
	}
	authKey := turnOffInDashboard([]string{authKeyName})
	for _, want := range []string{"remove this computer", "Settings > API keys, under Your computers", "under the vault's Identities"} {
		if !strings.Contains(authKey, want) {
			t.Errorf("auth key: %q lacks %q", authKey, want)
		}
	}
	if strings.Contains(authKey, "revoke the API key") {
		t.Errorf("auth key: %q", authKey)
	}
	if both := turnOffInDashboard([]string{apiKeyName, authKeyName}); both != api+", and "+authKey {
		t.Errorf("both: %q", both)
	}

	// logout with an auth key it could not turn off: the warning and the
	// line for a person both say to remove the computer, and neither sends
	// them to look for a Revoke button on it.
	h := ownerHarness(t).terminal()
	h.key, h.authKey = "", testAuthKey
	storeSignIn(t, h, auth.SignIn{AuthKey: testAuthKey, IdentityID: "idn_2"})
	h.api.on("DELETE /v2/identity/auth-key", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	h.ok("logout")
	for name, text := range map[string]string{"stdout": h.stdout.String(), "stderr": h.stderr.String()} {
		if !strings.Contains(text, authKey) || strings.Contains(text, "revoke the API key") || strings.Contains(text, "Revoke it in the dashboard") {
			t.Errorf("%s = %s", name, text)
		}
	}
}
