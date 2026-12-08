package api

import (
	"context"
	"net/http"
)

// Me is the signed-in person, and their organizations.
type Me struct {
	User          MeUser           `json:"user"`
	Organizations []MeOrganization `json:"organizations"`
	ActiveOrgID   *string          `json:"activeOrganizationId"`
}

// MeUser is the person.
type MeUser struct {
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
}

// MeOrganization is one organization the person is a member of.
type MeOrganization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Role string `json:"role"`
}

// WhoAmI reads the person the key belongs to: GET /v2/me.
func (c *Client) WhoAmI(ctx context.Context) (Me, error) {
	var me Me
	err := c.do(ctx, request{method: http.MethodGet, path: "/v2/me"}, &me)
	return me, err
}
