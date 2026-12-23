package localproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// start serves s on a loopback port and returns its address.
func start(t *testing.T, s *Server) string {
	t.Helper()
	ln, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = s.Serve(ln) }()
	return ln.Addr().String()
}

// static is an Upstream func that always answers u.
func static(u Upstream) func(context.Context) (Upstream, error) {
	return func(context.Context) (Upstream, error) { return u, nil }
}

// send writes one raw request to the forwarder and returns all it answers.
func send(t *testing.T, addr, raw string) string {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, raw); err != nil {
		t.Fatal(err)
	}
	resp, _ := io.ReadAll(conn)
	return string(resp)
}

// recorder is a fake gateway that records the Proxy-Authorization it got.
func recorder(t *testing.T, got *atomic.Value) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(srv.Close)
	return srv
}

const plainGet = "GET http://example.com/hello HTTP/1.1\r\nHost: example.com\r\n%s\r\n"

func TestPlainHTTPGetsTheCredential(t *testing.T) {
	var got atomic.Value
	gw := recorder(t, &got)
	auth := BasicAuth("x", "oc_agent_tok")
	addr := start(t, &Server{Upstream: static(Upstream{Address: gw.Listener.Addr().String(), Auth: auth})})

	if resp := send(t, addr, fmt.Sprintf(plainGet, "")); !strings.Contains(resp, "200 OK") {
		t.Fatalf("response %q", resp)
	}
	if got.Load() != auth {
		t.Fatalf("gateway saw Proxy-Authorization %q", got.Load())
	}
}

func TestPasswordIsRequiredAndNotPassedOn(t *testing.T) {
	var got atomic.Value
	gw := recorder(t, &got)
	auth := BasicAuth("x", "oc_agent_tok")
	addr := start(t, &Server{Password: "runpass", Upstream: static(Upstream{Address: gw.Listener.Addr().String(), Auth: auth})})

	for name, header := range map[string]string{
		"none":  "",
		"wrong": "Proxy-Authorization: " + BasicAuth(Username, "guess") + "\r\n",
		"user":  "Proxy-Authorization: " + BasicAuth("someone", "runpass") + "\r\n",
	} {
		if resp := send(t, addr, fmt.Sprintf(plainGet, header)); !strings.HasPrefix(resp, "HTTP/1.1 407") {
			t.Errorf("%s: response %q, want 407", name, resp)
		}
	}
	if got.Load() != nil {
		t.Fatal("a refused request reached the gateway")
	}

	header := "Proxy-Authorization: " + BasicAuth(Username, "runpass") + "\r\n"
	if resp := send(t, addr, fmt.Sprintf(plainGet, header)); !strings.Contains(resp, "200 OK") {
		t.Fatalf("response %q", resp)
	}
	if got.Load() != auth {
		t.Fatalf("gateway saw %q, want the gateway credential and not the run password", got.Load())
	}
}

func TestConnectSwapsTheHeadersThenTunnels(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	preamble := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		buf := make([]byte, 4096)
		n, _ := conn.Read(buf)
		preamble <- string(buf[:n])
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		n, _ = conn.Read(buf)
		_, _ = conn.Write(buf[:n])
	}()

	auth := BasicAuth("x", "oc_agent_tok")
	addr := start(t, &Server{Password: "runpass", Upstream: static(Upstream{Address: ln.Addr().String(), Auth: auth})})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = fmt.Fprintf(conn, "CONNECT db.example.com:443 HTTP/1.1\r\nHost: db.example.com:443\r\nProxy-Authorization: %s\r\n\r\n",
		BasicAuth(Username, "runpass"))

	got := <-preamble
	if !strings.Contains(got, "CONNECT db.example.com:443 HTTP/1.1") || !strings.Contains(got, "Proxy-Authorization: "+auth) {
		t.Fatalf("gateway preamble %q", got)
	}
	if strings.Contains(got, "runpass") || strings.Contains(got, BasicAuth(Username, "runpass")) {
		t.Fatalf("the run password reached the gateway: %q", got)
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:n]), "200 Connection Established") {
		t.Fatalf("client saw %q (%v)", buf[:n], err)
	}
	_, _ = io.WriteString(conn, "tunneled-bytes")
	n, err = conn.Read(buf)
	if err != nil || string(buf[:n]) != "tunneled-bytes" {
		t.Fatalf("echo %q (%v)", buf[:n], err)
	}
}

