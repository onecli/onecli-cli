// Package testnet keeps a package's tests on this machine.
package testnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
)

// Refusal is in the error of a dial the guard refused.
const Refusal = "tests call only this machine"

// LoopbackOnly makes http.DefaultTransport dial loopback addresses only,
// with no proxy. The API clients copy that transport when they are made,
// so after this a test that builds a client from an empty config, which
// names the hosted API, gets a refused connection and never a call to
// the real service. Call it from a package's TestMain.
//
// The guard itself is tested once, in internal/cli (the test of a client
// made from an empty config). The other packages call this same function
// from their TestMain and do not test it again.
func LoopbackOnly() error {
	tr, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return errors.New("http.DefaultTransport is not a *http.Transport: the tests cannot be kept on this machine")
	}
	tr.Proxy = nil
	tr.DialContext = dial
	// No test asks a name server anything: a name the machine's own hosts
	// file does not hold is refused, and counted (see Lookups).
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		lookups.Add(1)
		return nil, fmt.Errorf("%s: a test asked a name server", Refusal)
	}}
	return nil
}

// lookups counts the times a test asked a name server for a name.
var lookups atomic.Int64

// Lookups is how many times the tests of this process have asked a name
// server for a name since LoopbackOnly. A test that must make none reads
// it before and after.
func Lookups() int64 { return lookups.Load() }

// dial dials addr only when it is a loopback address.
func dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("a test tried to reach %s: %s", addr, Refusal)
	}
	return (&net.Dialer{}).DialContext(ctx, network, addr)
}
