package api

import (
	"net/http"
	"net/url"
	"testing"
)

// SetEnvProxy makes u the proxy the environment names, for one test. Go
// reads the proxy variables once per process and never proxies a loopback
// address, so a test cannot do this through the environment.
func SetEnvProxy(t *testing.T, u *url.URL) {
	orig := envProxy
	envProxy = func(*http.Request) (*url.URL, error) { return u, nil }
	t.Cleanup(func() { envProxy = orig })
}
