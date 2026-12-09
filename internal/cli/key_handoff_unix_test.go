//go:build !windows

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

// The real binary, with the person's key only in its environment, as in
// CI. A command `onecli exec` starts gets no key in its own environment,
// and cannot read it from its parent either: the first environment of the
// onecli above it, which any process of the same user can read, does not
// hold it.
func TestLiveACommandCannotReadTheKeyFromTheOnecliAboveIt(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH to build onecli with")
	}
	// How a process reads another's first environment here.
	var readParent string
	switch runtime.GOOS {
	case "linux":
		readParent = `tr '\0' '\n' < /proc/$PPID/environ`
	case "darwin":
		readParent = `ps eww -o command= -p $PPID`
	default:
		t.Skipf("no way known to read a process's environment on %s", runtime.GOOS)
	}
	bin := filepath.Join(t.TempDir(), "onecli")
	if out, err := exec.Command(goBin, "build", "-o", bin, "../../cmd/onecli").CombinedOutput(); err != nil {
		t.Fatalf("building onecli: %v\n%s", err, out)
	}
	h, _ := sessionHarness(t, sessionVaults[:1])
	home := t.TempDir()
	const marker = "MARKER_OF_THE_PARENT=seen"
	run := func(script string) (string, string) {
		cmd := exec.Command(bin, "exec", "--", "sh", "-c", script)
		cmd.Env = []string{
			"HOME=" + home, "PATH=" + os.Getenv("PATH"), marker,
			"ONECLI_API_HOST=" + h.api.srv.URL, "ONECLI_UPDATE=off", "NO_COLOR=1",
			config.APIKeyVar + "=" + testKey,
		}
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		if err := cmd.Run(); err != nil {
			t.Fatalf("exec: %v\n%s\n%s", err, o.String(), e.String())
		}
		return o.String(), e.String()
	}

	// The command's own environment: no key.
	own, _ := run("env")
	if strings.Contains(own, testKey) || strings.Contains(own, config.APIKeyVar+"=") {
		t.Fatalf("the command got the key:\n%s", own)
	}
	// Its parent's first environment: read for real (the marker shows the
	// read works), and no key in it.
	parent, errOut := run(readParent)
	if !strings.Contains(parent, marker) {
		t.Fatalf("the parent's environment could not be read, so this proves nothing:\n%s\n%s", parent, errOut)
	}
	if strings.Contains(parent, testKey) {
		t.Fatalf("the command read the person's key from the onecli above it:\n%s", parent)
	}
	// And onecli still had the key: it started a session with it.
	if n := len(h.api.callsTo("POST /v2/agent-sessions")); n == 0 {
		t.Fatal("no session was started: onecli lost its key")
	}
}

// When onecli cannot start itself again without the key, it says so: the
// help's promise would otherwise be untrue with no sign.
func TestAFailedKeyHandOffIsSaid(t *testing.T) {
	long := strings.Repeat("k", maxHandedKey+1)
	if err := restartWithoutKey(long); err == nil {
		t.Fatal("a key too long to hand over was handed over")
	}
	// The real binary says it, once, on stderr, and never prints the key.
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH to build onecli with")
	}
	bin := filepath.Join(t.TempDir(), "onecli")
	if out, err := exec.Command(goBin, "build", "-o", bin, "../../cmd/onecli").CombinedOutput(); err != nil {
		t.Fatalf("building onecli: %v\n%s", err, out)
	}
	run := func(env ...string) string {
		cmd := exec.Command(bin, "version")
		cmd.Env = append([]string{"HOME=" + t.TempDir(), "ONECLI_API_HOST=http://127.0.0.1:1", "ONECLI_UPDATE=off", "NO_COLOR=1"}, env...)
		var e bytes.Buffer
		cmd.Stderr = &e
		if err := cmd.Run(); err != nil {
			t.Fatalf("version: %v\n%s", err, e.String())
		}
		return e.String()
	}
	said := run(config.APIKeyVar + "=" + long)
	if strings.Count(said, "warning: could not take "+config.APIKeyVar+" out of this process's environment") != 1 || strings.Contains(said, long) {
		t.Fatalf("a hand-off that failed is not said once, without the key:\n%.300s", said)
	}
	if said := run(keyFDVar + "=99"); !strings.Contains(said, "warning: could not read "+config.APIKeyVar+" back") {
		t.Fatalf("a key that could not be read back is not said:\n%s", said)
	}
	if said := run(config.APIKeyVar + "=" + testKey); strings.Contains(said, "warning") {
		t.Fatalf("a good hand-off warns:\n%s", said)
	}
}

// A descriptor that is not one, or that holds nothing, is an error the
// new process says, never a silent run with no key.
func TestAHandedKeyThatCannotBeReadIsAnError(t *testing.T) {
	for _, fd := range []string{"", "x", "0", "2"} {
		if _, err := readHandedKey(fd); err == nil {
			t.Errorf("descriptor %q was read", fd)
		}
	}
	if _, err := readHandedKey(handedPipe(t, "")); err == nil {
		t.Error("an empty pipe gave a key")
	}
	if got, err := readHandedKey(handedPipe(t, testKey)); err != nil || got != testKey {
		t.Errorf("key read back = %q, %v", got, err)
	}
}

// handedPipe is the number of a descriptor that reads content and that
// the test gives away, as the first onecli gives one to the second:
// readHandedKey closes it, and nothing else here owns that number. The
// pipe's own ends are closed before it returns, so no os.File is left to
// close the number a second time when it belongs to something else.
func handedPipe(t *testing.T, content string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString(content)
	_ = w.Close()
	fd, err := syscall.Dup(int(r.Fd()))
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return strconv.Itoa(fd)
}
