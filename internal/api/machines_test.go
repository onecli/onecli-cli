package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// seen is one call a test server got.
type seen struct {
	method, uri, auth, idempotency, body string
}

// routeServer answers every call with status and answer, and records it.
func routeServer(t *testing.T, status int, answer string) (*Client, *[]seen) {
	t.Helper()
	var calls []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, seen{r.Method, r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), string(body)})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "oc_key_test"), &calls
}

const machineJSON = `{"id":"mch_1","name":"ci-runner","description":"Nightly","vaultId":"vlt_1",` +
	`"paused":true,"canChange":true,"createdAt":"2026-11-20T10:00:00Z","lastUsedAt":null,"authKeyCount":2,"liveSessionCount":3,` +
	`"createdBy":{"person":"ada@example.com","keyName":null}}`

const deviceJSON = `{"id":"dev_1","name":"ada-mbp","organization":{"id":"org_1","name":"Acme"},"agentKind":"claude",` +
	`"status":"signed_in","manages":true,"signedInAt":"2026-12-10T14:00:00.000Z","expiresAt":"2027-03-10T14:00:00.000Z",` +
	`"lastUsedAt":null,"liveSessionCount":2,"current":true,"createdAt":"2026-11-02T09:00:00.000Z"}`

func TestMachineAndDeviceRoutes(t *testing.T) {
	paused := true
	name := "new"
	for _, tc := range []struct {
		name        string
		call        func(c *Client) error
		status      int
		answer      string
		method, uri string
		body        string
		idempotent  bool
	}{
		{name: "a vault's machines", status: 200, answer: `{"data":[` + machineJSON + `],"nextCursor":null}`,
			call: func(c *Client) error {
				l, err := c.Machines(t.Context(), "vlt/1")
				if err == nil && (len(l) != 1 || l[0].AuthKeyCount != 2 || !l[0].Paused || l[0].VaultID != "vlt_1") {
					err = fmt.Errorf("machines = %+v", l)
				}
				return err
			}, method: "GET", uri: "/v2/vaults/vlt%2F1/machines?limit=100"},
		{name: "one machine", status: 200, answer: machineJSON,
			call: func(c *Client) error {
				m, err := c.Machine(t.Context(), "mch_1")
				if err == nil && (m.Name != "ci-runner" || m.LiveSessionCount != 3 || *m.CreatedBy.Person != "ada@example.com") {
					err = fmt.Errorf("machine = %+v", m)
				}
				return err
			}, method: "GET", uri: "/v2/machines/mch_1"},
		{name: "create", status: 201, answer: machineJSON,
			call: func(c *Client) error {
				_, err := c.CreateMachine(t.Context(), "vlt_1", NewMachine{Name: "ci-runner"})
				return err
			}, method: "POST", uri: "/v2/vaults/vlt_1/machines", body: `{"name":"ci-runner"}`, idempotent: true},
		{name: "pause sends only paused", status: 200, answer: machineJSON,
			call: func(c *Client) error {
				_, err := c.ChangeMachine(t.Context(), "mch_1", MachineChange{Paused: &paused})
				return err
			}, method: "PATCH", uri: "/v2/machines/mch_1", body: `{"paused":true}`},
		{name: "rename sends only the name", status: 200, answer: machineJSON,
			call: func(c *Client) error {
				_, err := c.ChangeMachine(t.Context(), "mch_1", MachineChange{Name: &name})
				return err
			}, method: "PATCH", uri: "/v2/machines/mch_1", body: `{"name":"new"}`},
		{name: "delete", status: 204,
			call:   func(c *Client) error { return c.DeleteMachine(t.Context(), "mch_1") },
			method: "DELETE", uri: "/v2/machines/mch_1"},
		{name: "auth keys", status: 200,
			answer: `{"data":[{"id":"akey_1","name":"nightly","createdAt":"2026-11-20T10:00:00Z","expiresAt":"2027-02-18T10:00:00Z","lastUsedAt":null}],"nextCursor":null}`,
			call: func(c *Client) error {
				l, err := c.AuthKeys(t.Context(), "mch_1")
				if err == nil && (len(l) != 1 || l[0].ExpiresAt != "2027-02-18T10:00:00Z") {
					err = fmt.Errorf("keys = %+v", l)
				}
				return err
			}, method: "GET", uri: "/v2/machines/mch_1/auth-keys?limit=100"},
		{name: "revoke an auth key", status: 204,
			call:   func(c *Client) error { return c.RevokeAuthKey(t.Context(), "mch_1", "akey_1", false) },
			method: "DELETE", uri: "/v2/machines/mch_1/auth-keys/akey_1"},
		{name: "revoke an auth key and end its sessions", status: 204,
			call:   func(c *Client) error { return c.RevokeAuthKey(t.Context(), "mch_1", "akey_1", true) },
			method: "DELETE", uri: "/v2/machines/mch_1/auth-keys/akey_1?endSessions=true"},
		{name: "the identity of the key that calls", status: 200,
			answer: `{"identity":{"id":"dev_1","kind":"device","name":"ada-mbp","vaultId":null},"organization":{"id":"org_1","name":"Acme","slug":"acme"},"key":{"id":"k_1","name":"onecli login","expiresAt":"2027-03-10T14:00:00.000Z"}}`,
			call: func(c *Client) error {
				s, err := c.Self(t.Context())
				if err == nil && (s.Identity.ID != "dev_1" || s.Identity.Kind != SelfKindDevice || s.Identity.VaultID != nil ||
					s.Organization.Slug != "acme" || s.Key.ExpiresAt != "2027-03-10T14:00:00.000Z") {
					err = fmt.Errorf("self = %+v", s)
				}
				return err
			}, method: "GET", uri: "/v2/identity"},
		{name: "the caller's devices", status: 200, answer: `{"data":[` + deviceJSON + `],"nextCursor":null}`,
			call: func(c *Client) error {
				l, err := c.Devices(t.Context())
				if err == nil && (len(l) != 1 || !l[0].Current || l[0].Status != DeviceSignedIn || !*l[0].Manages || l[0].Organization.Name != "Acme") {
					err = fmt.Errorf("devices = %+v", l)
				}
				return err
			}, method: "GET", uri: "/v2/me/devices?limit=100"},
		{name: "rename a device", status: 200, answer: deviceJSON,
			call:   func(c *Client) error { _, err := c.RenameDevice(t.Context(), "dev_1", "laptop"); return err },
			method: "PATCH", uri: "/v2/me/devices/dev_1", body: `{"name":"laptop"}`},
		{name: "sign a device out", status: 204,
			call:   func(c *Client) error { return c.SignOutDevice(t.Context(), "dev_1") },
			method: "DELETE", uri: "/v2/me/devices/dev_1"},
		{name: "the calling device signs itself out", status: 204,
			call:   func(c *Client) error { return c.SignOutThisDevice(t.Context()) },
			method: "DELETE", uri: "/v2/me/device"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, calls := routeServer(t, tc.status, tc.answer)
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			if len(*calls) != 1 {
				t.Fatalf("calls = %+v", *calls)
			}
			got := (*calls)[0]
			if got.method != tc.method || got.uri != tc.uri || got.body != tc.body || got.auth != "Bearer oc_key_test" ||
				(got.idempotency != "") != tc.idempotent {
				t.Fatalf("call = %+v", got)
			}
		})
	}
}

