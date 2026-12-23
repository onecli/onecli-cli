// Package localproxy is the loopback forwarder between a command and the
// OneCLI gateway. The command's proxy settings point at it; it adds the
// gateway credential on the way out, so the command itself never holds it.
//
// It accepts CONNECT and plain-HTTP proxy requests from loopback peers
// only, can require a per-run password in Proxy-Authorization, and asks
// for the upstream (address, TLS, credential) on each new connection, so a
// long run picks up a renewed credential without a restart.
//
// A request sent to the forwarder itself ("GET /path", not through it) is
// never passed to the gateway. Server.Local answers it, when set.
//
// Where the gateway cannot be used as a proxy (a platform's own egress
// proxy refuses CONNECT, or breaks TLS inside it), Server.Address sends
// each request in the gateway's address form instead (see AddressForm and
// Detect).
package localproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// Username is the user name a command gives the forwarder with its
// password.
const Username = "onecli"

// dialTimeout bounds the dial and TLS handshake to the gateway.
const dialTimeout = 10 * time.Second

// headerTimeout bounds how long a command may take to send its request
// line and headers, so an idle connection cannot hold a goroutine open.
const headerTimeout = 30 * time.Second

// Upstream is where the forwarder sends a connection.
type Upstream struct {
	// Address is the gateway's host:port.
	Address string
	// TLS, when set, wraps the connection to the gateway in TLS.
	TLS *tls.Config
	// Auth is the Proxy-Authorization value the gateway gets.
	Auth string
	// password is the gateway credential's password, for a request that
	// names another user (see Server.Users).
	password string
}

// authAs is the Proxy-Authorization value for user, or Auth for "".
func (u Upstream) authAs(user string) string {
	if user == "" {
		return u.Auth
	}
	return BasicAuth(user, u.password)
}

// Gateway is the upstream for a gateway reached with scheme ("http" or
// "https") at address, with the proxy credential user:password. https
// verifies the gateway against the system roots.
func Gateway(scheme, address, user, password string) (Upstream, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return Upstream{}, fmt.Errorf("the gateway address is not host:port: %w", err)
	}
	u := Upstream{Address: address, Auth: BasicAuth(user, password), password: password}
	switch scheme {
	case "http":
	case "https":
		u.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	default:
		return Upstream{}, errors.New("the gateway scheme is not http or https")
	}
	return u, nil
}

// BasicAuth is the Basic authorization value for user and password.
func BasicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// Server forwards proxy requests to the gateway.
type Server struct {
	// Upstream returns where to send a new connection. It is called once
	// per connection, so it may return a renewed credential.
	Upstream func(context.Context) (Upstream, error)
	// Refused, when set, hears that the gateway refused u's credential
	// (407). It reports whether a request should be tried once more on a
	// new upstream: true after it got another credential. A request with a
	// body is not tried again; the next one is.
	Refused func(u Upstream) bool
	// Accepted, when set, hears that the gateway took u's credential: an
	// answer came back that was not a 407.
	Accepted func(u Upstream)
	// Throttled, when set, hears that the gateway refused to open a tunnel
	// because it blocks this address for a while (429 with its decision
	// "throttled"), and for how long when it said: 0 when it did not. The
	// answer still goes to the command as it came.
	Throttled func(wait time.Duration)
	// ClaimRequired, when set, hears that the gateway refused to open a
	// tunnel because the session's account is not claimed yet (403 with
	// its decision "claim_required"). The command sees only the status
	// of a refused CONNECT, never the gateway's reason.
	ClaimRequired func()
	// Decided, when set, hears what the gateway says it decided in each
	// answer the forwarder reads the head of: every answer in the address
	// form, and a plain request's through the proxy. It is not called for
	// an answer that names no decision.
	Decided func(decision string)
	// Tunnelled, when set, hears that a tunnel opened through the proxy.
	// What the gateway answers inside it is the command's alone to read:
	// Decided hears none of it.
	Tunnelled func()
	// Password, when set, must come with each request as the Basic
	// Proxy-Authorization of Username. Empty: no password is asked.
	Password string
	// Users, when set, reports whether a request may come with user in
	// place of Username (the password is the same). The gateway then gets
	// that user name with the upstream's password: it is how one command
	// names the service its calls are for, or has them held. Not set: only
	// Username.
	Users func(user string) bool
	// Local, when set, answers a request sent to the forwarder itself. It
	// is asked only when the request names this listener's own loopback
	// address and port as its Host, so a web page cannot reach it under a
	// name that resolves here. It asks for no password: what it serves
	// guards itself. Not set: such a request is answered 404.
	Local http.Handler
	// Address, when set, sends every request in the gateway's address form
	// instead of through its proxy (see AddressForm).
	Address *AddressForm
}

// maxLocalBody bounds the body of a request to Local.
const maxLocalBody = 1 << 20

// localTimeout bounds one whole exchange with Local.
const localTimeout = 2 * time.Minute