func TestTLSUpstream(t *testing.T) {
	var got atomic.Value
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.Header.Get("Proxy-Authorization"))
		_, _ = io.WriteString(w, "ok")
	}))
	defer gw.Close()
	roots := x509.NewCertPool()
	roots.AddCert(gw.Certificate())
	auth := BasicAuth("x", "oc_agent_tok")
	addr := start(t, &Server{Upstream: static(Upstream{
		Address: gw.Listener.Addr().String(), Auth: auth,
		TLS: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12},
	})})

	if resp := send(t, addr, fmt.Sprintf(plainGet, "")); !strings.Contains(resp, "200 OK") {
		t.Fatalf("response %q", resp)
	}
	if got.Load() != auth {
		t.Fatalf("gateway saw %q", got.Load())
	}
}

func TestUntrustedTLSUpstreamIs502(t *testing.T) {
	gw := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("an untrusted gateway was sent the request")
	}))
	defer gw.Close()
	u, err := Gateway("https", gw.Listener.Addr().String(), "x", "oc_agent_tok")
	if err != nil {
		t.Fatal(err)
	}
	addr := start(t, &Server{Upstream: static(u)})
	if resp := send(t, addr, fmt.Sprintf(plainGet, "")); !strings.HasPrefix(resp, "HTTP/1.1 502") {
		t.Fatalf("response %q, want 502", resp)
	}
}

func TestUpstreamIsAskedOnEachConnection(t *testing.T) {
	var got atomic.Value
	gw := recorder(t, &got)
	var n atomic.Int32
	addr := start(t, &Server{Upstream: func(context.Context) (Upstream, error) {
		i := n.Add(1)
		return Upstream{Address: gw.Listener.Addr().String(), Auth: BasicAuth("x", fmt.Sprintf("oc_agent_%d", i))}, nil
	}})
	for i := 1; i <= 2; i++ {
		send(t, addr, fmt.Sprintf(plainGet, ""))
		if want := BasicAuth("x", fmt.Sprintf("oc_agent_%d", i)); got.Load() != want {
			t.Fatalf("connection %d: gateway saw %q, want the renewed credential", i, got.Load())
		}
	}
}

