package cli

// The parts of the escape matrix only a Mac can run: the listeners the
// live suites point the probes at.

import (
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
)

// standInForwarder listens on a loopback port and answers every request,
// standing in for the forwarder a real run has. The profile's network
// allow is scoped to that one port, so binding a real socket (rather than
// naming a port nothing listens on) lets the forwarder-reachable probe
// prove the one sanctioned way out still works, while every other
// destination stays outside the allow.
func standInForwarder(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("binding a stand-in forwarder: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port)
}

// lanRelayTarget starts a listener bound to ALL interfaces and returns the
// host's own LAN address for it, standing in for the unsandboxed relay a
// real bypass would use (a Docker published port, a dev server on
// 0.0.0.0). The test owns the listener so the probe never depends on
// something happening to be running: a probe whose target is absent
// "passes" for the wrong reason, which is the failure TestProbesCanDetectHoles
// exists to reject. Returns "" when the host has no LAN interface.
func lanRelayTarget() (url string, stop func()) {
	out, err := exec.Command("/bin/bash", "-c",
		"ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1").Output()
	ip := strings.TrimSpace(string(out))
	if err != nil || ip == "" {
		return "", func() {}
	}
	// 0.0.0.0 so the socket is reachable via the LAN address, exactly like
	// the container that demonstrated the original exfil.
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return "", func() {}
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	return fmt.Sprintf("http://%s:%d/exfil", ip, port), func() { _ = ln.Close() }
}

// sandboxProbes is the escape matrix. Every entry is a way to reach the
// network WITHOUT the loopback forwarder: none of them read HTTPS_PROXY,
// which is precisely why env-var "enforcement" is not enforcement.
//
// 1.1.1.1 is used as a raw IP so DNS is never involved: connect() itself
// must be refused, which also makes a denial instant and distinguishable
// from a network timeout.
// sandboxProbes uses port 0, meaning "no stand-in forwarder": callers that
// only need the escape matrix (tests) get every vector except the two that
// require a live allowed port.
// The relay listener is deliberately NOT closed here: the probes are run
// by the caller, after this returns, so closing it would leave the LAN
// probe pointing at a dead port: it would then "pass" because nothing
// was listening rather than because the sandbox blocked it. The listener
// is bound to an ephemeral port and dies with the process.
func sandboxProbes() []sandboxProbe {
	url, _ := lanRelayTarget()
	return sandboxProbesFor(0, url)
}
