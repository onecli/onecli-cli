// Package api is the client for a person's calls to the OneCLI API: sign-in,
// the /v2 owner routes (vaults, items, agents, connect tokens, keys) and
// the few /v1 routes `onecli run` still reads. An agent's own calls go
// through package agentapi.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/clientid"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
)

// Client calls the OneCLI API with a person's API key, or none.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// New creates a client for baseURL. apiKey may be "" for the calls that
// need none (starting a browser sign-in).
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		httpClient: buildHTTPClient(),
	}
}

// BaseURL is the API this client calls.
func (c *Client) BaseURL() string { return c.baseURL }

func buildHTTPClient() *http.Client {
	// Every call names this client (OneCLI-Client), on whichever transport.
	return &http.Client{Timeout: 30 * time.Second, Transport: clientid.Wrap(Transport())}
}

// Transport is the transport for a person's calls: through the proxy the
// environment names, except the OneCLI gateway (see apiProxy), and trusting
// the certificates SSL_CERT_FILE holds on top of the system's. The update
// check uses it too, so release downloads never ride an agent's gateway.
func Transport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = apiProxy
	f := os.Getenv("SSL_CERT_FILE")
	if f == "" {
		return tr
	}
	data, err := os.ReadFile(f)
	if err != nil {
		return tr
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(data)
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return tr
}

// envProxy is the environment's proxy choice. Go reads the environment
// once per process, so tests replace this to vary it.
var envProxy = http.ProxyFromEnvironment

// apiProxy is the proxy for calls to the OneCLI API: the one the
// environment names (a corporate proxy keeps working), except the OneCLI
// gateway. A shell that read agent.env, or a command run by `onecli run`,
// has HTTPS_PROXY at the gateway with an agent credential inside; the
// person's API key must never ride through it. Such a proxy is skipped and
// the call goes straight to the API, whichever transport is in use.
func apiProxy(req *http.Request) (*url.URL, error) {
	u, err := envProxy(req)
	if err != nil || u == nil {
		return u, err
	}
	if isGatewayProxy(u) || (u.Host != "" && u.Host == gatewayAddress()) {
		return nil, nil
	}
	return u, nil
}

// gatewayAddress is the gateway's host:port as this place's agent.env
// names it, or "" with none. Read on each call (agent.env can change under
// a long-running command); it is one small local file. Matching by address
// as well as by credential shape keeps the gateway skipped even if the
// credential's format changes.
var gatewayAddress = func() string {
	dir, err := agentenv.Dir()
	if err != nil {
		return ""
	}
	vals, err := agentenv.Read(filepath.Join(dir, agentenv.FileName))
	if err != nil {
		return ""
	}
	u, err := url.Parse(vals["HTTPS_PROXY"])
	if err != nil {
		return ""
	}
	return u.Host
}

// isGatewayProxy reports whether a proxy URL carries a OneCLI agent
// credential (oc_agent_..., or aoc_... from older setups) as its user or
// password, which is how the gateway's proxy URL is built.
func isGatewayProxy(u *url.URL) bool {
	if u.User == nil {
		return false
	}
	// The loopback forwarder of a vault session (internal/localproxy)
	// leads to the gateway too.
	if u.User.Username() == localproxy.Username && isLoopback(u.Hostname()) {
		return true
	}
	pass, _ := u.User.Password()
	for _, s := range []string{u.User.Username(), pass} {
		if strings.HasPrefix(s, "oc_agent_") || strings.HasPrefix(s, "aoc_") {
			return true
		}
	}
	return false
}

// isLoopback reports whether host is localhost or a loopback address.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// APIError is an error answer from the API.
type APIError struct {
	StatusCode int
	Message    string
	// Code is the /v2 error code (not_found, conflict, ...), when present.
	Code string
	// Issues are the /v2 details' issues (demo_sandbox_limit, ...), which
	// say why when one code has several reasons.
	Issues []string
	// Type is the /v1 error type (authentication_error, ...), when present.
	Type string
	// RetryAfter is the Retry-After header in seconds, 0 when absent.
	RetryAfter int
}

func (e *APIError) Error() string { return e.Message }

// HasIssue reports whether one of the /v2 details names this issue.
func (e *APIError) HasIssue(issue string) bool { return slices.Contains(e.Issues, issue) }

