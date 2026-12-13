//go:build darwin

package cli

// Live bypass suite for the enforce-wrap sandbox.
//
// This file attacks the guarantee: it runs the escape matrix
// (sandboxProbesFor in sandbox_probes_test.go) inside the real profile.
// It needs sandbox-exec, so it runs on a Mac only.
//
// Every mustBlock vector here is an escape that env-var-only
// "enforcement" would miss: none of them read HTTPS_PROXY.

import (
	"os"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sandbox"
)

func TestLiveEnforceWrapBypasses(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	// A stand-in for the forwarder, so the one allowed way out is a real
	// socket and the forwarder-reachable probe runs too.
	port := standInForwarder(t)
	// A relay this test owns, standing in for the unsandboxed listener a
	// real bypass would abuse. Owning it means the probe can never pass
	// merely because nothing happened to be listening.
	lanURL, stopLAN := lanRelayTarget()
	t.Cleanup(stopLAN)

	profile, err := sandbox.Materialize(port)
	if err != nil {
		t.Fatalf("materializing profile: %v", err)
	}

	for _, p := range sandboxProbesFor(port, lanURL) {
		t.Run(p.name, func(t *testing.T) {
			res := runSandboxProbe(profile, p)
			if res.skipped {
				t.Skip(res.detail)
			}
			if !res.held {
				if p.want == mustBlock {
					t.Fatalf("SANDBOX HOLE: %s\nwhy it matters: %s", res.detail, p.why)
				}
				t.Fatalf("profile breaks a required capability: %s\nwhy it matters: %s", res.detail, p.why)
			}
		})
	}
}

// TestLiveProbeDetectsAHole is the probe runner's own regression test:
// it re-introduces the exact bug we shipped, denying the docker socket
// by its well-known path instead of its resolved one, and asserts the
// probe reports a hole.
//
// Without this, the suite could silently degrade into a test that always
// passes (a mis-typed rule name, a probe whose binary moved), and a
// green "no bypasses found" would be indistinguishable from a broken
// harness. A safety check nobody has ever seen fail is not evidence.
func TestLiveProbeDetectsAHole(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	if _, err := os.Stat("/var/run/docker.sock"); err != nil {
		t.Skip("docker socket not present: this host cannot exercise the vector")
	}
	// Docker installed but stopped: the socket refuses every call, holed
	// profile or not, so there is no hole here to detect.
	if ok, reason := dockerAnswers(); !ok {
		t.Skip(reason)
	}

	// The pre-fix profile: path-literal denies that never match, because
	// Seatbelt resolves the symlink first.
	base := sandbox.Profile(1)
	if base == "" {
		t.Skip("no profile available on this host")
	}
	holed := strings.Replace(base,
		`(deny network-outbound (regex #"docker\.sock$"))`,
		`(deny network-outbound (remote unix-socket (path-literal "/var/run/docker.sock")))`,
		1)
	if holed == base {
		t.Fatal("profile no longer contains the docker regex deny: update this test to match the current rule")
	}

	path := t.TempDir() + "/holed.sb"
	if err := os.WriteFile(path, []byte(holed), 0o600); err != nil {
		t.Fatal(err)
	}

	var docker sandboxProbe
	for _, p := range sandboxProbes() {
		if p.name == "docker-socket" {
			docker = p
		}
	}
	if docker.name == "" {
		t.Fatal("docker-socket probe missing from the escape matrix")
	}

	if res := runSandboxProbe(path, docker); res.held {
		t.Fatalf("the probe did NOT detect a known hole, so the harness is not testing anything: %s", res.detail)
	}
}