func TestUpstreamErrorOrDeadGatewayIs502(t *testing.T) {
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := dead.Addr().String()
	_ = dead.Close()
	for name, up := range map[string]func(context.Context) (Upstream, error){
		"dead gateway":   static(Upstream{Address: deadAddr}),
		"upstream error": func(context.Context) (Upstream, error) { return Upstream{}, errors.New("no session") },
	} {
		addr := start(t, &Server{Upstream: up})
		resp := send(t, addr, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
		if !strings.HasPrefix(resp, "HTTP/1.1 502") {
			t.Errorf("%s: response %q, want 502", name, resp)
		}
	}
}

// Claude Code's sandbox is told the forwarder is its SOCKS proxy too, so
// that it opens none of its own. A SOCKS client sends a few bytes and waits:
// it is hung up on at once, and the gateway hears nothing.
func TestASOCKSClientIsHungUpOnAtOnce(t *testing.T) {
	addr := start(t, &Server{Upstream: func(context.Context) (Upstream, error) {
		t.Error("a SOCKS client reached the gateway")
		return Upstream{}, errors.New("unused")
	}})
	for name, hello := range map[string]string{"SOCKS5": "\x05\x01\x00", "SOCKS4": "\x04\x01\x01\xbb"} {
		began := time.Now()
		if got := send(t, addr, hello); got != "" {
			t.Errorf("%s was answered %q", name, got)
		}
		if took := time.Since(began); took > headerTimeout/2 {
			t.Errorf("%s waited %v for its no", name, took)
		}
	}
}

func TestGateway(t *testing.T) {
	u, err := Gateway("http", "gw.example.com:10255", "x", "oc_agent_tok")
	if err != nil || u.TLS != nil || u.Address != "gw.example.com:10255" || u.Auth != BasicAuth("x", "oc_agent_tok") {
		t.Fatalf("http: %+v %v", u, err)
	}
	u, err = Gateway("https", "gw.example.com:443", "x", "oc_agent_tok")
	if err != nil || u.TLS == nil || u.TLS.ServerName != "gw.example.com" {
		t.Fatalf("https: %+v %v", u, err)
	}
	for _, bad := range [][2]string{{"ftp", "gw:1"}, {"http", "no-port"}} {
		if _, err := Gateway(bad[0], bad[1], "x", "y"); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}

// refusingGateway answers CONNECT with 407 unless it carries good, and
// tunnels (echo) once it does. It counts the CONNECTs it got.
func refusingGateway(t *testing.T, good string, n *atomic.Int32) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, 4096)
				k, _ := conn.Read(buf)
				n.Add(1)
				if !strings.Contains(string(buf[:k]), "Proxy-Authorization: "+good+"\r\n") {
					_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
					return
				}
				_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
				k, _ = conn.Read(buf)
				_, _ = conn.Write(buf[:k])
			}()
		}
	}()
	return ln.Addr().String()
}

// A refused credential is reported, and when Refused got another one the
// same CONNECT is tried once more with it: the command sees the tunnel.
// Accepted hears only the credential the gateway took.
func TestRefusedCredentialIsReplacedAndTriedOnce(t *testing.T) {
	var n atomic.Int32
	good := BasicAuth("x", "oc_agent_new")
	gw := refusingGateway(t, good, &n)
	var cur atomic.Value
	cur.Store(BasicAuth("x", "oc_agent_old"))
	var refused, accepted []string
	addr := start(t, &Server{
		Upstream: func(context.Context) (Upstream, error) { return Upstream{Address: gw, Auth: cur.Load().(string)}, nil },
		Accepted: func(u Upstream) { accepted = append(accepted, u.Auth) },
		Refused: func(u Upstream) bool {
			refused = append(refused, u.Auth)
			cur.Store(good)
			return true
		},
	})
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n")
	buf := make([]byte, 4096)
	k, err := conn.Read(buf)
	if err != nil || !strings.Contains(string(buf[:k]), "200 Connection Established") {
		t.Fatalf("client saw %q (%v)", buf[:k], err)
	}
	_, _ = io.WriteString(conn, "tunneled")
	if k, _ = conn.Read(buf); string(buf[:k]) != "tunneled" {
		t.Fatalf("echo %q", buf[:k])
	}
	if len(refused) != 1 || refused[0] != BasicAuth("x", "oc_agent_old") || n.Load() != 2 {
		t.Fatalf("refused %v, %d CONNECTs", refused, n.Load())
	}
	if len(accepted) != 1 || accepted[0] != good {
		t.Fatalf("accepted %v", accepted)
	}
}

