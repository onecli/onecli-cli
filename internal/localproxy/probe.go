package localproxy

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Way is how a command's calls reach the gateway.
type Way int

const (
	// WayProxy: the gateway is the command's proxy (CONNECT through it).
	WayProxy Way = iota
	// WayAddress: the proxy path is blocked here, and the forwarder sends
	// each request in the gateway's address form (see AddressForm).
	WayAddress
)

// String is the way's name, as a dry run shows it.
func (w Way) String() string {
	if w == WayAddress {
		return "address"
	}
	return "proxy"
}

// probeTimeout bounds each half of Detect.
const probeTimeout = 5 * time.Second

// Detect tells which way to use with u, before a command runs. It opens
// one tunnel to target through the gateway, as the forwarder would, and
// keeps the proxy unless that path is blocked: the dial, the TLS
// handshake or the CONNECT failed, or something other than the gateway
// refused it. Then it asks the address form once, through proxy (the
// platform's own settings), and uses it when the gateway answers there.
//
// A refused credential (401 or 407) keeps the proxy, so a dead token
// stays a dead-token error. So does a place where neither way answers:
// the command then fails as it would have.
func Detect(ctx context.Context, u Upstream, target string, proxy func(*http.Request) (*url.URL, error)) Way {
	if !proxyBlocked(ctx, u, target) {
		return WayProxy
	}
	if addressAnswers(ctx, u, target, proxy) {
		return WayAddress
	}
	return WayProxy
}

// proxyBlocked reports whether a CONNECT to target through u fails in a
// way the gateway did not decide.
func proxyBlocked(ctx context.Context, u Upstream, target string) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	c, err := dialUpstream(ctx, u)
	if err != nil {
		return true
	}
	defer func() { _ = c.conn.Close() }()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(dl)
	}
	if _, err := fmt.Fprintf(c.conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n",
		target, target, u.Auth); err != nil {
		return true
	}
	resp, err := http.ReadResponse(bufio.NewReader(c.conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return true
	}
	_ = resp.Body.Close()
	return !gatewayAnswered(resp)
}

// gatewayAnswered reports whether resp is the gateway's own answer to a
// probe: success, a decision it names, or a refused credential.
func gatewayAnswered(resp *http.Response) bool {
	switch {
	case resp.StatusCode/100 == 2, resp.Header.Get(decisionHeader) != "":
		return true
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusProxyAuthRequired:
		return true
	}
	return false
}

// addressAnswers reports whether the gateway answers its address form
// for target, with a credential it does not refuse. Which answer it is
// does not matter otherwise: a host the session has no service for is refused by
// the gateway, and nothing is sent on.
func addressAnswers(ctx context.Context, u Upstream, target string, proxy func(*http.Request) (*url.URL, error)) bool {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	a := &AddressForm{Proxy: proxy}
	tr := a.client(u)
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, base(u)+addressPrefix+authority(target, "443")+"/", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+u.password)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusProxyAuthRequired:
		return false
	case resp.Header.Get(decisionHeader) != "":
		return true
	}
	// A 5xx with no decision is a proxy on the way failing, not the gateway.
	return resp.StatusCode < http.StatusInternalServerError
}
