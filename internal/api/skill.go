package api

import (
	"context"
	"fmt"
	"net/url"
)

// GetGatewaySkill fetches the gateway skill markdown. With agentFramework
// set, the server may answer with that agent's own variant.
func (c *Client) GetGatewaySkill(ctx context.Context, agentFramework string) (string, error) {
	path := "/v1/skill/gateway"
	if agentFramework != "" {
		path += "?" + url.Values{"agent_framework": {agentFramework}}.Encode()
	}
	text, err := c.getText(ctx, path)
	if err != nil {
		return "", fmt.Errorf("fetching the gateway skill: %w", err)
	}
	return text, nil
}