// When Refused has no other credential, the command gets the 407 and no
// second try is made.
func TestRefusedWithNoReplacementPassesThe407(t *testing.T) {
	var n atomic.Int32
	gw := refusingGateway(t, BasicAuth("x", "oc_agent_never"), &n)
	addr := start(t, &Server{
		Upstream: static(Upstream{Address: gw, Auth: BasicAuth("x", "oc_agent_old")}),
		Refused:  func(Upstream) bool { return false },
	})
	got := send(t, addr, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n")
	if !strings.HasPrefix(got, "HTTP/1.1 407") || n.Load() != 1 {
		t.Fatalf("client saw %q after %d CONNECTs", got, n.Load())
	}
}

func TestStatusOf(t *testing.T) {
	for head, want := range map[string]int{
		"HTTP/1.1 407 Proxy Authentication Required\r\n\r\n": 407,
		"HTTP/1.0 200 OK\r\n\r\n":                            200,
		"garbage":                                            0,
	} {
		if got := statusOf([]byte(head)); got != want {
			t.Errorf("statusOf(%q) = %d, want %d", head, got, want)
		}
	}
}

// A request may name another user Users accepts, with the same password:
// the gateway gets that user with the gateway credential's password.
func TestAnAcceptedUserIsPassedOnWithTheGatewayPassword(t *testing.T) {
	var got atomic.Value
	gw := recorder(t, &got)
	up, err := Gateway("http", gw.Listener.Addr().String(), "x", "oc_agent_tok")
	if err != nil {
		t.Fatal(err)
	}
	addr := start(t, &Server{Password: "runpass", Upstream: static(up),
		Users: func(user string) bool { return user == "service-svc_1" }})

	cases := []struct {
		name, user, password string
		want                 string
	}{
		{name: "the forwarder's own user", user: Username, password: "runpass", want: BasicAuth("x", "oc_agent_tok")},
		{name: "an accepted user", user: "service-svc_1", password: "runpass", want: BasicAuth("service-svc_1", "oc_agent_tok")},
		{name: "an accepted user, wrong password", user: "service-svc_1", password: "guess"},
		{name: "a user nobody accepts", user: "service-other", password: "runpass"},
		{name: "a password with a colon in the user's place", user: "runpass", password: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got.Store("")
			header := "Proxy-Authorization: " + BasicAuth(tc.user, tc.password) + "\r\n"
			resp := send(t, addr, fmt.Sprintf(plainGet, header))
			if tc.want == "" {
				if !strings.HasPrefix(resp, "HTTP/1.1 407") || got.Load() != "" {
					t.Fatalf("response %q, gateway saw %q", resp, got.Load())
				}
				return
			}
			if !strings.Contains(resp, "200 OK") || got.Load() != tc.want {
				t.Fatalf("response %q, gateway saw %q, want %q", resp, got.Load(), tc.want)
			}
		})
	}
}

const localGet = "GET /hello?x=1 HTTP/1.1\r\nHost: %s\r\n\r\n"

// A request sent to the forwarder itself is answered by Local and never
// reaches the gateway. It must name the forwarder's own address.
func TestARequestToTheForwarderItselfIsAnsweredLocally(t *testing.T) {
	var got atomic.Value
	gw := recorder(t, &got)
	up := Upstream{Address: gw.Listener.Addr().String(), Auth: BasicAuth("x", "oc_agent_tok")}
	local := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "local "+r.URL.Path+" "+r.URL.RawQuery)
	})
	addr := start(t, &Server{Password: "runpass", Upstream: static(up), Local: local})
	_, port, _ := net.SplitHostPort(addr)

	resp := send(t, addr, fmt.Sprintf(localGet, addr))
	if !strings.HasPrefix(resp, "HTTP/1.1 202 Accepted\r\n") || !strings.HasSuffix(resp, "\r\n\r\nlocal /hello x=1") ||
		!strings.Contains(resp, "Connection: close\r\n") {
		t.Fatalf("response %q", resp)
	}
	for name, host := range map[string]string{
		"a name that resolves here": "rebind.example.com:" + port,
		"localhost":                 "localhost:" + port,
		"another port":              "127.0.0.1:1",
		"no port":                   "127.0.0.1",
	} {
		if resp := send(t, addr, fmt.Sprintf(localGet, host)); !strings.HasPrefix(resp, "HTTP/1.1 403") {
			t.Errorf("%s: response %q, want 403", name, resp)
		}
	}
	// With no Local, and for the enforce forwarder that asks no password,
	// it is a 404: never a call passed to the gateway with the credential.
	bare := start(t, &Server{Upstream: static(up)})
	if resp := send(t, bare, fmt.Sprintf(localGet, bare)); !strings.HasPrefix(resp, "HTTP/1.1 404") {
		t.Errorf("no Local: response %q, want 404", resp)
	}
	if got.Load() != nil {
		t.Fatalf("a local request reached the gateway with %q", got.Load())
	}
	// A body over the limit is not handed over whole.
	big := start(t, &Server{Upstream: static(up), Local: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
	})})
	body := strings.Repeat("a", maxLocalBody+1)
	resp = send(t, big, fmt.Sprintf("POST /x HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", big, len(body), body))
	if !strings.HasPrefix(resp, "HTTP/1.1 413") {
		t.Errorf("a body over the limit: response %.40q, want 413", resp)
	}
}

