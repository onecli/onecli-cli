package api

import (
	"context"
	"net/http"
	"time"
)

const demoSandboxPath = "/v2/demo-sandbox"

// demoSandboxTimeout bounds a start or a run. The server answers both
// within a minute, the hosted edge's limit (a command is stopped after 45
// seconds), so the CLI waits past that: the edge's answer is the one shown.
const demoSandboxTimeout = 75 * time.Second

// DemoSandbox is the caller's live hosted demo sandbox, connected as one
// agent. The API answers no other: no route takes an id.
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

// DemoSandboxExec is what one command run in the demo sandbox answered.
type DemoSandboxExec struct {
	ExitCode  int    `json:"exitCode"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}

// DemoSandboxDesktop is a link that opens the demo sandbox's desktop in a
// browser, signed in already. Whoever holds the link holds the sandbox
// until ExpiresAt, so it is never logged or saved.
type DemoSandboxDesktop struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

// StartDemoSandbox makes the caller's demo sandbox, or returns the live
// one. It is not sent again after a network error: the server may still
// be making the first.
func (c *Client) StartDemoSandbox(ctx context.Context) (DemoSandbox, error) {
	var res DemoSandbox
	err := c.do(ctx, request{method: http.MethodPost, path: demoSandboxPath, timeout: demoSandboxTimeout}, &res)
	return res, err
}

// DemoSandbox reads the caller's live demo sandbox.
func (c *Client) DemoSandbox(ctx context.Context) (DemoSandbox, error) {
	var res DemoSandbox
	err := c.do(ctx, request{method: http.MethodGet, path: demoSandboxPath}, &res)
	return res, err
}

// EndDemoSandbox deletes the caller's demo sandbox and disconnects its agent.
func (c *Client) EndDemoSandbox(ctx context.Context) error {
	return c.do(ctx, request{method: http.MethodDelete, path: demoSandboxPath}, nil)
}

// RunInDemoSandbox runs one shell command in the caller's demo sandbox.
// Never sent twice: the server refuses an Idempotency-Key here, and a
// command may have run even when no answer came back.
func (c *Client) RunInDemoSandbox(ctx context.Context, command string) (DemoSandboxExec, error) {
	var res DemoSandboxExec
	err := c.do(ctx, request{method: http.MethodPost, path: demoSandboxPath + "/exec",
		body: map[string]string{"command": command}, timeout: demoSandboxTimeout}, &res)
	return res, err
}

// OpenDemoSandboxDesktop asks for a fresh link to the desktop of the
// caller's demo sandbox. The server refuses an Idempotency-Key here: a
// link is never replayed.
func (c *Client) OpenDemoSandboxDesktop(ctx context.Context) (DemoSandboxDesktop, error) {
	var res DemoSandboxDesktop
	err := c.do(ctx, request{method: http.MethodPost, path: demoSandboxPath + "/desktop",
		timeout: demoSandboxTimeout}, &res)
	return res, err
}
