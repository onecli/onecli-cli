// Package localproxy is the loopback forwarder between a command and the
// OneCLI gateway. The command's proxy settings point at it; it adds the
// gateway credential on the way out, so the command itself never holds it.
//
// It accepts CONNECT and plain-HTTP proxy requests from loopback peers
// only, can require a per-run password in Proxy-Authorization, and asks
// for the upstream (address, TLS, credential) on each new connection, so a
// long run picks up a renewed credential without a restart.
package localproxy

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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
}

// Gateway is the upstream for a gateway reached with scheme ("http" or
// "https") at address, with the proxy credential user:password. https
// verifies the gateway against the system roots.
func Gateway(scheme, address, user, password string) (Upstream, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return Upstream{}, fmt.Errorf("the gateway address is not host:port: %w", err)
	}
	u := Upstream{Address: address, Auth: BasicAuth(user, password)}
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
	// Password, when set, must come with each request as the Basic
	// Proxy-Authorization of Username. Empty: no password is asked.
	Password string
}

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
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	// The tunnel that follows may idle as long as the command likes.
	_ = conn.SetReadDeadline(time.Time{})
	if !s.authorized(req) {
		_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n"+
			"Proxy-Authenticate: Basic realm=\"onecli\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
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
	head, ubr, err := upstream.send(req)
	if err == nil && statusOf(head) == http.StatusProxyAuthRequired && s.Refused != nil &&
		s.Refused(upstream.u) && retryable {
		_ = upstream.conn.Close()
		if upstream, err = s.dial(); err != nil {
			_, _ = io.WriteString(conn, badGateway)
			return
		}
		head, ubr, err = upstream.send(req)
	}
	if err != nil {
		if req.Method == http.MethodConnect {
			_, _ = io.WriteString(conn, badGateway)
		}
		return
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

const badGateway = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"

// maxHead bounds the gateway's answer head the forwarder reads.
const maxHead = 64 << 10

// send writes req to the gateway with the credential and reads the head of
// the answer: the status line and headers, raw. The rest (a body, or the
// tunnel) is read from the returned reader.
func (u upstreamConn) send(req *http.Request) ([]byte, *bufio.Reader, error) {
	var err error
	if req.Method == http.MethodConnect {
		_, err = fmt.Fprintf(u.conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n",
			req.Host, req.Host, u.u.Auth)
	} else {
		req.Header.Set("Proxy-Authorization", u.u.Auth)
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

// authorized reports whether req carries the password, when one is set.
func (s *Server) authorized(req *http.Request) bool {
	if s.Password == "" {
		return true
	}
	got := req.Header.Get("Proxy-Authorization")
	want := BasicAuth(Username, s.Password)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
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
