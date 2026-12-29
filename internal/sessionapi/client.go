// Package sessionapi is the HTTP client for the agent-facing /v2 routes:
// the /v2/agent-sessions/me calls, the gateway's certificate and the skill.
// Calls use the proxy the environment names, as a person's calls do, except
// the gateway: a shell that read agent.env points HTTPS_PROXY at it, and
// these calls are not for it (see api.Transport).
package sessionapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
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

// The states of a call that needs a person's approval. A call in
// StateWaiting or StateSending has no outcome yet; every other state is
// its outcome, and does not change.
const (
	// StateWaiting: no person answered yet.
	StateWaiting = "waiting"
	// StateSending: approved, and OneCLI is sending the kept call.
	StateSending = "sending"
	// StateAnswered: sent, and Approval.Answer is what came back.
	StateAnswered = "answered"
	StateDenied   = "denied"
	StateExpired  = "expired"
	// StateCancelled: the agent took the call back.
	StateCancelled = "cancelled"
	// StateUnknown: approved and sent, and no answer came back. The call
	// may have run.
	StateUnknown = "unknown"
	// StateCommandApproved: the person approved the whole command the
	// call came from. The call was not sent: its command is run again.
	StateCommandApproved = "command_approved"
)

// Settled reports whether state is an outcome: nothing is left to wait for.
func Settled(state string) bool { return state != StateWaiting && state != StateSending }

// WaitingCall is one call of the session that waits for its person's
// answer. The API sends more about it. Nothing else is read.
type WaitingCall struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	// CreatedAt is when the call began to wait, by the gateway's clock, and
	// ExpiresAt when it can no longer be approved, as RFC 3339. Empty when
	// the API does not say.
	CreatedAt string `json:"createdAt"`
	ExpiresAt string `json:"expiresAt"`
	// Kept says OneCLI stored the call and sends it itself once approved:
	// its answer is read with Approval. A call that is not kept waits on
	// its command's open connection, and ends with it.
	Kept bool `json:"kept"`
	// CommandOnly says OneCLI could not keep the call, and nothing waits
	// for it: it stopped at once and none of it is stored. Its person
	// approves its whole command or denies, and the command is run again.
	CommandOnly bool `json:"commandOnly"`
	// HasCommand says the call came from a command run with onecli exec,
	// which told the gateway its command line: its person can approve the
	// whole command. False when the API does not say.
	HasCommand bool `json:"hasCommand"`
	// State is StateWaiting or StateSending.
	State string `json:"state"`
}

// Waiting is the calls of the session that wait right now, and the page
// where its person answers them.
type Waiting struct {
	Calls      []WaitingCall `json:"data"`
	ApproveURL string        `json:"approveUrl"`
}

// approvalsPath is the route of the session's calls that need approval.
const approvalsPath = "/v2/agent-sessions/me/approvals"

// WaitingCalls reads the calls of the calling session that wait for its
// person: GET /v2/agent-sessions/me/approvals. An older API has no such
// route and answers 404, which comes back as an *Error with the status.
func (c *Client) WaitingCalls(ctx context.Context, token string) (Waiting, error) {
	status, body, err := c.do(ctx, request{method: http.MethodGet, path: approvalsPath, bearer: token})
	if err != nil {
		return Waiting{}, err
	}
	return decode[Waiting](status, body)
}

// Approval is one call of the session that needed approval, with its
// outcome once it has one.
type Approval struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Method string `json:"method"`
	Host   string `json:"host"`
	Path   string `json:"path"`
	// ExpiresAt is when a call with no outcome can no longer be approved,
	// and when the record of one with an outcome is dropped.
	CreatedAt  string `json:"createdAt"`
	ExpiresAt  string `json:"expiresAt"`
	ApproveURL string `json:"approveUrl"`
	// Answer is set in StateAnswered only.
	Answer *Answer `json:"answer"`
	// ReadAgain says the same call sent again gets this same answer, every
	// time until ExpiresAt, unless the answer is dropped (CancelApproval).
	// It is true for a GET or HEAD its service answered with a status
	// under 400 and a body that was kept. Any other outcome is told once.
	ReadAgain bool `json:"readAgain"`
}

// Answer is what came back for a kept call: the service's answer, or
// OneCLI's own refusal when it refused the call as it sent it.
type Answer struct {
	Status int `json:"status"`
	// Headers have lower-case names. Several values of one are joined
	// with ", ".
	Headers      map[string]string `json:"headers"`
	Body         string            `json:"body"`
	BodyEncoding string            `json:"bodyEncoding"`
	// BodyKept is false when the answer's body was not kept: Body is then "".
	// It was larger than 1 MiB, or the organization's kept calls were at
	// their size limit. At that limit a service's answer keeps no header,
	// and OneCLI's own refusal keeps the ones that name it.
	BodyKept bool `json:"bodyKept"`
}

// bodyBase64 is the Answer.BodyEncoding of a body that is not text.
const bodyBase64 = "base64"

// Bytes is the answer's body as the service sent it.
func (a Answer) Bytes() ([]byte, error) {
	if a.BodyEncoding != bodyBase64 {
		return []byte(a.Body), nil
	}
	body, err := base64.StdEncoding.DecodeString(a.Body)
	if err != nil {
		return nil, fmt.Errorf("decoding the answer's body: %w", err)
	}
	return body, nil
}

// MaxWait is the longest the API holds one read of an approval open.
const MaxWait = 30 * time.Second

// Patient is c for a call the API may hold open for MaxWait before it
// answers: its calls get that much longer.
func (c *Client) Patient() *Client {
	patient, slow := *c, *c.http
	slow.Timeout += MaxWait
	patient.http = &slow
	return &patient
}