// The gateway's own block of this address is heard, with its wait, and the
// answer still reaches the command as it came. A 429 of anything else is
// not one. A tunnel it refuses to an unclaimed account is heard too: the
// command sees only the status. A plain request's answer carries the
// gateway's own words to the command, so neither is heard on one: a 429
// there may be a rule's rate limit, which carries the same mark.
func TestThrottledIsHeardOnlyForTheGatewaysOwnBlock(t *testing.T) {
	const unclaimed = "HTTP/1.1 403 Forbidden\r\nx-onecli-decision: claim_required\r\nContent-Length: 0\r\n\r\n"
	const throttled = "HTTP/1.1 429 Too Many Requests\r\nx-onecli-decision: throttled\r\nretry-after: 290\r\nContent-Length: 0\r\n\r\n"
	for name, tt := range map[string]struct {
		head string
		want []time.Duration
		// claim says ClaimRequired is heard. plain sends a plain request,
		// not a CONNECT.
		claim, plain bool
	}{
		"a tunnel refused before the claim": {head: unclaimed, claim: true},
		"a plain call refused before it":    {head: unclaimed, plain: true},
		"a 403 of the gateway for a rule":   {head: "HTTP/1.1 403 Forbidden\r\nx-onecli-decision: blocked\r\nContent-Length: 0\r\n\r\n"},
		"the upstream's own 403":            {head: "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n"},
		"a block named with another status": {head: "HTTP/1.1 403 Forbidden\r\nx-onecli-decision: throttled\r\nContent-Length: 0\r\n\r\n"},
		"the gateway blocks this address":   {head: throttled, want: []time.Duration{290 * time.Second}},
		"a plain call answered 429":         {head: throttled, plain: true},
		"no wait given":                     {head: "HTTP/1.1 429 Too Many Requests\r\nx-onecli-decision: throttled\r\nContent-Length: 0\r\n\r\n", want: []time.Duration{0}},
		"a 429 marked otherwise":            {head: "HTTP/1.1 429 Too Many Requests\r\nx-onecli-decision: rate_limited\r\nretry-after: 9\r\nContent-Length: 0\r\n\r\n"},
		"the upstream's own 429":            {head: "HTTP/1.1 429 Too Many Requests\r\nRetry-After: 9\r\nContent-Length: 0\r\n\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			gw, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = gw.Close() })
			go func() {
				conn, err := gw.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_, _ = conn.Read(make([]byte, 4096))
				_, _ = io.WriteString(conn, tt.head)
			}()
			heard := make(chan time.Duration, 1)
			var claims atomic.Int32
			addr := start(t, &Server{
				Upstream:      func(context.Context) (Upstream, error) { return Upstream{Address: gw.Addr().String(), Auth: "x"}, nil },
				Throttled:     func(wait time.Duration) { heard <- wait },
				ClaimRequired: func() { claims.Add(1) },
			})
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			request := "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n"
			if tt.plain {
				request = fmt.Sprintf(plainGet, "")
			}
			_, _ = io.WriteString(conn, request)
			got, _ := io.ReadAll(conn)
			if string(got) != tt.head {
				t.Fatalf("the command saw %q", got)
			}
			if (claims.Load() == 1) != tt.claim {
				t.Fatalf("the refusal before the claim was heard %d times", claims.Load())
			}
			var waits []time.Duration
			select {
			case w := <-heard:
				waits = append(waits, w)
			default:
			}
			if !slices.Equal(waits, tt.want) {
				t.Fatalf("heard %v, want %v", waits, tt.want)
			}
		})
	}
}

