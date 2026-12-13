//go:build !windows

package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shortSocketDir returns a folder short enough for a unix socket path
// (macOS caps it at 104 bytes, which t.TempDir often passes).
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// stoppedDockerSocket leaves a socket file nothing listens on: what Docker
// Desktop leaves behind when it is installed but not running.
func stoppedDockerSocket(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "docker.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	_ = l.Close()
	return path
}

func useDockerSocket(t *testing.T, path string) {
	t.Helper()
	old := dockerSocket
	dockerSocket = path
	t.Cleanup(func() { dockerSocket = old })
}

func TestDockerAnswers(t *testing.T) {
	t.Run("a daemon listens", func(t *testing.T) {
		path := filepath.Join(shortSocketDir(t), "docker.sock")
		l, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		useDockerSocket(t, path)
		if ok, reason := dockerAnswers(); !ok {
			t.Fatalf("a listening socket must run the probe, got skip: %s", reason)
		}
	})

	t.Run("Docker installed but stopped", func(t *testing.T) {
		useDockerSocket(t, stoppedDockerSocket(t, shortSocketDir(t)))
		ok, reason := dockerAnswers()
		if ok || !strings.Contains(reason, "Docker is not running") {
			t.Fatalf("a socket nothing listens on must skip, got ok=%v reason=%q", ok, reason)
		}
	})

	t.Run("socket link to nowhere", func(t *testing.T) {
		// Docker Desktop's /var/run/docker.sock is a link into ~/.docker/run.
		dir := shortSocketDir(t)
		link := filepath.Join(dir, "docker.sock")
		if err := os.Symlink(filepath.Join(dir, "gone", "docker.sock"), link); err != nil {
			t.Fatal(err)
		}
		useDockerSocket(t, link)
		if ok, _ := dockerAnswers(); ok {
			t.Fatal("a link to a missing socket must skip")
		}
	})

	t.Run("any other error runs the probe", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores folder permissions")
		}
		// A folder this user cannot enter: the dial fails with a permission
		// error, as it would inside a sandbox that denies the socket. A skip
		// here would hide a socket the probe could have reached.
		dir := shortSocketDir(t)
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0o700); err != nil {
			t.Fatal(err)
		}
		path := stoppedDockerSocket(t, locked)
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
		useDockerSocket(t, path)
		if ok, reason := dockerAnswers(); !ok {
			t.Fatalf("a permission error must run the probe, got skip: %s", reason)
		}
	})
}

// The probe runner itself, not only the tests around it, skips the
// docker-socket probe when Docker is stopped, instead of reporting an "ok"
// that proved nothing.
func TestDockerProbeIsSkippedWhenDockerIsStopped(t *testing.T) {
	socket := stoppedDockerSocket(t, shortSocketDir(t))
	home := throwawayHome(t)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache")) // the inert app bundle
	useDockerSocket(t, socket)

	for _, p := range sandboxProbesFor(0, "") {
		if p.name != "docker-socket" {
			continue
		}
		// The precondition answers before any sandbox launches, so the
		// profile path is never read.
		res := runSandboxProbe(filepath.Join(home, "unused.sb"), p)
		if !res.skipped || !strings.Contains(res.detail, "Docker is not running") {
			t.Fatalf("want a skip that says Docker is not running, got skipped=%v detail=%q", res.skipped, res.detail)
		}
		return
	}
	t.Fatal("docker-socket probe missing from the escape matrix")
}
