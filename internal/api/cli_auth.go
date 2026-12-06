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
// "expired" or "ok". APIKey is set on "ok" only, and only on the first poll
// after the person confirmed: the server hands it out once. Permissions is
// what the key may do; an older server leaves it out.
type CLIAuthPoll struct {
	Status      string   `json:"status"`
	APIKey      string   `json:"api_key,omitempty"`
	WorkspaceID *string  `json:"workspace_id,omitempty"`
	ExpiresAt   string   `json:"expires_at,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
}

// CLIAuthStart is the body of POST /v1/auth/cli/session. Kind is which
// agent signs in (claude, codex, ...), so the dashboard can name the key
// "Dana's Claude". Empty: not sent, the server keeps it unknown. UseOnly
// asks for a key that can only use vaults (the "use" permission).
type CLIAuthStart struct {
	Kind    string `json:"kind,omitempty"`
	UseOnly bool   `json:"use_only,omitempty"`
}

// StartCLIAuth opens a browser login session. It needs no credentials.
// The kind is a label only: it never decides access.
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
