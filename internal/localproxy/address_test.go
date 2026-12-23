package localproxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

const addrToken = "oc_agent_addr_TOKEN"

// seen is what the stub gateway got for one address-form request.
type seen struct {
	path, query string
	header      http.Header
}

// addressGateway is a stub gateway that refuses CONNECT, as a platform's
// egress proxy in front of it would, and serves the address form: it
// checks the bearer token, records the request, and answers by path.
type addressGateway struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []seen
}

func newAddressGateway(t *testing.T) *addressGateway {
	t.Helper()
	g := &addressGateway{}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			http.Error(w, "CONNECT is not allowed here", http.StatusForbidden)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+addrToken {
			w.Header().Set(decisionHeader, "unauthenticated")
			w.Header().Set("WWW-Authenticate", gatewayChallenge)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		g.mu.Lock()
		g.seen = append(g.seen, seen{r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone()})
		g.mu.Unlock()
		self := "https://" + r.Host + "/r/"
		switch rest, _ := strings.CutPrefix(r.URL.Path, "/r/api.example.com"); rest {
		case "/redirect":
			w.Header().Set("Location", self+"cdn.example.net/file?x=1")
			w.Header().Set("Link", "<"+self+"api.example.com/items?page=2>; rel=\"next\"")
			w.WriteHeader(http.StatusFound)
		case "/app-401":
			// The app refuses the call the gateway sent on: its own 401.
			w.Header().Set("WWW-Authenticate", `Bearer realm="api.example.com"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "/needs-approval":
			// The gateway kept the call for a person's approval.
			w.Header().Set(decisionHeader, DecisionNeedsApproval)
			w.WriteHeader(http.StatusForbidden)
		case "/echo":
			// Both ways at once, as a streaming upstream answers.
			_ = http.NewResponseController(w).EnableFullDuplex()
			_, _ = io.Copy(w, r.Body)
		default:
			_, _ = io.WriteString(w, "hello from "+r.URL.Path)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

// upstream is how the forwarder reaches the stub: TLS, trusting its
// certificate, with the token as the proxy password.
func (g *addressGateway) upstream(t *testing.T) Upstream {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(g.srv.Certificate())
	u, err := Gateway("https", g.srv.Listener.Addr().String(), "x", addrToken)
	if err != nil {
		t.Fatal(err)
	}
	u.TLS.RootCAs = pool
	return u
}

func (g *addressGateway) last(t *testing.T) seen {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.seen) == 0 {
		t.Fatal("the gateway got no request")
	}
	return g.seen[len(g.seen)-1]
}

// addressClient starts a forwarder in the address form in front of g and
// returns a client set up as exec sets up a command: the forwarder as its
// proxy, with the password, trusting the run's CA.
func addressClient(t *testing.T, g *addressGateway) *http.Client {
	t.Helper()
	return addressClientFor(t, g, "svc_1")
}

func addressClientFor(t *testing.T, g *addressGateway, serviceID string) *http.Client {
	t.Helper()
	return addressClientWith(t, &Server{Upstream: static(g.upstream(t)), Address: &AddressForm{Says: sessionenv.ProxyName{ServiceID: serviceID}}})
}

// addressClientWith is addressClientFor with the forwarder s, given its
// password and the run's CA here.
func addressClientWith(t *testing.T, s *Server) *http.Client {
	t.Helper()
	ca, err := NewRunCA()
	if err != nil {
		t.Fatal(err)
	}
	s.Password, s.Address.CA = "pw", ca
	addr := start(t, s)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca.PEM()) {
		t.Fatal("the run's CA PEM holds no certificate")
	}
	tr := &http.Transport{
		Proxy:           http.ProxyURL(&url.URL{Scheme: "http", User: url.UserPassword(Username, "pw"), Host: addr}),
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func TestAddressFormCarriesACallEndToEnd(t *testing.T) {
	g := newAddressGateway(t)
	c := addressClient(t, g)

	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/models?limit=2", nil)
	req.Header.Set("Authorization", "Bearer the-commands-own")
	req.Header.Set("X-Keep", "yes")
	req.Header.Set("Connection", "X-Hop")
	req.Header.Set("X-Hop", "dropped")
	req.Header.Set("Proxy-Foo", "dropped")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello from /r/api.example.com/v1/models" {
		t.Fatalf("answer %d %q", resp.StatusCode, body)
	}
	if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 ||
		resp.TLS.PeerCertificates[0].DNSNames[0] != "api.example.com" || resp.TLS.NegotiatedProtocol == "h2" {
		t.Fatalf("the command's TLS: %+v", resp.TLS)
	}

	got := g.last(t)
	if got.path != "/r/api.example.com/v1/models" || got.query != "limit=2" {
		t.Errorf("the gateway got %s?%s", got.path, got.query)
	}
	if a := got.header.Values("Authorization"); len(a) != 1 || a[0] != "Bearer "+addrToken {
		t.Errorf("the gateway got Authorization %q, want only the session token", a)
	}
	if got.header.Get("X-Keep") != "yes" || got.header.Get(ServiceIDHeader) != "svc_1" {
		t.Errorf("the gateway lost a header: %v", got.header)
	}
	for _, k := range []string{"X-Hop", "Proxy-Foo", "Proxy-Authorization"} {
		if got.header.Get(k) != "" {
			t.Errorf("%s went upstream", k)
		}
	}
}

func TestAddressFormMapsLocationAndLinkBack(t *testing.T) {
	g := newAddressGateway(t)
	resp, err := addressClient(t, g).Get("https://api.example.com/redirect")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "https://cdn.example.net/file?x=1" {
		t.Errorf("Location %q", loc)
	}
	if link := resp.Header.Get("Link"); link != `<https://api.example.com/items?page=2>; rel="next"` {
		t.Errorf("Link %q", link)
	}
}

func TestAnswerHeadersMapsARelativeLocation(t *testing.T) {
	h := http.Header{"Location": {"/r/api.example.com:8443/x"}, "Connection": {"close"}, "Proxy-Agent": {"gw"}}
	answerHeaders(h, "https://gw.example/r/")
	if h.Get("Location") != "https://api.example.com:8443/x" || h.Get("Connection") != "" || h.Get("Proxy-Agent") != "" {
		t.Fatalf("headers %v", h)
	}
}

func TestAddressFormStreamsALargeBodyBothWays(t *testing.T) {
	g := newAddressGateway(t)
	c := addressClient(t, g)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 1<<19) // 8 MiB
	pr, pw := io.Pipe()
	go func() {
		// Written in pieces, with no length: the forwarder must stream it.
		for i := 0; i < len(payload); i += 64 << 10 {
			if _, err := pw.Write(payload[i:min(i+64<<10, len(payload))]); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()
	resp, err := c.Post("https://api.example.com/echo", "application/octet-stream", pr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, resp.Body)
	if err != nil || n != int64(len(payload)) {
		t.Fatalf("echoed %d bytes, err %v", n, err)
	}
	want := sha256.Sum256(payload)
	if !bytes.Equal(h.Sum(nil), want[:]) {
		t.Fatal("the echoed body differs")
	}
}

func TestAddressFormRefusesAWebSocket(t *testing.T) {
	g := newAddressGateway(t)
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/socket", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	resp, err := addressClient(t, g).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "WebSocket") ||
		strings.Count(string(body), "\n") != 1 {
		t.Fatalf("answer %d %q", resp.StatusCode, body)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.seen) != 0 {
		t.Fatal("the upgrade reached the gateway")
	}
}

func TestAddressFormMapsAPlainHTTPRequest(t *testing.T) {
	g := newAddressGateway(t)
	resp, err := addressClient(t, g).Get("http://api.example.com:8080/plain?a=b")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := g.last(t); got.path != "/r/api.example.com:8080/plain" || got.query != "a=b" {
		t.Fatalf("the gateway got %s?%s", got.path, got.query)
	}
}

// connectGateway is a stub gateway whose CONNECT answer is status (with
// the gateway's decision header when decided), and whose address form
// answers addressStatus.
func connectGateway(t *testing.T, status int, decided bool, addressStatus int) Upstream {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			if decided {
				w.Header().Set(decisionHeader, "unauthenticated")
			}
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(addressStatus)
	}))
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	u, err := Gateway("https", srv.Listener.Addr().String(), "x", addrToken)
	if err != nil {
		t.Fatal(err)
	}
	u.TLS.RootCAs = pool
	return u
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name    string
		connect int
		decided bool
		address int
		want    Way
	}{
		{name: "the tunnel opens", connect: http.StatusOK, address: http.StatusOK, want: WayProxy},
		{name: "CONNECT refused, the address form answers", connect: http.StatusForbidden, address: http.StatusForbidden, want: WayAddress},
		{name: "a dead token (407) stays on the proxy", connect: http.StatusProxyAuthRequired, address: http.StatusOK, want: WayProxy},
		{name: "a dead token (401) stays on the proxy", connect: http.StatusUnauthorized, address: http.StatusOK, want: WayProxy},
		{name: "the gateway's own refusal stays on the proxy", connect: http.StatusForbidden, decided: true, address: http.StatusOK, want: WayProxy},
		{name: "CONNECT refused and the token dead there too", connect: http.StatusForbidden, address: http.StatusUnauthorized, want: WayProxy},
		{name: "CONNECT refused and a proxy failing on the way", connect: http.StatusForbidden, address: http.StatusBadGateway, want: WayProxy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := connectGateway(t, tc.connect, tc.decided, tc.address)
			if got := Detect(t.Context(), u, "api.example.com:443", nil); got != tc.want {
				t.Fatalf("Detect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectSwitchesWhenTLSToTheGatewayIsBroken(t *testing.T) {
	g := newAddressGateway(t)
	u := g.upstream(t)
	// A middlebox that ends TLS with its own certificate breaks the
	// handshake on the proxy path; the address form, through the
	// platform's proxy, still answers.
	broken := u
	broken.TLS = &tls.Config{ServerName: "127.0.0.1", RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12}
	if !proxyBlocked(t.Context(), broken, "api.example.com:443") {
		t.Fatal("a broken handshake is not a blocked proxy")
	}
	if !addressAnswers(t.Context(), u, "api.example.com:443", nil) {
		t.Fatal("the address form did not answer")
	}
	// A gateway nobody listens at: neither way, so the proxy stays.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := u
	dead.Address = ln.Addr().String()
	_ = ln.Close()
	if Detect(context.Background(), dead, "api.example.com:443", nil) != WayProxy {
		t.Fatal("switched with no way answering")
	}
}

func TestAddressFormKeepsTheCommandsOwnServiceHeader(t *testing.T) {
	g := newAddressGateway(t)
	c := addressClientFor(t, g, "")

	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/models", nil)
	req.Header.Set(ServiceIDHeader, "svc_own")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := g.last(t).header.Get(ServiceIDHeader); got != "svc_own" {
		t.Errorf("the gateway got %s %q, want the command's own", ServiceIDHeader, got)
	}
}

// The forwarder says the run and the command of exec on each request,
// the command as base64url with no padding, in place of what the command
// sent under those names itself. With neither to say, the command's own
// headers go on, and its own X-OneCLI-Keep goes on either way.
func TestAddressFormSaysTheRunAndTheCommand(t *testing.T) {
	const run, encoded = "AAAAAAAAAAAAAAAAAAAAAA", "ZWNobyA-Pz8_"
	for _, tc := range []struct {
		says         sessionenv.ProxyName
		run, command string
	}{
		{says: sessionenv.ProxyName{Run: run, Command: "echo >???"}, run: run, command: encoded},
		{says: sessionenv.ProxyName{ServiceID: "svc_1", Run: run, Command: "echo >???"}, run: run, command: encoded},
		{says: sessionenv.ProxyName{ServiceID: "svc_1"}, run: "own-run", command: "b3du"},
		{run: "own-run", command: "b3du"},
	} {
		g := newAddressGateway(t)
		c := addressClientWith(t, &Server{Upstream: static(g.upstream(t)), Address: &AddressForm{Says: tc.says}})
		req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1/models", nil)
		req.Header.Set(RunHeader, "own-run")
		req.Header.Set(CommandHeader, "b3du")
		req.Header.Set("X-OneCLI-Keep", "false")
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		got := g.last(t).header
		if r, c := got.Values(RunHeader), got.Values(CommandHeader); len(r) != 1 || r[0] != tc.run || len(c) != 1 || c[0] != tc.command {
			t.Errorf("%+v: the gateway got %s %q and %s %q, want %q and %q", tc.says, RunHeader, r, CommandHeader, c, tc.run, tc.command)
		}
		if got.Get(ServiceIDHeader) != tc.says.ServiceID || got.Get("X-OneCLI-Keep") != "false" {
			t.Errorf("%+v: the gateway got %v", tc.says, got)
		}
	}
}

// Only the gateway's own refusal of the token is a refused token: an
// app's 401 goes to the command as it is, sent once, and the session is
// kept.
func TestAddressFormAppRefusalIsNotATokenRefusal(t *testing.T) {
	g := newAddressGateway(t)
	good := g.upstream(t)
	dead := good
	dead.password = "oc_agent_dead"
	var mu sync.Mutex
	current, refused := dead, 0
	c := addressClientWith(t, &Server{
		Upstream: func(context.Context) (Upstream, error) {
			mu.Lock()
			defer mu.Unlock()
			return current, nil
		},
		Refused: func(Upstream) bool {
			mu.Lock()
			defer mu.Unlock()
			refused++
			current = good
			return true
		},
		Address: &AddressForm{},
	})
	get := func(path string) int {
		t.Helper()
		resp, err := c.Get("https://api.example.com" + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// The gateway refuses the dead token: a new one is taken, and the
	// call is sent again with it.
	if code := get("/first"); code != http.StatusOK || refused != 1 {
		t.Fatalf("after the gateway's refusal: status %d, refused %d times, want 200 and 1", code, refused)
	}
	g.mu.Lock()
	before := len(g.seen)
	g.mu.Unlock()
	if code := get("/app-401"); code != http.StatusUnauthorized {
		t.Fatalf("the app's 401 came back as %d", code)
	}
	g.mu.Lock()
	sent := len(g.seen) - before
	g.mu.Unlock()
	if refused != 1 || sent != 1 {
		t.Fatalf("the app's 401: refused %d times and sent %d times, want 1 and 1", refused, sent)
	}
}

// In the address form the forwarder reads every answer, so it hears each
// decision the gateway names, and no call goes past it in a tunnel.
func TestAddressFormHearsEachDecision(t *testing.T) {
	g := newAddressGateway(t)
	var mu sync.Mutex
	var heard []string
	var tunnels atomic.Int32
	c := addressClientWith(t, &Server{
		Upstream:  static(g.upstream(t)),
		Decided:   func(decision string) { mu.Lock(); heard = append(heard, decision); mu.Unlock() },
		Tunnelled: func() { tunnels.Add(1) },
		Address:   &AddressForm{},
	})
	for _, path := range []string{"/items", "/needs-approval", "/items"} {
		resp, err := c.Get("https://api.example.com" + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(heard, []string{DecisionNeedsApproval}) || tunnels.Load() != 0 {
		t.Fatalf("heard %q and %d tunnels, want the one decision the gateway named", heard, tunnels.Load())
	}
}
