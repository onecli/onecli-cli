// Package sessionapi is the HTTP client for the agent-facing /v2 routes: an
// agent session request and the /v2/agent-sessions/me calls. Calls use the proxy the environment names, as a person's calls
// do, except the gateway: a shell that read agent.env points HTTPS_PROXY at
// it, and these calls are not for it (see api.Transport).
package sessionapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/clientid"
)

// Client talks to the /v2 agent routes.
type Client struct {
	baseURL string
	http    *http.Client
	// run is set for a client that calls through the forwarder of an
	// `onecli run` (see NewForRun).
	run bool
}

// NewForRun makes a client whose calls go to the forwarder of the
// `onecli run` a command is inside, at handle. The forwarder adds the
// run's session token, so calls are made with an empty token. A forwarder
// that is gone answers ErrRunEnded.
func NewForRun(handle string) *Client {
	c := New(handle)
	c.run = true
	return c
}

// ErrRunEnded is the answer of a NewForRun client whose run is over.
var ErrRunEnded = errors.New("this command's onecli run has ended")

// NotServedCode is the error code a run's forwarder answers a call it
// does not serve with: another path, or a handle that is not its own.
const NotServedCode = "run_session_not_served"

// New makes a client for the API at baseURL.
func New(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    newHTTPClient(),
	}
}

// BaseURL is the API origin this client calls.
func (c *Client) BaseURL() string { return c.baseURL }

// newHTTPClient decides the proxy and the certificates as every client of
// this CLI does (api.Transport): a company proxy is used, the gateway
// never is.
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: clientid.Wrap(api.Transport()), CheckRedirect: api.NoRedirect}
}

// Error is a /v2 error answer: {"error":{"code","message","details"}}.
type Error struct {
	StatusCode int
	Code       string
	Message    string
	Details    []ErrorDetail
	RetryAfter int
}

