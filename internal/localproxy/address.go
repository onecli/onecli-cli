package localproxy

import (
	"bufio"
	"cmp"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AddressForm makes the forwarder send each request in the gateway's
// address form, https://<gateway>/r/<host>[:port]<path>?<query> with the
// session token as Authorization: Bearer, for a place where the gateway
// can be reached as a web address but not used as a proxy. The forwarder
// ends the command's TLS with CA, reads its HTTP/1.1 requests and sends
// them on as plain requests to the gateway.
type AddressForm struct {
	// CA signs the certificates the command sees for each host.
	CA *RunCA
	// Proxy is how the gateway is reached: the platform's own proxy
	// settings (http.ProxyFromEnvironment), nil for none.
	Proxy func(*http.Request) (*url.URL, error)
	// ServiceID, when set, names the service every request is for, where
	// more than one could serve it. The address form has no proxy user
	// name to carry it, so it goes in ServiceIDHeader.
	ServiceID string
	// Hold, when set, makes each request that needs approval wait on its
	// open connection instead of being kept: it goes with KeepHeader.
	Hold bool
	// UserSays, when set, reads a user name Server.Users accepted: the
	// service it names ("" for none) and whether it holds. A command that
	// asks the proxy for either (a nested onecli exec --service-id or
	// --hold) gets it on each of its requests: its service in place of
	// ServiceID, its hold added to Hold.
	UserSays func(user string) (serviceID string, hold bool)

	once      sync.Once
	transport *http.Transport
}

// ServiceIDHeader names the service one request is for, where more than
// one could serve it.
const ServiceIDHeader = "X-Onecli-Service-Id"

// KeepHeader says whether one request that needs approval is kept and
// answered at once. "false": it waits on its open connection.
const KeepHeader = "X-Onecli-Keep"

// calls is what the forwarder adds to each request of one connection.
type calls struct {
	// service is the service the requests are for, "" for none named.
	service string
	// hold makes the requests that need approval wait.
	hold bool
}

// addressPrefix starts the path of the address form.
const addressPrefix = "/r/"

// noUpgrade is the reason a request the address form cannot carry gets.
const noUpgrade = "onecli: the gateway's address form cannot carry a WebSocket or another protocol upgrade\n"

// client is the transport to the gateway, made with the first upstream's
// TLS settings (the roots it trusts; the name comes from each URL).
func (a *AddressForm) client(u Upstream) *http.Transport {
	a.once.Do(func() {
		var tc *tls.Config
		if u.TLS != nil {
			tc = u.TLS.Clone()
			tc.ServerName = ""
		}
		a.transport = &http.Transport{
			Proxy:               a.Proxy,
			DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
			TLSClientConfig:     tc,
			TLSHandshakeTimeout: dialTimeout,
			// The command's own Accept-Encoding goes on as it is, and its
			// answer comes back as the upstream sent it.
			DisableCompression:  true,
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
		}
	})
	return a.transport
}

// base is the gateway's own address for u, without a default port: the
// start the gateway's rewritten links carry.
func base(u Upstream) string {
	scheme, port := "http", "80"
	if u.TLS != nil {
		scheme, port = "https", "443"
	}
	host, p, err := net.SplitHostPort(u.Address)
	if err != nil || p != port {
		return scheme + "://" + u.Address
	}
	return scheme + "://" + hostOnly(host)
}

// hostOnly brackets an IPv6 host.
func hostOnly(host string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// authority is host:port as the address form names it: the port only
// when it is not defaultPort.
func authority(hostport, defaultPort string) string {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	if port == defaultPort {
		return hostOnly(host)
	}
	return net.JoinHostPort(host, port)
}

// serveAddress serves one connection from the command in the address
// form: a CONNECT becomes a TLS session the forwarder ends, with any
// number of requests; a plain-HTTP proxy request is one request.
func (s *Server) serveAddress(conn net.Conn, br *bufio.Reader, req *http.Request, user string) {
	says := calls{service: s.Address.ServiceID, hold: s.Address.Hold}
	if user != "" && s.Address.UserSays != nil {
		service, hold := s.Address.UserSays(user)
		says = calls{service: cmp.Or(service, says.service), hold: hold || says.hold}
	}
	if req.Method != http.MethodConnect {
		port := req.URL.Port()
		if port == "" {
			port = "80"
		}
		s.forwardAddress(conn, req, authority(net.JoinHostPort(req.URL.Hostname(), port), "80"), says, false)
		return
	}
	host, _, err := net.SplitHostPort(req.Host)
	if err != nil {
		_, _ = io.WriteString(conn, badGateway)
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	tc := tls.Server(&bufferedConn{Conn: conn, r: br}, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			name := hello.ServerName
			if name == "" {
				name = host
			}
			return s.Address.CA.leaf(name)
		},
	})
	_ = tc.SetDeadline(time.Now().Add(headerTimeout))
	if err := tc.Handshake(); err != nil {
		return
	}
	target := authority(req.Host, "443")
	tbr := bufio.NewReader(tc)
	for {
		_ = tc.SetReadDeadline(time.Now().Add(headerTimeout))
		r, err := http.ReadRequest(tbr)
		if err != nil {
			return
		}
		_ = tc.SetDeadline(time.Time{})
		if !s.forwardAddress(tc, r, target, says, true) {
			return
		}
	}
}

// bufferedConn reads what the request's reader holds before the rest of
// the connection: a client may send its TLS hello right after CONNECT.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// forwardAddress sends r to the gateway in the address form for target,
// with what says adds, and writes the answer to w. It reports whether the
// connection may carry another request.
func (s *Server) forwardAddress(w io.Writer, r *http.Request, target string, says calls, keepAlive bool) bool {
	if upgrade(r.Header) {
		writeRefusal(w, noUpgrade)
		return false
	}
	if strings.EqualFold(r.Header.Get("Expect"), "100-continue") {
		// Asked for before the body is sent; the gateway gets the body
		// with its request.
		if _, err := io.WriteString(w, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			return false
		}
	}
	retryable := r.ContentLength == 0
	resp, u, err := s.sendAddress(r, target, says)
	if err == nil && gatewayRefused(resp) && s.Refused != nil && s.Refused(u) && retryable {
		_ = resp.Body.Close()
		resp, u, err = s.sendAddress(r, target, says)
	}
	if err != nil {
		writeRefusal(w, "onecli: the gateway could not be reached at its address: "+oneLine(err)+"\n")
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if s.Accepted != nil && !gatewayRefused(resp) {
		s.Accepted(u)
	}
	s.hear(resp.Header.Get(decisionHeader))
	answerHeaders(resp.Header, base(u)+addressPrefix)
	resp.Proto, resp.ProtoMajor, resp.ProtoMinor = "HTTP/1.1", 1, 1
	keepAlive = keepAlive && !r.Close && !resp.Close
	resp.Close = !keepAlive
	if resp.ContentLength < 0 && keepAlive {
		// A body of unknown length is sent chunked, so the connection
		// can carry the next request.
		resp.TransferEncoding = []string{"chunked"}
	}
	if err := resp.Write(w); err != nil {
		return false
	}
	// What the gateway did not read of the request is read here, so the
	// next request starts where it should.
	_, _ = io.Copy(io.Discard, r.Body)
	return keepAlive
}

// gatewayChallenge is the WWW-Authenticate the gateway answers with when
// it refuses the session's token on the address form. An app's own 401
// carries the app's challenge, or none.
const gatewayChallenge = `Bearer realm="OneCLI Gateway"`

// gatewayRefused reports whether resp is the gateway refusing the token,
// not an app refusing a call the gateway sent on.
func gatewayRefused(resp *http.Response) bool {
	return resp.StatusCode == http.StatusUnauthorized && slices.Contains(resp.Header.Values("WWW-Authenticate"), gatewayChallenge)
}

// sendAddress sends r to the current upstream's address form, with what
// says adds.
func (s *Server) sendAddress(r *http.Request, target string, says calls) (*http.Response, Upstream, error) {
	u, err := s.Upstream(r.Context())
	if err != nil {
		return nil, u, err
	}
	path := r.URL.EscapedPath()
	if path == "" || path[0] != '/' {
		path = "/" + path
	}
	raw := base(u) + addressPrefix + target + path
	if r.URL.RawQuery != "" {
		raw += "?" + r.URL.RawQuery
	}
	out, err := http.NewRequestWithContext(r.Context(), r.Method, raw, r.Body)
	if err != nil {
		return nil, u, err
	}
	out.ContentLength = r.ContentLength
	if r.ContentLength == 0 {
		out.Body = http.NoBody
	}
	out.Header = requestHeaders(r.Header)
	out.Header.Set("Authorization", "Bearer "+u.password)
	if says.service != "" {
		out.Header.Set(ServiceIDHeader, says.service)
	}
	if says.hold {
		out.Header.Set(KeepHeader, "false")
	}
	resp, err := s.Address.client(u).RoundTrip(out)
	return resp, u, err
}

// upgrade reports whether h asks to switch protocols, which a plain
// request to the gateway cannot carry.
func upgrade(h http.Header) bool {
	if h.Get("Upgrade") != "" {
		return true
	}
	for _, v := range h.Values("Connection") {
		for t := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), "upgrade") {
				return true
			}
		}
	}
	return false
}

