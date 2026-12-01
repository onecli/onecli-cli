package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// ContainerConfig is the response from GET /v1/container-config.
// The server controls all env var names, values, and paths.
type ContainerConfig struct {
	Env                        map[string]string `json:"env"`
	CACertificate              string            `json:"caCertificate"`
	CACertificateContainerPath string            `json:"caCertificateContainerPath"`
	Warnings                   []string          `json:"warnings,omitempty"`
}

// GetContainerConfig returns gateway configuration for a local agent process.
// agentIdentifier may be empty, in which case the server uses the default agent.
func (c *Client) GetContainerConfig(ctx context.Context, agentIdentifier string) (*ContainerConfig, error) {
	path := "/v1/container-config"
	if agentIdentifier != "" {
		q := url.Values{}
		q.Set("agent", agentIdentifier)
		path += "?" + q.Encode()
	}
	var cfg ContainerConfig
	if err := c.do(ctx, request{method: http.MethodGet, path: path}, &cfg); err != nil {
		return nil, fmt.Errorf("getting container config: %w", err)
	}
	return &cfg, nil
}