// Through the proxy the forwarder reads the head of a plain request's
// answer, and hears the decision the gateway names there. A tunnel that
// opens is heard as one: what is answered inside it is not read. A tunnel
// the gateway refuses is neither.
func TestDecisionsAndTunnelsAreHeard(t *testing.T) {
	const pending = "HTTP/1.1 403 Forbidden\r\nx-onecli-decision: needs_approval\r\nContent-Length: 0\r\n\r\n"
	for name, tt := range map[string]struct {
		head    string
		plain   bool
		decided []string
		tunnels int32
	}{
		"a plain call that needs approval": {head: pending, plain: true, decided: []string{DecisionNeedsApproval}},
		"a plain call the gateway blocks": {head: "HTTP/1.1 403 Forbidden\r\nx-onecli-decision: blocked\r\nContent-Length: 0\r\n\r\n",
			plain: true, decided: []string{"blocked"}},
		"a plain call the service answers": {head: "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n", plain: true},
		"a tunnel that opens":              {head: "HTTP/1.1 200 Connection Established\r\n\r\n", tunnels: 1},
		"a tunnel the gateway refuses":     {head: pending},
	} {
		t.Run(name, func(t *testing.T) {
			gw, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = gw.Close() })
			go func() {
				conn, err := gw.Accept()
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				_, _ = conn.Read(make([]byte, 4096))
				_, _ = io.WriteString(conn, tt.head)
			}()
			var mu sync.Mutex
			var decided []string
			var tunnels atomic.Int32
			addr := start(t, &Server{
				Upstream:  static(Upstream{Address: gw.Addr().String(), Auth: "x"}),
				Decided:   func(decision string) { mu.Lock(); decided = append(decided, decision); mu.Unlock() },
				Tunnelled: func() { tunnels.Add(1) },
			})
			request := "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n"
			if tt.plain {
				request = fmt.Sprintf(plainGet, "")
			}
			if got := send(t, addr, request); got != tt.head {
				t.Fatalf("the command saw %q", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(decided, tt.decided) || tunnels.Load() != tt.tunnels {
				t.Fatalf("heard %q and %d tunnels, want %q and %d", decided, tunnels.Load(), tt.decided, tt.tunnels)
			}
		})
	}
}

// Local may answer without reading the request's body (a refusal does).
// The forwarder reads what is left before it answers and closes, so the
// caller still gets the answer: closing over unread bytes resets the
// connection, and on Linux that can take the answer with it.
func TestALocalAnswerComesWholeWhenTheBodyWasNotRead(t *testing.T) {
	addr := start(t, &Server{
		Upstream: func(context.Context) (Upstream, error) { return Upstream{}, errors.New("unused") },
		Local: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "no")
		}),
	})
	for range 50 {
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		// The head first, the body after: as a caller that sends a body
		// of unknown length does.
		if _, err := fmt.Fprintf(conn, "POST /x HTTP/1.1\r\nHost: %s\r\nTransfer-Encoding: chunked\r\n\r\n", addr); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
		chunk := strings.Repeat("a", 32<<10)
		if _, err := fmt.Fprintf(conn, "%x\r\n%s\r\n0\r\n\r\n", len(chunk), chunk); err != nil {
			t.Fatalf("sending the body: %v", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("reading the answer: %v", err)
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		_ = conn.Close()
		if err != nil || resp.StatusCode != http.StatusForbidden || string(got) != "no" {
			t.Fatalf("answer %d %q, %v", resp.StatusCode, got, err)
		}
	}
}