// hopHeaders never pass the forwarder, either way.
var hopHeaders = []string{
	"Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Expect",
}

// dropHop removes the hop-by-hop headers of h, those its Connection
// names, and every Proxy-* header.
func dropHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for t := range strings.SplitSeq(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				h.Del(t)
			}
		}
	}
	for _, k := range hopHeaders {
		h.Del(k)
	}
	for k := range h {
		if strings.HasPrefix(k, "Proxy-") {
			delete(h, k)
		}
	}
}

// requestHeaders are the headers of the command's request that go to the
// gateway. The command's own Authorization is replaced by the token. Its
// own ServiceIDHeader goes on, as it does through the proxy: the gateway
// reads it on the address form too. --service-id replaces it. Its own
// KeepHeader goes on the same way, and --hold replaces it.
func requestHeaders(in http.Header) http.Header {
	h := in.Clone()
	dropHop(h)
	h.Del("Authorization")
	return h
}

// answerHeaders makes the gateway's answer headers the command's: no hop
// headers, and Location and Link that name the address form (prefix, or
// its path alone) back on the host they are for.
func answerHeaders(h http.Header, prefix string) {
	dropHop(h)
	for _, k := range []string{"Location", "Link"} {
		vals := h.Values(k)
		for i, v := range vals {
			v = strings.ReplaceAll(v, prefix, "https://")
			if k == "Location" && strings.HasPrefix(v, addressPrefix) {
				v = "https://" + strings.TrimPrefix(v, addressPrefix)
			}
			vals[i] = v
		}
	}
}

// writeRefusal answers 502 with a one-line reason and closes.
func writeRefusal(w io.Writer, reason string) {
	_, _ = fmt.Fprintf(w, "HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/plain; charset=utf-8\r\n"+
		"Content-Length: %s\r\nConnection: close\r\n\r\n%s", strconv.Itoa(len(reason)), reason)
}

// oneLine is err's text on one line, without what a server might put in.
func oneLine(err error) string {
	return strings.Join(strings.Fields(textproto.TrimString(err.Error())), " ")
}
