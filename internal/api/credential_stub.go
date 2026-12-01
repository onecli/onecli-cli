package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// CredentialStub is a placeholder credential file an agent needs to start;
// the gateway puts the real credential on the wire.
type CredentialStub struct {
	Agent       string `json:"agent"`
	FilePath    string `json:"filePath"`
	Content     string `json:"content"`
	Permissions string `json:"permissions"`
}

// GetCredentialStub fetches the credential stub for an agent.
func (c *Client) GetCredentialStub(ctx context.Context, agent string) (*CredentialStub, error) {
	var stub CredentialStub
	if err := c.do(ctx, request{method: http.MethodGet, path: "/v1/credential-stubs/" + url.PathEscape(agent)}, &stub); err != nil {
		return nil, fmt.Errorf("fetching the credential stub: %w", err)
	}
	return &stub, nil
}
