package api

import (
	"context"
	"net/http"
)

const demoSandboxPath = "/v2/demo-sandbox"

// DemoSandbox is the caller's live hosted demo sandbox, connected as one
// agent. The API answers no other.
type DemoSandbox struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	AgentID   string `json:"agentId"`
	AgentName string `json:"agentName"`
	VaultID   string `json:"vaultId"`
	Provider  string `json:"provider"`
	CreatedAt string `json:"createdAt"`
	EndsAt    string `json:"endsAt"`
}

// DemoSandboxExec is the result of one command run in the demo sandbox.
type DemoSandboxExec struct {
	ExitCode  int    `json:"exitCode"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

// CreateDemoSandbox makes the caller's demo sandbox, or returns the live one.
func (c *Client) CreateDemoSandbox(ctx context.Context) (DemoSandbox, error) {
	var res DemoSandbox
	err := c.do(ctx, http.MethodPost, demoSandboxPath, nil, &res)
	return res, err
}

// GetDemoSandbox reads the caller's live demo sandbox.
func (c *Client) GetDemoSandbox(ctx context.Context) (DemoSandbox, error) {
	var res DemoSandbox
	err := c.do(ctx, http.MethodGet, demoSandboxPath, nil, &res)
	return res, err
}

// DeleteDemoSandbox ends the caller's demo sandbox.
func (c *Client) DeleteDemoSandbox(ctx context.Context) error {
	return c.do(ctx, http.MethodDelete, demoSandboxPath, nil, nil)
}

// ExecDemoSandbox runs one command in the caller's demo sandbox.
func (c *Client) ExecDemoSandbox(ctx context.Context, command string) (DemoSandboxExec, error) {
	var res DemoSandboxExec
	err := c.do(ctx, http.MethodPost, demoSandboxPath+"/exec", map[string]string{"command": command}, &res)
	return res, err
}