// Listen opens a listener on a free loopback port.
func Listen() (*net.TCPListener, error) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, fmt.Errorf("opening the local proxy port: %w", err)
	}
	return ln, nil
}

// Serve accepts connections on ln until it is closed.
func (s *Server) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

// handle bridges one connection to the gateway. CONNECT becomes a raw
// tunnel after the header swap; a plain-HTTP request is sent with
// Connection: close, so every request on the wire carries the credential.
func (s *Server) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	// The listener binds loopback already; this guards against a listener
	// handed over by mistake.
	if ra, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !ra.IP.IsLoopback() {
		return
	}
	br := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(headerTimeout))
	// A SOCKS client sends its version (4 or 5) and waits for an answer.
	// Closing now tells it no; reading on would hold it to the timeout.
	if v, err := br.Peek(1); err != nil || v[0] == 4 || v[0] == 5 {
		return
	}
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if req.Method != http.MethodConnect && !req.URL.IsAbs() {
		s.local(conn, req)
		return
	}
	// The tunnel that follows may idle as long as the command likes.
	_ = conn.SetReadDeadline(time.Time{})
	user, ok := s.authorized(req)
	if !ok {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n"+
			"Proxy-Authenticate: Basic realm=\"onecli\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	if s.Address != nil {
		s.serveAddress(conn, br, req, user)
		return
	}
	upstream, err := s.dial()
	if err != nil {
		_, _ = io.WriteString(conn, badGateway)
		return
	}
	defer func() { _ = upstream.conn.Close() }()

	// A request with no body can be sent again as it was.
	retryable := req.Method == http.MethodConnect || req.ContentLength == 0
	head, ubr, err := upstream.send(req, user)
	if err == nil && statusOf(head) == http.StatusProxyAuthRequired && s.Refused != nil &&
		s.Refused(upstream.u) && retryable {
		_ = upstream.conn.Close()
		if upstream, err = s.dial(); err != nil {
			_, _ = io.WriteString(conn, badGateway)
			return
		}
		head, ubr, err = upstream.send(req, user)
	}
	if err != nil {
		if req.Method == http.MethodConnect {
			_, _ = io.WriteString(conn, badGateway)
		}
		return
	}
	// Only a refused CONNECT is told about: the command sees just its
	// status. A plain request's answer carries the gateway's own words to
	// the command, and its 429 may be a rule's rate limit, which the
	// gateway marks "throttled" as well.
	decision, wait := decided(head)
	switch tunnel, status := req.Method == http.MethodConnect, statusOf(head); {
	case !tunnel:
		s.hear(decision)
	case s.Throttled != nil && decision == decisionThrottled && status == http.StatusTooManyRequests:
		s.Throttled(wait)
	case s.ClaimRequired != nil && decision == decisionClaimRequired:
		s.ClaimRequired()
	case s.Tunnelled != nil && status >= 200 && status < 300:
		s.Tunnelled()
	}
	if s.Accepted != nil && statusOf(head) != http.StatusProxyAuthRequired {
		s.Accepted(upstream.u)
	}
	if _, err := conn.Write(head); err != nil {
		return
	}

	// When the command finishes sending, pass the EOF on but keep reading:
	// return only when the answer ends, or a command that half-closes
	// after its request would lose the answer.
	go func() {
		_, _ = io.Copy(upstream.conn, br)
		if cw, ok := upstream.conn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}()
	_, _ = io.Copy(conn, ubr)
}

// local answers a request sent to the forwarder itself: one request, one
// answer, then the connection closes. Nothing of it reaches the gateway.
func (s *Server) local(conn net.Conn, req *http.Request) {
	_ = conn.SetDeadline(time.Now().Add(localTimeout))
	w := &localAnswer{header: http.Header{}, status: http.StatusOK}
	switch {
	case s.Local == nil:
		w.WriteHeader(http.StatusNotFound)
	case req.Host != conn.LocalAddr().String():
		w.WriteHeader(http.StatusForbidden)
	default:
		req.Body = http.MaxBytesReader(w, req.Body, maxLocalBody)
		req.RemoteAddr = conn.RemoteAddr().String()
		s.Local.ServeHTTP(w, req)
	}
	// What Local left of the request is read before the answer goes out
	// and the connection closes: closing over bytes nobody read resets the
	// connection, and the caller can lose the answer to that.
	_, _ = io.Copy(io.Discard, io.LimitReader(req.Body, maxLocalBody))
	w.header.Set("Content-Length", strconv.Itoa(w.body.Len()))
	w.header.Set("Connection", "close")
	var out bytes.Buffer
	fmt.Fprintf(&out, "HTTP/1.1 %d %s\r\n", w.status, http.StatusText(w.status))
	_ = w.header.Write(&out)
	out.WriteString("\r\n")
	out.Write(w.body.Bytes())
	_, _ = conn.Write(out.Bytes())
}

