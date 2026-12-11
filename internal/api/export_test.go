package api

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// SetEnvProxy makes u the proxy the environment names, for one test. Go
// reads the proxy variables once per process and never proxies a loopback
// address, so a test cannot do this through the environment.
func SetEnvProxy(t *testing.T, u *url.URL) {
	orig := envProxy
	envProxy = func(*http.Request) (*url.URL, error) { return u, nil }
	t.Cleanup(func() { envProxy = orig })
}

// RecordSleeps makes the client's waits instant for one test and answers
// the waits it asked for.
func RecordSleeps(t *testing.T) *[]time.Duration {
	orig := sleep
	var waits []time.Duration
	sleep = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		return ctx.Err()
	}
	t.Cleanup(func() { sleep = orig })
	return &waits
}