// Approval reads one call of the calling session with its outcome: GET
// /v2/agent-sessions/me/approvals/{id}. With wait, up to MaxWait in whole
// seconds, the API holds the read open while the call has no outcome, and
// answers the moment its state changes. Reading an answered call collects
// its answer, and reading it again answers the same. A call that is not
// this session's, or whose record ran out, is an *Error with 404.
func (c *Client) Approval(ctx context.Context, token, id string, wait time.Duration) (Approval, error) {
	path := approvalsPath + "/" + url.PathEscape(id)
	if seconds := int(min(wait, MaxWait) / time.Second); seconds > 0 {
		c = c.Patient()
		path += "?wait=" + strconv.Itoa(seconds)
	}
	status, body, err := c.do(ctx, request{method: http.MethodGet, path: path, bearer: token})
	if err != nil {
		return Approval{}, err
	}
	return decode[Approval](status, body)
}

// CancelApproval takes back a kept call of the calling session that still
// waits, or drops the kept answer of one that is read again
// (Approval.ReadAgain): DELETE /v2/agent-sessions/me/approvals/{id}. Nothing is sent to
// the service. Cancelling a cancelled call succeeds. A call that is being
// sent or has another outcome is an *Error with 409.
func (c *Client) CancelApproval(ctx context.Context, token, id string) error {
	_, _, err := c.do(ctx, request{method: http.MethodDelete, path: approvalsPath + "/" + url.PathEscape(id), bearer: token})
	return err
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
	// URL is the link a person opens to make the call work: add the app,
	// add it to the session, set what agents may do, reconnect. null when
	// there is nothing for a person to do.
	URL *string `json:"url"`
	// App is the app the call is for, when the gateway knows it.
	App *App `json:"app"`
	// ApproveURL is the page where the session's person answers this call,
	// when the decision is needs_approval. It is nil for any other
	// decision, and from an older API.
	ApproveURL *string `json:"approveUrl,omitempty"`
	// Accounts is the accounts of the app this session has. Empty for a
	// host, or an app it has none of. nil means unknown: an older API
	// sends none.
	Accounts []Account `json:"accounts,omitzero"`
	// AnotherURL is the link where a person adds one more account of the
	// app. nil for a host, and from an older API.
	AnotherURL *string `json:"anotherUrl,omitempty"`
}

// AccountNeedsReconnecting is the Account.State of one its person has to
// connect again. The other state is "working".
const AccountNeedsReconnecting = "needs_reconnecting"

// Account is one account of an app the session has. ID is the service id
// a call names it with.
type Account struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

// App is an app of the catalogue: its id (gmail) and its name (Gmail).
type App struct {
	ID   string `json:"id"`
	Name string `json:"name"`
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

// CheckRequest is what a check asks about: one call (Method and URL), or
// one app or host (Service), never both. ServiceID, when set, is the
// service the call would name with its x-onecli-service-id header.
type CheckRequest struct {
	Method    string `json:"method,omitempty"`
	URL       string `json:"url,omitempty"`
	ServiceID string `json:"serviceId,omitempty"`
	// Service is an app id of the catalogue (gmail) or a host
	// (api.stripe.com).
	Service string `json:"service,omitempty"`
}

// CheckCall asks what would happen to one call, or to calls to one app:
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

// CAList is the certificates of the gateway a client trusts.
type CAList struct {
	PEM string `json:"pem"`
	// Fingerprint is CAFingerprint of PEM.
	Fingerprint string `json:"fingerprint"`
}

// SessionCA fetches the gateway's certificates for the calling session:
// GET /v2/agent-sessions/me/gateway-ca. held is the fingerprint of the list
// the session holds now, or "" for none. An older API has no such route and
// answers 404: its list is the one CA fetches. A list that is not whole is
// an error.
func (c *Client) SessionCA(ctx context.Context, token, held string) (CAList, error) {
	path := "/v2/agent-sessions/me/gateway-ca"
	if held != "" {
		path += "?" + url.Values{"held": {held}}.Encode()
	}
	status, body, err := c.do(ctx, request{method: http.MethodGet, path: path, bearer: token})
	if e, ok := errors.AsType[*Error](err); ok && e.StatusCode == http.StatusNotFound {
		data, err := c.CA(ctx)
		if err != nil {
			return CAList{}, err
		}
		fingerprint, err := CAFingerprint(data)
		return CAList{PEM: string(data), Fingerprint: fingerprint}, err
	}
	if err != nil {
		return CAList{}, err
	}
	list, err := decode[CAList](status, body)
	if err != nil {
		return CAList{}, err
	}
	fingerprint, err := CAFingerprint([]byte(list.PEM))
	if err != nil {
		return CAList{}, err
	}
	if fingerprint != list.Fingerprint {
		return CAList{}, errors.New("the gateway's certificates do not match their fingerprint")
	}
	return list, nil
}

// CAFingerprint names a PEM list of certificates: "sha256:" and the hex
// SHA-256 of their DER bytes, joined in list order. It fails when list
// holds none, or any block that is not a whole X.509 certificate.
func CAFingerprint(list []byte) (string, error) {
	sum, n := sha256.New(), 0
	for block, rest := pem.Decode(list); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			return "", errors.New("the gateway's certificates hold a block that is not a certificate")
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "", fmt.Errorf("reading the gateway's certificates: %w", err)
		}
		sum.Write(block.Bytes)
		n++
	}
	// pem.Decode skips a block it cannot read, such as one cut short.
	if n == 0 || bytes.Count(list, []byte("-----BEGIN ")) != n {
		return "", errors.New("the gateway's certificates are not a whole PEM list")
	}
	return "sha256:" + hex.EncodeToString(sum.Sum(nil)), nil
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