// localAnswer collects what Local answers, so it goes out whole.
type localAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *localAnswer) Header() http.Header         { return w.header }
func (w *localAnswer) WriteHeader(status int)      { w.status = status }
func (w *localAnswer) Write(p []byte) (int, error) { return w.body.Write(p) }

const badGateway = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"

// maxHead bounds the gateway's answer head the forwarder reads.
const maxHead = 64 << 10

// send writes req to the gateway with the credential (for user, when the
// request named one) and reads the head of the answer: the status line
// and headers, raw. The rest (a body, or the tunnel) is read from the
// returned reader.
func (u upstreamConn) send(req *http.Request, user string) ([]byte, *bufio.Reader, error) {
	var err error
	auth := u.u.authAs(user)
	if req.Method == http.MethodConnect {
		_, err = fmt.Fprintf(u.conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n",
			req.Host, req.Host, auth)
	} else {
		req.Header.Set("Proxy-Authorization", auth)
		// One request per connection: a keep-alive follow-up would ride
		// the raw pipe without the credential.
		req.Header.Set("Connection", "close")
		req.Close = true
		err = req.WriteProxy(u.conn)
	}
	if err != nil {
		return nil, nil, err
	}
	br := bufio.NewReader(u.conn)
	var head []byte
	partial := false // the last read ended mid line
	for {
		line, err := br.ReadSlice('\n')
		head = append(head, line...)
		if len(head) > maxHead {
			return nil, nil, errors.New("the gateway's answer head is too long")
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			partial = true
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !partial && strings.TrimRight(string(line), "\r\n") == "" {
			return head, br, nil
		}
		partial = false
	}
}

// statusOf is the status code in an answer head, or 0.
func statusOf(head []byte) int {
	_, rest, _ := strings.Cut(string(head), " ")
	if len(rest) < 3 {
		return 0
	}
	code, err := strconv.Atoi(rest[:3])
	if err != nil {
		return 0
	}
	return code
}

// decisionHeader is where the gateway names what it decided for a call.
const decisionHeader = "X-Onecli-Decision"

// What the gateway names in decisionHeader when it answers a call itself.
const (
	// decisionThrottled: the gateway answers 429 itself. On a CONNECT that
	// is its block of this address for a while. The upstream's own 429
	// carries no decision.
	decisionThrottled = "throttled"
	// decisionClaimRequired: the session's account waits for a person to
	// claim it, and the call would have gone out with no credential.
	decisionClaimRequired = "claim_required"
)

// DecisionNeedsApproval is what the gateway names for a call that needs a
// person's approval: one it kept and answered at once, one it could not
// keep any more of, and one it held and gave up on.
const DecisionNeedsApproval = "needs_approval"

// hear tells Decided of a decision the gateway named.
func (s *Server) hear(decision string) {
	if s.Decided != nil && decision != "" {
		s.Decided(decision)
	}
}

// decided is what the gateway says it decided in an answer head, "" when
// the answer is not its own, and the wait its Retry-After gives.
func decided(head []byte) (string, time.Duration) {
	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(head)))
	if _, err := tp.ReadLine(); err != nil {
		return "", 0
	}
	h, err := tp.ReadMIMEHeader()
	if err != nil {
		return "", 0
	}
	secs, _ := strconv.Atoi(h.Get("Retry-After"))
	return h.Get(decisionHeader), time.Duration(max(secs, 0)) * time.Second
}

// authorized reports whether req carries the password, when one is set,
// and the user name the gateway gets in place of the upstream's: "" for
// Username, else one Users accepts.
func (s *Server) authorized(req *http.Request) (string, bool) {
	if s.Password == "" {
		return "", true
	}
	raw, isBasic := strings.CutPrefix(req.Header.Get("Proxy-Authorization"), "Basic ")
	decoded, err := base64.StdEncoding.DecodeString(raw)
	user, password, hasColon := strings.Cut(string(decoded), ":")
	if subtle.ConstantTimeCompare([]byte(password), []byte(s.Password)) != 1 || !isBasic || err != nil || !hasColon {
		return "", false
	}
	switch {
	case user == Username:
		return "", true
	case s.Users != nil && s.Users(user):
		return user, true
	}
	return "", false
}

type upstreamConn struct {
	conn net.Conn
	u    Upstream
}

// dial opens a connection to the current upstream. Getting the upstream
// may renew a credential, so only the dial and handshake are timed.
func (s *Server) dial() (upstreamConn, error) {
	u, err := s.Upstream(context.Background())
	if err != nil {
		return upstreamConn{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	return dialUpstream(ctx, u)
}

// dialUpstream opens a connection to u, with TLS when u says, within ctx.
func dialUpstream(ctx context.Context, u Upstream) (upstreamConn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", u.Address)
	if err != nil {
		return upstreamConn{}, err
	}
	if u.TLS == nil {
		return upstreamConn{conn: conn, u: u}, nil
	}
	tc := tls.Client(conn, u.TLS)
	if err := tc.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return upstreamConn{}, err
	}
	return upstreamConn{conn: tc, u: u}, nil
}
