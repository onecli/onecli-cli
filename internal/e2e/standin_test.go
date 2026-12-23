package e2e

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// Fake credentials: only the stand-ins of this file know them.
const (
	fakeKey   = "oc_key_e2e_FAKE"
	fakeToken = "oc_agent_e2e_FAKE"
)

// Hosts no name server has (.test is reserved), so an answer from one can
// only have come through the stand-in gateway.
const (
	knownHost = "api.known.test"
	// strangerHost is served with a certificate of a CA nothing trusts.
	strangerHost = "api.stranger.test"
)

// authority is a certificate authority made for one test.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newAuthority(t *testing.T, name string) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &authority{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// leaf is a server certificate for host. Like the real gateway's, it names
// no revocation list.
func (a *authority) leaf(t *testing.T, host string) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, a.cert, &key.PublicKey, a.key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// seen is one call that reached the gateway, inside its TLS.
type seen struct {
	Host, Path string
	Header     http.Header
	Body       string
}

// gateway stands in for the OneCLI gateway: an HTTP proxy that takes a
// session's token, opens each tunnel's TLS with its own CA and answers.
type gateway struct {
	srv   *httptest.Server
	ca    *authority
	certs map[string]*tls.Certificate

	mu    sync.Mutex
	calls []seen
}

func newGateway(t *testing.T) *gateway {
	t.Helper()
	g := &gateway{ca: newAuthority(t, "OneCLI stand-in gateway CA")}
	g.certs = map[string]*tls.Certificate{
		knownHost:    g.ca.leaf(t, knownHost),
		strangerHost: newAuthority(t, "A CA nothing trusts").leaf(t, strangerHost),
	}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *gateway) address() string { return g.srv.Listener.Addr().String() }

func (g *gateway) seen() []seen {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]seen(nil), g.calls...)
}

func (g *gateway) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
		return
	}
	user := strings.TrimPrefix(r.Header.Get("Proxy-Authorization"), "Basic ")
	if plain, _ := base64.StdEncoding.DecodeString(user); !strings.HasSuffix(string(plain), ":"+fakeToken) {
		w.Header().Set("Proxy-Authenticate", `Basic realm="OneCLI"`)
		http.Error(w, "no session token", http.StatusProxyAuthRequired)
		return
	}
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
	host, _, _ := net.SplitHostPort(r.Host)
	cert := g.certs[host]
	if cert == nil {
		return // onecli's own probe: a tunnel it sends nothing in
	}
	g.answer(tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12}), host)
}

// answer serves the one call of a tunnel. /missing is a 404.
func (g *gateway) answer(conn *tls.Conn, host string) {
	r, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return // the client refused the certificate
	}
	body, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	g.calls = append(g.calls, seen{Host: host, Path: r.URL.Path, Header: r.Header, Body: string(body)})
	g.mu.Unlock()
	status, text := "200 OK", "answered by the stand-in"
	if r.URL.Path == "/missing" {
		status, text = "404 Not Found", "not here"
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 "+status+"\r\nX-Stand-In: gateway\r\nContent-Type: text/plain\r\nConnection: close\r\n\r\n"+text+"\n")
	_ = conn.Close() // says the TLS ends, which Windows' curl wants
}

// onecliAPI stands in for the OneCLI API: what exec asks it with a
// session's token, and with a key that starts a session.
type onecliAPI struct {
	url string

	mu      sync.Mutex
	started []api.NewSession
}

// sessions are the agent sessions it was asked to start.
func (a *onecliAPI) sessions() []api.NewSession {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.started)
}

// page is one page of a list, the only one.
type page[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"nextCursor"`
}

// serveJSON answers route with what answer returns, to a caller with
// credential.
func serveJSON[T any](mux *http.ServeMux, credential, route string, answer func(*http.Request) T) {
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"Not signed in.","details":[]}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(answer(r))
	})
}

func newAPI(t *testing.T, g *gateway) *onecliAPI {
	t.Helper()
	a := &onecliAPI{}
	vault := api.Vault{ID: "vlt_1", Name: "Team"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/gateway/ca", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(g.ca.pem) })
	serveJSON(mux, fakeToken, "GET /v2/agent-sessions/me", func(*http.Request) sessionapi.Self {
		return sessionapi.Self{ID: "ses_1", Name: "e2e", Vault: sessionapi.IDName{ID: vault.ID, Name: vault.Name},
			Gateway: sessionapi.Gateway{Address: g.address(), Scheme: "http"}}
	})
	serveJSON(mux, fakeToken, "GET /v2/agent-sessions/me/approvals", func(*http.Request) sessionapi.Waiting {
		return sessionapi.Waiting{Calls: []sessionapi.WaitingCall{}}
	})
	serveJSON(mux, fakeKey, "GET /v2/vaults", func(*http.Request) page[api.Vault] { return page[api.Vault]{Data: []api.Vault{vault}} })
	serveJSON(mux, fakeKey, "GET /v2/vaults/{id}", func(*http.Request) api.Vault { return vault })
	serveJSON(mux, fakeKey, "POST /v2/agent-sessions", func(r *http.Request) api.StartedSession {
		var in api.NewSession
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Errorf("the call that starts a session: %v", err)
		}
		a.mu.Lock()
		a.started = append(a.started, in)
		a.mu.Unlock()
		return api.StartedSession{
			AgentSession: api.AgentSession{ID: "ses_1", Name: "e2e", VaultID: vault.ID, Status: "live",
				Vault:     &api.SessionVault{ID: vault.ID, Name: vault.Name},
				ExpiresAt: new(time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339))},
			Token:   fakeToken,
			Gateway: api.Gateway{Address: g.address(), Scheme: "http"},
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a.url = srv.URL
	return a
}