// ErrorDetail is one entry of an error's details.
type ErrorDetail struct {
	Field   string `json:"field"`
	Issue   string `json:"issue"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// HasIssue reports whether any detail names issue.
func (e *Error) HasIssue(issue string) bool {
	for _, d := range e.Details {
		if d.Issue == issue {
			return true
		}
	}
	return false
}

func parseError(status int, body []byte, header http.Header) *Error {
	var env struct {
		Error struct {
			Code    string        `json:"code"`
			Message string        `json:"message"`
			Details []ErrorDetail `json:"details"`
		} `json:"error"`
	}
	e := &Error{StatusCode: status}
	if json.Unmarshal(body, &env) == nil && env.Error.Message != "" {
		e.Code = env.Error.Code
		e.Message = env.Error.Message
		e.Details = env.Error.Details
	} else {
		var flat struct {
			Error  string `json:"error"`
			Reason string `json:"reason"`
		}
		switch {
		case json.Unmarshal(body, &flat) != nil:
			e.Message = fmt.Sprintf("the server answered %d", status)
		case flat.Error != "":
			e.Message = flat.Error
		case flat.Reason != "":
			e.Message = flat.Reason
		default:
			e.Message = fmt.Sprintf("the server answered %d", status)
		}
	}
	if ra := header.Get("Retry-After"); ra != "" {
		var n int
		if _, err := fmt.Sscanf(ra, "%d", &n); err == nil && n > 0 {
			e.RetryAfter = n
		}
	}
	return e
}

type request struct {
	method  string
	path    string
	bearer  string
	headers map[string]string
	body    any
}

// do sends one call. It returns the status and the raw body of a 2xx answer.
func (c *Client) do(ctx context.Context, r request) (int, []byte, error) {
	var rd io.Reader
	if r.body != nil {
		data, err := json.Marshal(r.body)
		if err != nil {
			return 0, nil, fmt.Errorf("encoding request: %w", err)
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, c.baseURL+r.path, rd)
	if err != nil {
		return 0, nil, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+r.bearer)
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if c.run && ctx.Err() == nil {
			// Nothing listens there any more: the run is over.
			return 0, nil, ErrRunEnded
		}
		return 0, nil, c.networkError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode >= 400 {
		e := parseError(resp.StatusCode, body, resp.Header)
		if c.run && e.Code == NotServedCode {
			// The port went to another run's forwarder.
			return 0, nil, ErrRunEnded
		}
		return resp.StatusCode, nil, e
	}
	return resp.StatusCode, body, nil
}

// Passed is an answer of the API handed on as it came.
type Passed struct {
	Status      int
	ContentType string
	RetryAfter  string
	Body        []byte
}

// Pass sends one call to the API with token and returns the answer as it
// came, whatever its status. It is how a run's forwarder makes the
// session's own calls for the command it runs.
func (c *Client) Pass(ctx context.Context, method, pathAndQuery, token, contentType string, body []byte) (Passed, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+pathAndQuery, rd)
	if err != nil {
		return Passed{}, fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return Passed{}, c.networkError(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Passed{}, fmt.Errorf("reading response: %w", err)
	}
	return Passed{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type"),
		RetryAfter: resp.Header.Get("Retry-After"), Body: data}, nil
}

func (c *Client) networkError(err error) error {
	host := c.baseURL
	if u, e := url.Parse(c.baseURL); e == nil && u.Host != "" {
		host = u.Host
	}
	if redirect, ok := errors.AsType[*api.RedirectError](err); ok {
		return redirect
	}
	if ue, ok := errors.AsType[*url.Error](err); ok && ue.Timeout() {
		return fmt.Errorf("the request to %s timed out", host)
	}
	return fmt.Errorf("could not reach %s: %w", host, err)
}

func decode[T any](status int, body []byte) (T, error) {
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		return v, fmt.Errorf("unexpected answer from the server (status %d): not the expected JSON", status)
	}
	return v, nil
}

// Gateway is where an agent session reaches the gateway.
type Gateway struct {
	Address string `json:"address"`
	Scheme  string `json:"scheme"`
}

// Session is an agent session as the answer that started it gives it,
// with its token, shown once.
type Session struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	VaultID   string  `json:"vaultId"`
	ExpiresAt *string `json:"expiresAt"`
	Gateway   Gateway `json:"gateway"`
	Token     string  `json:"token"`
}

// SessionRequest is a started agent session request: an agent with no
// token asks a person to start a session for it.
type SessionRequest struct {
	ID              string `json:"id"`
	UserCode        string `json:"userCode"`
	VerificationURL string `json:"verificationUrl"`
	PollToken       string `json:"pollToken"`
	ExpiresAt       string `json:"expiresAt"`
	Interval        int    `json:"interval"`
}

// SessionRequestInput is the body that starts an agent session request.
// Kind is which agent this is ("claude", "codex"). A label only.
type SessionRequestInput struct {
	Name    string `json:"name,omitempty"`
	Runtime string `json:"runtime,omitempty"`
	Kind    string `json:"kind,omitempty"`
}

// RequestSession starts an agent session request:
// POST /v2/agent-session-requests, no token.
func (c *Client) RequestSession(ctx context.Context, in SessionRequestInput) (SessionRequest, error) {
	status, body, err := c.do(ctx, request{method: http.MethodPost, path: "/v2/agent-session-requests", body: in})
	if err != nil {
		return SessionRequest{}, err
	}
	return decode[SessionRequest](status, body)
}

// PollSessionRequest polls once: POST /v2/agent-session-requests/{id}/token.
// A pending request answers an *Error with Code authorization_pending or
// slow_down.
func (c *Client) PollSessionRequest(ctx context.Context, id, pollToken string) (Session, error) {
	status, body, err := c.do(ctx, request{
		method: http.MethodPost,
		path:   "/v2/agent-session-requests/" + url.PathEscape(id) + "/token",
		body:   map[string]string{"pollToken": pollToken},
	})
	if err != nil {
		return Session{}, err
	}
	return decode[Session](status, body)
}

// Self is the calling session: GET /v2/agent-sessions/me.
type Self struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Vault     IDName  `json:"vault"`
	ExpiresAt *string `json:"expiresAt"`
	Gateway   Gateway `json:"gateway"`
	// ApproveURL is the page where the session's person approves or denies
	// a call the gateway holds. An older API sends none.
	ApproveURL string `json:"approveUrl"`
}

// IDName is an id and a name.
type IDName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Me reads the calling session.
func (c *Client) Me(ctx context.Context, token string) (Self, error) {
	status, body, err := c.do(ctx, request{method: http.MethodGet, path: "/v2/agent-sessions/me", bearer: token})
	if err != nil {
		return Self{}, err
	}
	return decode[Self](status, body)
}

// HeldCall is one call of the session the gateway holds for its person's
// answer. The API sends more about it. Nothing else is read.
type HeldCall struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	// CreatedAt is when the gateway began to hold the call, by its own
	// clock, as RFC 3339. Empty when the API does not say.
	CreatedAt string `json:"createdAt"`
}

// Held is the calls of the session the gateway holds right now, and the
// page where its person answers them.
type Held struct {
	Calls      []HeldCall `json:"data"`
	ApproveURL string     `json:"approveUrl"`
}

// HeldCalls reads the calls of the calling session that wait for its
// person: GET /v2/agent-sessions/me/approvals. An older API has no such
// route and answers 404. A session a machine started answers 409. Both
// come back as an *Error with the status.
func (c *Client) HeldCalls(ctx context.Context, token string) (Held, error) {
	status, body, err := c.do(ctx, request{method: http.MethodGet, path: "/v2/agent-sessions/me/approvals", bearer: token})
	if err != nil {
		return Held{}, err
	}
	return decode[Held](status, body)
}

// End ends the calling session: DELETE /v2/agent-sessions/me. Its token
// stops working.
func (c *Client) End(ctx context.Context, token string) error {
	_, _, err := c.do(ctx, request{method: http.MethodDelete, path: "/v2/agent-sessions/me", bearer: token})
	return err
}

// Service is one service the session can use.
type Service struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Name          string   `json:"name"`
	App           *string  `json:"app"`
	Hosts         []string `json:"hosts"`
	Allows        []string `json:"allows"`
	NeedsApproval bool     `json:"needsApproval"`
	State         string   `json:"state"`
	Example       *string  `json:"example"`
}

type servicesPage struct {
	Data       []Service `json:"data"`
	NextCursor *string   `json:"nextCursor"`
}

// maxServicePages bounds the walk over pages, so a server that keeps
// answering a cursor cannot hold the CLI forever.
const maxServicePages = 100

// Services lists every service the session can use, all pages.
func (c *Client) Services(ctx context.Context, token string) ([]Service, error) {
	services := []Service{}
	cursor := ""
	for range maxServicePages {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		status, body, err := c.do(ctx, request{
			method: http.MethodGet, path: "/v2/agent-sessions/me/services?" + q.Encode(), bearer: token,
		})
		if err != nil {
			return nil, err
		}
		page, err := decode[servicesPage](status, body)
		if err != nil {
			return nil, err
		}
		services = append(services, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return services, nil
		}
		cursor = *page.NextCursor
	}
	return nil, fmt.Errorf("the service list did not end after %d pages", maxServicePages)
}

// Check is what would happen to one call.
type Check struct {
	Decision string  `json:"decision"`
	Service  *IDRef  `json:"service,omitempty"`
	Rule     *RuleOf `json:"rule,omitempty"`
	Reason   string  `json:"reason"`
	// Code is the error code the real call would be refused with, when a
	// usage limit refuses it (for example limit_used_up).
	Code *string `json:"code,omitempty"`
	// ApproveURL is the page where the session's person answers this call,
	// when the decision is needs_approval. It is nil for any other
	// decision, and from an older API.
	ApproveURL *string `json:"approveUrl,omitempty"`
}

// IDRef names a thing by id.
type IDRef struct {
	ID string `json:"id"`
}

// RuleOf is the rule that decided.
type RuleOf struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
}

// ErrUnknown is returned with a Check when the gateway could not decide (503).
var ErrUnknown = errors.New("the gateway could not decide; never read this as allowed")

// CheckRequest is the call a check asks about. ServiceID, when set, is the
// service the call would name with its x-onecli-service-id header.
type CheckRequest struct {
	Method    string `json:"method"`
	URL       string `json:"url"`
	ServiceID string `json:"serviceId,omitempty"`
}

// CheckCall asks what would happen to one call:
// POST /v2/agent-sessions/me/check.
func (c *Client) CheckCall(ctx context.Context, token string, call CheckRequest) (Check, error) {
	status, body, err := c.do(ctx, request{
		method: http.MethodPost, path: "/v2/agent-sessions/me/check", bearer: token,
		body: call,
	})
	if e, ok := errors.AsType[*Error](err); ok && e.StatusCode == http.StatusServiceUnavailable {
		// The 503 answer is {decision:"unknown", reason}, not the error shape.
		return Check{Decision: "unknown", Reason: e.Message}, ErrUnknown
	}
	if err != nil {
		return Check{}, err
	}
	return decode[Check](status, body)
}

// CA fetches the gateway's certificate: GET /v1/gateway/ca.
func (c *Client) CA(ctx context.Context) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/gateway/ca", nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.networkError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("reading the certificate: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, parseError(resp.StatusCode, body, resp.Header)
	}
	if !bytes.HasPrefix(bytes.TrimLeft(body, "\r\n\t "), []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, errors.New("the gateway's certificate did not look like one")
	}
	return body, nil
}

// Skill fetches the agent page: GET /v2/skill, markdown.
func (c *Client) Skill(ctx context.Context) (string, error) {
	return c.skillText(ctx, "/v2/skill")
}

// ErrNoSkillFile is SkillFile's answer when the API has no file of that
// name: an API older than the files has none of them.
var ErrNoSkillFile = errors.New("the skill has no file of that name")

// SkillFile fetches one of the files the agent page names: GET
// /v2/skill/{name}, markdown.
func (c *Client) SkillFile(ctx context.Context, name string) (string, error) {
	text, err := c.skillText(ctx, "/v2/skill/"+url.PathEscape(name))
	if refused, ok := errors.AsType[*Error](err); ok && refused.StatusCode == http.StatusNotFound {
		return "", ErrNoSkillFile
	}
	return text, err
}

// skillText reads one markdown text of the skill, with no credential.
func (c *Client) skillText(ctx context.Context, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return "", fmt.Errorf("creating request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", c.networkError(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("reading the skill: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", parseError(resp.StatusCode, body, resp.Header)
	}
	return string(body), nil
}

// PlainRemoteHTTP reports whether baseURL is plain http to a host other
// than loopback: anyone on the path can read and change what it answers.
func PlainRemoteHTTP(baseURL string) bool {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

// PlainHTTPWarning is a one-line warning when baseURL is plain http to a
// host other than loopback, or "" when it is not. The gateway's
// certificate is fetched from the API with no credential, so on such a
// host anyone on the path can hand back a certificate of their own.
func PlainHTTPWarning(baseURL string) string {
	if !PlainRemoteHTTP(baseURL) {
		return ""
	}
	return "onecli: warning: " + baseURL + " is plain http, so the gateway certificate fetched from it can be swapped on the way. Use https."
}