// The answer to making an auth key holds the key, once: the call carries
// no Idempotency-Key, is sent once even when the server fails, and the
// key never shows in a %v.
func TestCreateAuthKeyIsSentOnce(t *testing.T) {
	c, calls := routeServer(t, 201, `{"id":"akey_9","name":"q1","createdAt":"2026-12-01T10:00:00Z","expiresAt":"2027-03-01T10:00:00Z","lastUsedAt":null,"key":"oc_auth_SECRET"}`)
	k, err := c.CreateAuthKey(t.Context(), "mch_1", NewAuthKey{Name: "q1", ExpiresInDays: 90})
	if err != nil || k.Key != "oc_auth_SECRET" || k.ID != "akey_9" || k.ExpiresAt != "2027-03-01T10:00:00Z" {
		t.Fatalf("key = %v, %v", k.ID, err)
	}
	got := (*calls)[0]
	if got.method != "POST" || got.uri != "/v2/machines/mch_1/auth-keys" || got.body != `{"name":"q1","expiresInDays":90}` || got.idempotency != "" {
		t.Fatalf("call = %+v", got)
	}
	for _, text := range []string{fmt.Sprintf("%v", k), fmt.Sprintf("%+v", k), fmt.Sprintf("%#v", k), k.String()} {
		if strings.Contains(text, "SECRET") || !strings.Contains(text, Hidden) {
			t.Fatalf("the key shows: %s", text)
		}
	}
	// It is still JSON for the one place that prints it.
	if data, _ := json.Marshal(k); !strings.Contains(string(data), `"key":"oc_auth_SECRET"`) {
		t.Fatalf("json = %s", data)
	}

	c, calls = routeServer(t, 503, `{"error":{"code":"unavailable","message":"Later."}}`)
	if _, err := c.CreateAuthKey(t.Context(), "mch_1", NewAuthKey{Name: "q1"}); !IsStatus(err, 503) {
		t.Fatalf("err = %v", err)
	}
	if len(*calls) != 1 || (*calls)[0].body != `{"name":"q1"}` {
		t.Fatalf("a call that answers with a key was sent %d times: %+v", len(*calls), *calls)
	}
}

// The refusals of an identity carry an issue the CLI can act on.
func TestAnIdentitysRefusalCarriesItsIssue(t *testing.T) {
	for _, issue := range []string{"identity_paused", "identity_not_allowed"} {
		c, _ := routeServer(t, 403, `{"error":{"code":"forbidden","message":"No.","details":[{"issue":"`+issue+`"}]}}`)
		_, err := c.Self(t.Context())
		e, ok := errors.AsType[*APIError](err)
		if !ok || e.StatusCode != 403 || !e.HasIssue(issue) || e.HasIssue("other") {
			t.Fatalf("%s: err = %#v", issue, err)
		}
	}
}