// IsStatus reports whether err carries an API answer with this status.
func IsStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

// parseAPIError reads the server's message from any of its error shapes:
// /v2's {"error":{"code","message","details"}}, /v1's
// {"error":{"message","type"}} and the flat {"error":"..."}, falling back to
// the HTTP status text.
func parseAPIError(status int, body []byte) *APIError {
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
			Details []struct {
				Issue string `json:"issue"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Error.Message != "" {
		e := &APIError{
			StatusCode: status,
			Message:    envelope.Error.Message,
			Code:       envelope.Error.Code,
			Type:       envelope.Error.Type,
		}
		for _, d := range envelope.Error.Details {
			if d.Issue != "" {
				e.Issues = append(e.Issues, d.Issue)
			}
		}
		return e
	}
	var flat struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &flat) == nil && flat.Error != "" {
		return &APIError{StatusCode: status, Message: flat.Error}
	}
	return &APIError{StatusCode: status, Message: http.StatusText(status)}
}

// networkError says in plain words that the API could not be reached.
func (c *Client) networkError(err error) error {
	host := c.baseURL
	if u, e := url.Parse(c.baseURL); e == nil && u.Host != "" {
		host = u.Host
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("could not connect to the OneCLI API at %s: is it running?", host)
	}
	if os.IsTimeout(err) {
		return fmt.Errorf("the OneCLI API at %s did not answer in time", host)
	}
	return fmt.Errorf("could not reach the OneCLI API at %s: %w", host, err)
}

// request is one API call.
type request struct {
	method string
	path   string
	body   any
	// idempotent sends an Idempotency-Key, so the POST can be sent again
	// after a network error and the server answers as it did the first time.
	idempotent bool
	// timeout replaces the client's own, for a call the server may hold
	// open longer.
	timeout time.Duration
}

// do sends a JSON request and decodes a JSON answer into result (nil to
// ignore it; a 204 has none).
func (c *Client) do(ctx context.Context, r request, result any) error {
	data, err := c.send(ctx, r, "application/json")
	if err != nil || data == nil || result == nil {
		return err
	}
	if err := json.Unmarshal(data, result); err != nil {
		return errors.New("unexpected answer from the OneCLI API: not the JSON it should be")
	}
	return nil
}

// getText reads a plain text answer.
func (c *Client) getText(ctx context.Context, path string) (string, error) {
	data, err := c.send(ctx, request{method: http.MethodGet, path: path}, "")
	return string(data), err
}

// maxAnswerBytes bounds an answer read into memory.
const maxAnswerBytes = 8 << 20

func (c *Client) send(ctx context.Context, r request, accept string) ([]byte, error) {
	var payload []byte
	if r.body != nil {
		data, err := json.Marshal(r.body)
		if err != nil {
			return nil, fmt.Errorf("encoding the request: %w", err)
		}
		payload = data
	}
	key := ""
	if r.idempotent {
		key = rand.Text()
	}
	data, err := c.sendOnce(ctx, r, accept, payload, key)
	var netErr *networkFailure
	if key != "" && errors.As(err, &netErr) && ctx.Err() == nil {
		// The first try may have reached the server: the same key makes
		// the second one answer as the first did, never a second create.
		data, err = c.sendOnce(ctx, r, accept, payload, key)
	}
	if errors.As(err, &netErr) {
		return nil, netErr.err
	}
	return data, err
}

// networkFailure is a request that got no answer.
type networkFailure struct{ err error }

func (e *networkFailure) Error() string { return e.err.Error() }

func (c *Client) sendOnce(ctx context.Context, r request, accept string, payload []byte, idempotencyKey string) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.baseURL+r.path, body)
	if err != nil {
		return nil, fmt.Errorf("creating the request: %w", err)
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	hc := c.httpClient
	if r.timeout > 0 {
		// A copy shares the transport, and so its connections.
		longer := *hc
		longer.Timeout = r.timeout
		hc = &longer
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &networkFailure{err: c.networkError(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswerBytes))
	if err != nil {
		return nil, fmt.Errorf("reading the answer: %w", err)
	}
	if resp.StatusCode >= 400 {
		e := parseAPIError(resp.StatusCode, data)
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			e.RetryAfter = n
		}
		return nil, e
	}
	return data, nil
}
