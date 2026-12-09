package api_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/sessionapi"
)

// The session's client decides its proxy as the person's client does: a
// company proxy is used (behind one, connect must reach the API as login
// does), and the gateway never is.
func TestTheSessionClientSkipsTheGatewayProxyOnly(t *testing.T) {
	for _, user := range []string{"x:oc_agent_abc_DEF123", "onecli:RUNPASS", "service-svc_1:RUNPASS", ""} {
		name := "plain"
		if user != "" {
			name = "gateway_" + strings.SplitN(user, ":", 2)[0]
		}
		t.Run(name, func(t *testing.T) {
			var direct, proxied atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// A proxied request carries the absolute URL.
				if r.URL.IsAbs() {
					proxied.Add(1)
				} else {
					direct.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"ses_1","name":"n","vault":{"id":"vlt_1","name":"Team"},"expiresAt":null,"gateway":{"address":"gw.example.com:10255","scheme":"http"}}`))
			}))
			defer srv.Close()
			pu, _ := url.Parse(srv.URL)
			if name, pass, ok := strings.Cut(user, ":"); ok {
				pu.User = url.UserPassword(name, pass)
			}
			api.SetEnvProxy(t, pu)
			t.Setenv("SSL_CERT_FILE", "")
			if _, err := sessionapi.New(srv.URL).Me(t.Context(), "oc_agent_token"); err != nil {
				t.Fatal(err)
			}
			if user != "" && (proxied.Load() != 0 || direct.Load() != 1) {
				t.Fatalf("the session's call went through the gateway proxy (proxied=%d direct=%d)", proxied.Load(), direct.Load())
			}
			if user == "" && (proxied.Load() != 1 || direct.Load() != 0) {
				t.Fatalf("a plain proxy from the environment was dropped (proxied=%d direct=%d)", proxied.Load(), direct.Load())
			}
		})
	}
}
