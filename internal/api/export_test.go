package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sync"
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
// the waits it asked for. onSleep, when set, runs in each wait first.
func RecordSleeps(t *testing.T, onSleep ...func()) *Sleeps {
	orig := sleep
	rec := &Sleeps{}
	sleep = func(ctx context.Context, d time.Duration) error {
		rec.mu.Lock()
		rec.waits = append(rec.waits, d)
		rec.mu.Unlock()
		for _, f := range onSleep {
			f()
		}
		return ctx.Err()
	}
	t.Cleanup(func() { sleep = orig })
	return rec
}

// Sleeps is what RecordSleeps saw, safe to read from any goroutine.
type Sleeps struct {
	mu    sync.Mutex
	waits []time.Duration
}

// Waits answers the waits asked for so far.
func (s *Sleeps) Waits() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.waits)
}
