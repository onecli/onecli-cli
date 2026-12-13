package cli

import (
	"cmp"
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
	for _, name := range []string{"api-key", "auth-key", "device-key", "device", "identity", "api-host"} {
		if _, err := os.Stat(storedFile(t, name)); !os.IsNotExist(err) {
			t.Errorf("logout left %s", name)
		}
	}
}

// Signing out signs the device out with its own key (DELETE /v2/me/device),
// then removes everything stored. A key the server no longer takes is
// removed all the same, and nothing about it is said. A pasted key is
// only removed, never sent to be revoked, and the answer names it.
func TestLogoutSignsTheDeviceOut(t *testing.T) {
	const warning = "could not sign out"
	for _, tc := range []struct {
		name   string
		in     auth.SignIn
		status int // what DELETE /v2/me/device answers
		warned bool
		// notRevoked is keys_not_revoked, removedOnly keys_removed_only.
		notRevoked, removedOnly string
	}{
		{name: "a device", in: auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, status: 204},
		{name: "a use-only device", in: auth.SignIn{DeviceKey: testUseOnlyDeviceKey, DeviceID: "dev_2"}, status: 204},
		{name: "a key the server no longer takes", in: auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, status: 401},
		{name: "a server error warns", in: auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}, status: 500, warned: true, notRevoked: "device_key"},
		{name: "a pasted API key", in: auth.SignIn{APIKey: testKey}, removedOnly: "api_key"},
		{name: "a pasted auth key", in: auth.SignIn{AuthKey: testVaultAuthKey}, removedOnly: "auth_key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey, h.deviceKey = tc.in.APIKey, tc.in.AuthKey, tc.in.DeviceKey
			storeSignIn(t, h, tc.in)
			if tc.status != 0 {
				h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) })
			}
			h.ok("logout")
			calls := h.api.callsTo("DELETE /v2/me/device")
			if (len(calls) == 1) != (tc.in.DeviceKey != "") || (tc.in.DeviceKey != "" && calls[0].Auth != "Bearer "+tc.in.DeviceKey) {
				t.Fatalf("sign-out calls = %+v", calls)
			}
			if tc.in.DeviceKey == "" && len(h.api.writes()) != 0 {
				t.Fatalf("a pasted key was sent to be revoked: %+v", h.api.writes())
			}
			if warned := strings.Contains(h.stderr.String(), warning); warned != tc.warned {
				t.Fatalf("warned = %v, want %v\nstderr: %s", warned, tc.warned, h.stderr)
			}
			// Read by an agent: lists that are empty, never absent, when
			// all went well.
			got := h.object()
			names := func(key string) string {
				list, isList := got[key].([]any)
				if !isList {
					t.Fatalf("%s is not a list: %s", key, h.stdout)
				}
				out := make([]string, len(list))
				for i, n := range list {
					out[i], _ = n.(string)
				}
				return strings.Join(out, ",")
			}
			if got["device_signed_out"] != (tc.in.DeviceKey != "" && tc.notRevoked == "") {
				t.Fatalf("device_signed_out = %v", got["device_signed_out"])
			}
			if got["status"] != "ok" || names("keys_not_revoked") != tc.notRevoked || names("keys_removed_only") != tc.removedOnly {
				t.Fatalf("logout = %s", h.stdout)
			}
			// And said to a person.
			h.terminal()
			storeSignIn(t, h, tc.in)
			h.ok("logout")
			if said := strings.Contains(h.stdout.String(), "Removed only, not revoked: "+tc.removedOnly); said != (tc.removedOnly != "") {
				t.Fatalf("text = %s", h.stdout)
			}
			if said := strings.Contains(h.stdout.String(), "Not signed out at OneCLI"); said != (tc.notRevoked != "") {
				t.Fatalf("text = %s", h.stdout)
			}
			h.inTTY, h.outTTY, h.errTTY = false, false, false
			signedOut(t)
			h.mustNotContain(testKey, testAuthKey, testVaultAuthKey, testDeviceKey, testUseOnlyDeviceKey)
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
// it off: only the stored device is signed out.
func TestLogoutLeavesAKeyOfTheEnvironment(t *testing.T) {
	h := ownerHarness(t)
	t.Setenv(config.AuthKeyVar, testVaultAuthKey)
	h.key, h.authKey = "", testVaultAuthKey
	storeSignIn(t, h, auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"})
	h.ok("logout")
	calls := h.api.callsTo("DELETE /v2/me/device")
	if len(calls) != 1 || calls[0].Auth != "Bearer "+testDeviceKey {
		t.Fatalf("sign-outs = %+v, want the stored key alone", calls)
	}
	signedOut(t)
}

// A device key with no API recorded beside it is sent nowhere, and it is
// removed, and said to be still on.
func TestLogoutSendsNoKeyWithNoAPIRecorded(t *testing.T) {
	h := ownerHarness(t)
	h.key = ""
	storeSignIn(t, h, auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"})
	if err := os.Remove(storedFile(t, "api-host")); err != nil {
		t.Fatal(err)
	}
	h.ok("logout")
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("the key was sent: %+v", h.api.allCalls())
	}
	if got := fmt.Sprint(h.object()["keys_not_revoked"]); got != "[device_key]" {
		t.Fatalf("keys_not_revoked = %s", got)
	}
	if said := h.stderr.String(); !strings.Contains(said, "did not record its API") || !strings.Contains(said, "onecli devices sign-out") {
		t.Fatalf("stderr = %s", said)
	}
	signedOut(t)
	h.mustNotContain(testDeviceKey)
}

// With no server at all the files are removed all the same, and the
// device key is named as not confirmed off.
func TestLogoutWithTheAPIDown(t *testing.T) {
	h := ownerHarness(t)
	in := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	h.key, h.deviceKey = "", in.DeviceKey
	storeSignIn(t, h, in)
	h.api.srv.Close()
	h.ok("logout")
	got := h.object()
	if got["status"] != "ok" || fmt.Sprint(got["keys_not_revoked"]) != "[device_key]" {
		t.Fatalf("logout = %s", h.stdout)
	}
	signedOut(t)
	h.mustNotContain(testDeviceKey)
}

// A dry run shows the sessions it would end and the device it would sign
// out, and does none of it.
func TestLogoutDryRunChangesNothing(t *testing.T) {
	h := ownerHarness(t)
	in := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	h.key, h.deviceKey = "", in.DeviceKey
	storeSignIn(t, h, in)
	shareSession(t, h.api.srv.URL, testDeviceKey, "ses_shared")
	h.ok("logout", "--dry-run")
	if len(h.api.allCalls()) != 0 {
		t.Fatalf("a dry run called the API: %+v", h.api.allCalls())
	}
	got := h.object()
	payload, _ := got["payload"].(map[string]any)
	if got["dry_run"] != true || fmt.Sprint(payload["keys"]) != "[device_key]" || fmt.Sprint(payload["sessions"]) != "[ses_shared]" ||
		payload["api"] != h.api.srv.URL {
		t.Fatalf("dry run = %s", h.stdout)
	}
	var paths []string
	requests, _ := payload["requests"].([]any)
	for _, r := range requests {
		req, _ := r.(map[string]any)
		paths = append(paths, fmt.Sprint(req["method"], " ", req["path"]))
	}
	if want := "DELETE /v2/agent-sessions/ses_shared,DELETE /v2/me/device"; strings.Join(paths, ",") != want {
		t.Fatalf("requests = %v, want %s", paths, want)
	}
	if stored(t, "device-key") != testDeviceKey || len(sharedSessionIDs(t)) != 1 {
		t.Fatal("a dry run removed something")
	}
	h.mustNotContain(testDeviceKey)
}

// shareSession files a session as the commands of the sign-in with key
// at the API apiHost share it.
func shareSession(t *testing.T, apiHost, key, id string) {
	t.Helper()
	shareSessionWithToken(t, apiHost, key, id, testRunToken)
}

// shareSessionWithToken is shareSession with the session's token filed
// as token.
func shareSessionWithToken(t *testing.T, apiHost, key, id, token string) {
	t.Helper()
	dir, err := config.CredentialsDir()
	if err != nil {
		t.Fatal(err)
	}
	k := sessionstore.Key{API: apiHost, TokenID: sessionstore.TokenID(key), Vault: "vlt_1"}
	_, err = sessionstore.NewStore(dir).Get(t.Context(), k, sessionstore.Options{}, func(context.Context, sessionstore.Session) (sessionstore.Session, error) {
		return sessionstore.Session{SessionID: id, VaultID: "vlt_1", Token: token, ExpiresAt: time.Now().Add(time.Hour)}, nil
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

// A session its starting key can no longer end (the key was revoked with
// its machine, say, which ended the session too) is asked once more with
// its own token, at the same API. A session that ends that way, or that
// the server says is over already, is not named. Any other answer is: its
// end was not confirmed. A server that fails is not a refusal of the key,
// so the token is not sent, and neither is a filed token that is not
// shaped like a session's.
func TestLogoutEndsASessionWithItsOwnToken(t *testing.T) {
	noContent := func(w http.ResponseWriter) { w.WriteHeader(204) }
	for _, tc := range []struct {
		name  string
		byKey int                         // what DELETE /v2/agent-sessions/{id} answers the starting key
		own   func(w http.ResponseWriter) // what DELETE /v2/agent-sessions/me answers the token (nil: never asked)
		// token is the session's token as filed ("": a real one).
		token string
		// notEnded is sessions_not_ended.
		notEnded string
	}{
		{name: "its key ends it", byKey: 204, notEnded: "[]"},
		{name: "its token ends it", byKey: 401, own: noContent, notEnded: "[]"},
		{name: "a key that may not end it", byKey: 403, own: noContent, notEnded: "[]"},
		{name: "it was over already", byKey: 401, notEnded: "[]",
			own: func(w http.ResponseWriter) { writeV2Error(w, 401, "session_over", "This agent session has ended.") }},
		{name: "it is paused", byKey: 401, notEnded: "[ses_1]",
			own: func(w http.ResponseWriter) { writeV2Error(w, 401, "session_paused", "This agent session is paused.") }},
		{name: "a token the server does not know", byKey: 401, notEnded: "[ses_1]",
			own: func(w http.ResponseWriter) { writeV2Error(w, 401, "unauthenticated", "Not signed in.") }},
		{name: "the token's end fails", byKey: 401, notEnded: "[ses_1]",
			own: func(w http.ResponseWriter) { writeV2Error(w, 500, "internal", "Something went wrong.") }},
		{name: "the server fails", byKey: 500, notEnded: "[ses_1]"},
		{name: "a filed token that is another kind of key", byKey: 401, token: testKey, notEnded: "[ses_1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key, h.authKey = "", testVaultAuthKey
			storeSignIn(t, h, auth.SignIn{AuthKey: testVaultAuthKey})
			token := cmp.Or(tc.token, testRunToken)
			shareSessionWithToken(t, h.api.srv.URL, testVaultAuthKey, "ses_1", token)
			h.api.on("DELETE /v2/agent-sessions/ses_1", func(w http.ResponseWriter, _ *http.Request) {
				if tc.byKey == 204 {
					w.WriteHeader(204)
					return
				}
				writeV2Error(w, tc.byKey, "refused", "Refused.")
			})
			h.api.on("DELETE /v2/agent-sessions/me", func(w http.ResponseWriter, _ *http.Request) {
				if tc.own == nil {
					t.Error("the session's token was sent")
					noContent(w)
					return
				}
				tc.own(w)
			})
			h.ok("logout")
			if c := h.api.callsTo("DELETE /v2/agent-sessions/ses_1"); len(c) != 1 || c[0].Auth != "Bearer "+testVaultAuthKey {
				t.Fatalf("ends by key = %+v", c)
			}
			if c := h.api.callsTo("DELETE /v2/agent-sessions/me"); tc.own != nil && (len(c) != 1 || c[0].Auth != "Bearer "+testRunToken) {
				t.Fatalf("ends by token = %+v", c)
			}
			if got := fmt.Sprint(h.object()["sessions_not_ended"]); got != tc.notEnded {
				t.Fatalf("sessions_not_ended = %s, want %s", got, tc.notEnded)
			}
			if len(sharedSessionIDs(t)) != 0 {
				t.Fatal("logout left the sessions file")
			}
			h.mustNotContain(testVaultAuthKey, token)
		})
	}
}

// A sign-in that lands while logout signs the device out (another
// terminal finished 'onecli login') is live, and nothing turned it off:
// logout removes only the sign-in it read and leaves the new one whole.
// The device is still signed in, so that is an error, with what to do.
func TestLogoutLeavesASignInStoredMeanwhile(t *testing.T) {
	h := ownerHarness(t)
	old := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	h.key, h.deviceKey = "", old.DeviceKey
	storeSignIn(t, h, old)
	fresh := auth.SignIn{DeviceKey: "oc_device_fresh_KEY111", DeviceID: "dev_9"}
	h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) {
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
	for name, want := range map[string]string{"device-key": fresh.DeviceKey, "device": fresh.DeviceID, "api-host": h.api.srv.URL} {
		if stored(t, name) != want {
			t.Errorf("%s is not the new sign-in's", name)
		}
	}
	if c := h.api.callsTo("DELETE /v2/me/device"); len(c) != 1 || c[0].Auth != "Bearer "+old.DeviceKey {
		t.Fatalf("sign-outs = %+v", c)
	}
	h.mustNotContain(fresh.DeviceKey, testDeviceKey)
}

// When the sign-in that landed meanwhile stays and the old device could
// not be signed out either, the error says both.
func TestLogoutMeanwhileSaysTheDeviceItCouldNotSignOut(t *testing.T) {
	h := ownerHarness(t)
	old := auth.SignIn{DeviceKey: testDeviceKey, DeviceID: "dev_1"}
	h.key, h.deviceKey = "", old.DeviceKey
	storeSignIn(t, h, old)
	h.api.on("DELETE /v2/me/device", func(w http.ResponseWriter, _ *http.Request) {
		storeSignIn(t, h, auth.SignIn{DeviceKey: "oc_device_fresh_KEY111", DeviceID: "dev_9"})
		w.WriteHeader(500)
	})
	e := h.fails(exitcode.CodeConflict, exitcode.Conflict, "logout")
	if strings.Contains(e.Error, "was turned off") || !strings.Contains(e.Error, "did not confirm that its device is signed out") {
		t.Fatalf("error = %+v", e)
	}
}

// How a person turns a key off by hand: each kind its own way.
func TestAKeyLeftOnSaysHowToTurnItOff(t *testing.T) {
	for name, want := range map[string]string{
		deviceKeyName: "onecli devices sign-out <device>",
		apiKeyName:    "revoke the API key in the dashboard (Settings > API keys)",
		authKeyName:   "onecli machines keys revoke",
	} {
		if got := turnOffInDashboard([]string{name}); !strings.Contains(got, want) {
			t.Errorf("%s: %q lacks %q", name, got, want)
		}
	}
}
