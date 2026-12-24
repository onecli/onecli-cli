package api

import (
	"context"
	"net/http"
)

// McpApp is a chat app that connects over MCP, with whether it may
// connect to the organization's vaults. The one with ID "other" stands
// for every app OneCLI does not know.
type McpApp struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Allowed bool   `json:"allowed"`
}

// McpAppChange is a chat app after its switch was set. EndedSessionCount
// is how many agent sessions the app had started that the change ended.
type McpAppChange struct {
	McpApp
	EndedSessionCount int `json:"endedSessionCount"`
}

// McpAppInput is the body that sets a chat app's switch.
type McpAppInput struct {
	Allowed bool `json:"allowed"`
}

// McpApps lists every chat app with whether it may connect.
func (c *Client) McpApps(ctx context.Context) ([]McpApp, error) {
	return listAll[McpApp](ctx, c, "/v2/org/mcp-apps", nil)
}

// SetMcpAppAllowed lets a chat app connect, or stops it. Stopping one
// ends the agent sessions it started in the organization.
func (c *Client) SetMcpAppAllowed(ctx context.Context, id string, allowed bool) (McpAppChange, error) {
	var a McpAppChange
	err := c.do(ctx, request{method: http.MethodPatch, path: "/v2/org/mcp-apps/" + esc(id),
		body: McpAppInput{Allowed: allowed}}, &a)
	return a, err
}
