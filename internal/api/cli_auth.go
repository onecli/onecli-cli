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
// "expired" or "ok". The keys are set on "ok" only, and only on the first
// poll after the person confirmed: the server hands them out once. AuthKey
// is the auth key of this computer's identity, which the approval made or
// kept. APIKey is the person's API key, nil for a sign-in that asked for
// none (CLIAuthStart.UseOnly).
type CLIAuthPoll struct {
	Status           string           `json:"status"`
	APIKey           *string          `json:"api_key"`
	APIKeyExpiresAt  *string          `json:"api_key_expires_at"`
	AuthKey          string           `json:"auth_key"`
	AuthKeyExpiresAt string           `json:"auth_key_expires_at"`
	Identity         *CLIAuthIdentity `json:"identity"`
}

// String hides the keys from %v and %s.
func (p CLIAuthPoll) String() string { return "sign-in{" + p.Status + " keys:" + Hidden + "}" }

// GoString hides the keys from %#v.
func (p CLIAuthPoll) GoString() string { return p.String() }

// CLIAuthIdentity is this computer's identity as a sign-in names it.
type CLIAuthIdentity struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CLIAuthStart is the body of POST /v1/auth/cli/session. Every field is a
// label or a hint, never a credential, and none decides access. Kind is
// which agent signs in (claude, codex, ...), so the dashboard can name
// the key "Dana's Claude". UseOnly asks for no API key: the computer then
// holds its identity's auth key alone. ComputerName names a new identity.
// IdentityID is the identity this computer signed in as before: the
// server keeps it when it is still a computer of the person who confirms,
// and makes another otherwise.
type CLIAuthStart struct {
	Kind         string `json:"kind,omitempty"`
	UseOnly      bool   `json:"use_only,omitempty"`
	ComputerName string `json:"computer_name,omitempty"`
	IdentityID   string `json:"identity_id,omitempty"`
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
