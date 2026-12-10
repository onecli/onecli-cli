package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// CLIAuthSession is the answer to POST /v1/auth/cli/session: a one-time
// code and the dashboard page where a signed-in person confirms it.
type CLIAuthSession struct {
	Code    string `json:"code"`
	AuthURL string `json:"auth_url"`
}

// CLIAuthPoll is the answer to GET /v1/auth/cli/poll. Status is "pending",
// "expired" or "ok". The rest is set on "ok" only, and only on the first
// poll after the person confirmed: the server hands the key out once.
// DeviceKey is the key of this device, which the approval made or kept.
// Manages says it manages too, not only starts agent sessions.
type CLIAuthPoll struct {
	Status             string         `json:"status"`
	DeviceKey          string         `json:"device_key"`
	DeviceKeyExpiresAt string         `json:"device_key_expires_at"`
	Device             *CLIAuthDevice `json:"device"`
	Manages            bool           `json:"manages"`
	WorkspaceID        string         `json:"workspace_id"`
}

// String hides the key from %v and %s.
func (p CLIAuthPoll) String() string { return "sign-in{" + p.Status + " key:" + Hidden + "}" }

// GoString hides the key from %#v.
func (p CLIAuthPoll) GoString() string { return p.String() }

// CLIAuthDevice is this device as a sign-in names it.
type CLIAuthDevice struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CLIAuthStart is the body of POST /v1/auth/cli/session. Every field is a
// label or a hint, never a credential, and none decides access. Kind is
// which agent signs in (claude, codex, ...). UseOnly asks for a device key
// that only starts agent sessions. DeviceName names a new device.
// DeviceID is the device this one signed in as before: the server keeps
// it when it is still a device of the person who confirms, and makes
// another otherwise.
type CLIAuthStart struct {
	Kind       string `json:"kind,omitempty"`
	UseOnly    bool   `json:"use_only,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	DeviceID   string `json:"device_id,omitempty"`
}

// StartCLIAuth opens a browser login session. It needs no credentials.
func (c *Client) StartCLIAuth(ctx context.Context, in CLIAuthStart) (*CLIAuthSession, error) {
	var s CLIAuthSession
	req := request{method: http.MethodPost, path: "/v1/auth/cli/session"}
	if in != (CLIAuthStart{}) {
		req.body = in
	}
	if err := c.do(ctx, req, &s); err != nil {
		return nil, fmt.Errorf("starting browser login: %w", err)
	}
	return &s, nil
}

// PollCLIAuth asks once whether the browser login was confirmed.
func (c *Client) PollCLIAuth(ctx context.Context, code string) (*CLIAuthPoll, error) {
	var p CLIAuthPoll
	path := "/v1/auth/cli/poll?code=" + url.QueryEscape(code)
	if err := c.do(ctx, request{method: http.MethodGet, path: path}, &p); err != nil {
		return nil, fmt.Errorf("checking browser login: %w", err)
	}
	return &p, nil
}
