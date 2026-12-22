package cli

// The session's own calls of an `onecli run`. The agent a signed-in run
// starts holds no token: its proxy is the run's forwarder, which adds the
// session's token. Its own `onecli status`, `services`, `check`,
// `approvals` and `request` reach the same forwarder at a handle only this
// run knows (ONECLI_RUN_SESSION), and so does the read of the calls that
// wait for approval that `exec` makes. The forwarder makes those calls with the
// session's token, and the read of held calls with the session it holds
// now and no other (sessionCalls.look). So they speak for exactly the
// run's session, and the token still never leaves the forwarder.

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// runSessionVar names the handle of the run a command is inside:
// http://127.0.0.1:<port>/<secret>. It is a local address that answers
// only while the run lives, and it is not the session's token.
const runSessionVar = "ONECLI_RUN_SESSION"

// runSessionSource is status's token_source inside a run.
const runSessionSource sessionenv.Source = "onecli run"

// runHandleRE is a handle as runHandle makes it: loopback, a port, and
// the 26 characters of rand.Text (130 bits).
var runHandleRE = regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]{1,5}/[A-Z2-7]{26}$`)

// runHandle is the handle of the forwarder on port with secret.
func runHandle(port uint16, secret string) string {
	return "http://127.0.0.1:" + strconv.Itoa(int(port)) + "/" + secret
}

// errRunEnded is what a command says when the run it was started by is
// over. It never falls back to the person's sign-in.
func errRunEnded() error {
	return &cliError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired,
		msg: sessionapi.ErrRunEnded.Error(), action: "start the agent again: onecli run -- <command>"}
}

// runSessionClient is the client for the run this command is inside, from
// ONECLI_RUN_SESSION. A value that is not a run's handle is refused: no
// call is ever sent to an address someone else put there.
func (f *Factory) runSessionClient() (*sessionapi.Client, error) {
	handle := f.Getenv(runSessionVar)
	if !runHandleRE.MatchString(handle) {
		return nil, validationErr(runSessionVar + " is not the handle of an onecli run: unset it")
	}
	return sessionapi.NewForRun(handle), nil
}

// runAlive reports whether the forwarder of the run this command is
// inside still listens.
func (f *Factory) runAlive() bool {
	u, err := url.Parse(f.Getenv(runSessionVar))
	if err != nil {
		return false
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// sessionCallRoutes are the calls a run's forwarder makes for its
// command: the session's own, and nothing else.
var sessionCallRoutes = []struct {
	method string
	path   *regexp.Regexp
	// query names the query parameters passed on.
	query []string
	// look marks a read that only looks: the watcher of held calls asks it
	// all along a command, so it must not keep the session alive by itself
	// (sessionCalls.look).
	look bool
}{
	{http.MethodGet, regexp.MustCompile(`^/v2/agent-sessions/me$`), nil, false},
	{http.MethodGet, regexp.MustCompile(`^/v2/agent-sessions/me/services$`), []string{"limit", "cursor"}, false},
	{http.MethodPost, regexp.MustCompile(`^/v2/agent-sessions/me/check$`), nil, false},
	{http.MethodGet, regexp.MustCompile(`^/v2/agent-sessions/me/approvals$`), nil, true},
	{http.MethodGet, regexp.MustCompile(`^/v2/agent-sessions/me/approvals/` + approvalIDPattern + `$`), []string{"wait"}, false},
	{http.MethodDelete, regexp.MustCompile(`^/v2/agent-sessions/me/approvals/` + approvalIDPattern + `$`), nil, false},
}

// sessionCalls answers the session's own calls at /<secret>/..., for the
// forwarder of one run or one exec (localproxy.Server.Local).
type sessionCalls struct {
	sess   callSession
	secret string
	// api may take as long as a read the API holds open: the command that
	// asked gives up first when it waited for less.
	api *sessionapi.Client
}

// callSession is the session whose token the calls are made with.
type callSession interface {
	// token is the token to call with, renewing the session when it
	// runs low.
	token(ctx context.Context) (string, error)
	// heldToken is the token held now when it is still fresh. It starts
	// nothing and moves no end.
	heldToken() (string, bool)
	// retry is told the API refused token. It reports whether another
	// token took its place, and that token.
	retry(ctx context.Context, refused string) (string, bool, error)
	// ended reports that the session stopped for good.
	ended() bool
}

func newSessionCalls(src *sessionSource, secret string) *sessionCalls {
	return &sessionCalls{sess: sourceSession{src}, secret: secret, api: sessionapi.New(src.api).Patient()}
}

// newTokenCalls is sessionCalls for a session this process holds only
// the token of (ONECLI_AGENT_TOKEN, agent.env): `exec` gives its command
// the handle instead of the token.
func newTokenCalls(client *sessionapi.Client, token, secret string) *sessionCalls {
	return &sessionCalls{sess: tokenSession(token), secret: secret, api: client.Patient()}
}

// sourceSession is the session a sign-in's source holds.
type sourceSession struct{ src *sessionSource }

func (s sourceSession) token(ctx context.Context) (string, error) {
	sess, err := s.src.Session(ctx)
	return sess.Token, err
}

func (s sourceSession) heldToken() (string, bool) {
	sess, ok := s.src.held()
	return sess.Token, ok
}

func (s sourceSession) retry(ctx context.Context, refused string) (string, bool, error) {
	if !s.src.Refused(localproxy.Upstream{Auth: localproxy.BasicAuth(s.src.proxyUser, refused)}) {
		return "", false, nil
	}
	t, err := s.token(ctx)
	return t, true, err
}

func (s sourceSession) ended() bool { return s.src.isStopped() }

// tokenSession is a session known only by its token: nothing renews or
// replaces it, and the API says when it ended.
type tokenSession string

func (t tokenSession) token(context.Context) (string, error) { return string(t), nil }
func (t tokenSession) heldToken() (string, bool)             { return string(t), true }
func (tokenSession) retry(context.Context, string) (string, bool, error) {
	return "", false, nil
}
func (tokenSession) ended() bool { return false }

// ServeHTTP passes a listed call to the API with the session's token and
// hands the answer back. Anything else is a 404 that never reaches the
// API. A call from a web page (it carries Origin) is refused, and no
// answer carries a CORS header, so a preflight fails. Nothing written
// here holds the token.
func (h *sessionCalls) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" {
		writeCallError(w, http.StatusForbidden, "forbidden", "Forbidden.")
		return
	}
	secret, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	if h.secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(h.secret)) != 1 {
		notServed(w)
		return
	}
	path := "/" + rest
	var query []string
	served, look := false, false
	for _, route := range sessionCallRoutes {
		if route.method == r.Method && route.path.MatchString(path) {
			served, query, look = true, route.query, route.look
			break
		}
	}
	if !served {
		notServed(w)
		return
	}
	q := url.Values{}
	for _, k := range query {
		if v := r.URL.Query().Get(k); v != "" {
			q.Set(k, v)
		}
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var body []byte
	if r.Method == http.MethodPost {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			writeCallError(w, http.StatusRequestEntityTooLarge, "too_large", "The request is too large.")
			return
		}
	}
	call := h.pass
	if look {
		call = h.look
	}
	got, err := call(r.Context(), r.Method, path, r.Header.Get("Content-Type"), body)
	if h.sess.ended() {
		writeCallError(w, http.StatusUnauthorized, "unauthorized", "The agent session of this onecli run has stopped.")
		return
	}
	if errors.Is(err, errNoFreshSession) {
		// Not an answer about what waits: the watcher asks again later,
		// once the command's own calls have renewed the session.
		writeCallError(w, http.StatusServiceUnavailable, "unavailable", "The run holds no fresh agent session right now. Ask again later.")
		return
	}
	if err != nil {
		writeCallError(w, http.StatusBadGateway, "unavailable", "The run's forwarder could not make the call.")
		return
	}
	if got.ContentType != "" {
		w.Header().Set("Content-Type", got.ContentType)
	}
	if got.RetryAfter != "" {
		w.Header().Set("Retry-After", got.RetryAfter)
	}
	w.WriteHeader(got.Status)
	_, _ = w.Write(got.Body)
}

// pass makes the call with the session's current token. A token the API
// refuses is handled as one the gateway refuses (see Refused): a session
// that ran out is replaced once, and the call is made again.
func (h *sessionCalls) pass(ctx context.Context, method, path, contentType string, body []byte) (sessionapi.Passed, error) {
	token, err := h.sess.token(ctx)
	if err != nil {
		return sessionapi.Passed{}, err
	}
	got, err := h.api.Pass(ctx, method, path, token, contentType, body)
	if err != nil || got.Status != http.StatusUnauthorized || pausedAnswer(got.Body) {
		// A paused session is not over: its answer goes to the command as
		// it is, and no other session is started.
		return got, err
	}
	token, again, err := h.sess.retry(ctx, token)
	if err != nil {
		return sessionapi.Passed{}, err
	}
	if !again {
		return got, nil
	}
	return h.api.Pass(ctx, method, path, token, contentType, body)
}

// errNoFreshSession is look's answer when the run holds no fresh session.
var errNoFreshSession = errors.New("no fresh agent session is held")

// look makes a read that only looks with the session held now
// (sessionSource.held). It starts no session, moves no end and replaces
// none the API refuses, so a command that makes no calls of its own does
// not keep the run's session alive because onecli watches it.
func (h *sessionCalls) look(ctx context.Context, method, path, contentType string, body []byte) (sessionapi.Passed, error) {
	token, ok := h.sess.heldToken()
	if !ok {
		return sessionapi.Passed{}, errNoFreshSession
	}
	return h.api.Pass(ctx, method, path, token, contentType, body)
}

// pausedAnswer reports whether a 401's body is the refusal of a paused
// session's token (see sessionPausedCode).
func pausedAnswer(body []byte) bool {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &e) == nil && e.Error.Code == sessionPausedCode
}

// relaySessionCalls is the Local of an enforce forwarder in front of a
// signed-in run's session forwarder at handle: the sandboxed agent can
// reach the enforce forwarder only, so its own onecli commands call it,
// and it hands each call on as it came. It adds nothing and decides
// nothing: the session forwarder checks the secret, the list and Origin.
func relaySessionCalls(handle string) http.Handler {
	u, _ := url.Parse(handle)
	client := &http.Client{Timeout: time.Minute, Transport: &http.Transport{Proxy: nil}}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := "http://" + u.Host + r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		// A call with no body says so. Handed on as a body of unknown
		// length, its end would arrive after the session forwarder
		// answered and closed, and the answer could be lost to the reset.
		body := r.Body
		if r.ContentLength == 0 {
			body = http.NoBody
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, target, body)
		if err != nil {
			notServed(w)
			return
		}
		req.ContentLength = r.ContentLength
		for _, k := range []string{"Content-Type", "Origin"} {
			if v := r.Header.Get(k); v != "" {
				req.Header.Set(k, v)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			// The session forwarder is gone: so is the run.
			notServed(w)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for _, k := range []string{"Content-Type", "Retry-After"} {
			if v := resp.Header.Get(k); v != "" {
				w.Header().Set(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 4<<20))
	})
}

// notServed is the one answer to every call the forwarder does not serve.
func notServed(w http.ResponseWriter) {
	writeCallError(w, http.StatusNotFound, sessionapi.NotServedCode, "Not found.")
}

// writeCallError writes an error of the forwarder's own, in the /v2 shape.
func writeCallError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message, "details": []any{}}})
}
