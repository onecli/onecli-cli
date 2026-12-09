package api

import (
	"context"
	"net/http"
	"net/url"
)

// AccessRequest is what a live session asked a person for: one more
// service (Service, or Wanted when the vault lacks it) or more time.
type AccessRequest struct {
	ID          string          `json:"id"`
	VaultID     string          `json:"vaultId"`
	SessionID   string          `json:"sessionId"`
	SessionName string          `json:"sessionName"`
	Kind        string          `json:"kind"`
	Service     *SessionService `json:"service"`
	Wanted      *string         `json:"wanted"`
	MoreSeconds *int            `json:"moreSeconds"`
	Reason      *string         `json:"reason"`
	Status      string          `json:"status"`
	URL         string          `json:"url"`
	CreatedAt   string          `json:"createdAt"`
	ExpiresAt   string          `json:"expiresAt"`
	DecidedAt   *string         `json:"decidedAt"`
}

// AccessRequests lists what sessions asked for. query filters: vault,
// session and status (with no status, every state).
func (c *Client) AccessRequests(ctx context.Context, query url.Values) ([]AccessRequest, error) {
	return listAll[AccessRequest](ctx, c, "/v2/access-requests", query)
}

// AccessRequest reads one access request.
func (c *Client) AccessRequest(ctx context.Context, id string) (AccessRequest, error) {
	var r AccessRequest
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/access-requests/" + esc(id)}, &r)
	return r, err
}

// Decision is the answer to an access request. ServiceID names the
// service to add when the request named an app or a host.
type Decision struct {
	Decision  string `json:"decision"`
	ServiceID string `json:"serviceId,omitempty"`
}

// DecideAccessRequest allows or denies an access request.
func (c *Client) DecideAccessRequest(ctx context.Context, id string, d Decision) (AccessRequest, error) {
	var r AccessRequest
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/access-requests/" + esc(id), body: d}, &r)
	return r, err
}
