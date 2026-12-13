//go:build !windows

package cli

import (
	"bytes"
	"encoding/json"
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

// builtOnecli is the real binary, built for the test that asks.
func builtOnecli(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH to build onecli with")
	}
	bin := filepath.Join(t.TempDir(), "onecli")
	if out, err := exec.Command(goBin, "build", "-o", bin, "../../cmd/onecli").CombinedOutput(); err != nil {
		t.Fatalf("building onecli: %v\n%s", err, out)
	}
	return bin
}

// readEnvOf is a shell line that prints the first environment of the
// process whose id the shell expression pid gives, as any process of the
// same user can read it. "" where no way is known.
func readEnvOf(pid string) string {
	switch runtime.GOOS {
	case "linux":
		return `tr '\0' '\n' < /proc/` + pid + `/environ`
	case "darwin":
		return `ps eww -o command= -p ` + pid
	}
	return ""
}

// The real binary, with its keys only in its environment, as in CI. A
// command `onecli exec` or `onecli run` starts gets no key in its own
// environment, whichever variable held it, and cannot read one from the
// onecli processes around it either: their first environments, which any
// process of the same user can read, do not hold it.
func TestLiveNoKeyReachesACommandOnecliStarts(t *testing.T) {
	if readEnvOf("$PPID") == "" {
		t.Skipf("no way known to read a process's environment on %s", runtime.GOOS)
	}
	bin := builtOnecli(t)
	const marker = "MARKER_OF_THE_PARENT=seen"
	keys := []struct {
		name string
		env  []string
		// starter is the key the session must be started with.
		starter string
	}{
		{name: "an API key", env: []string{config.APIKeyVar + "=" + testKey}, starter: testKey},
		{name: "an auth key", env: []string{config.AuthKeyVar + "=" + testAuthKey}, starter: testAuthKey},
		{name: "both", env: []string{config.APIKeyVar + "=" + testKey, config.AuthKeyVar + "=" + testAuthKey}, starter: testAuthKey},
	}
	// How the command is started, and the shell line that reads the first
	// environment of the onecli process that could still hold a key.
	// `exec` stays as the command's parent. `run` becomes the command
	// (same process id), and leaves a helper that holds the key to keep
	// the session alive: the helper is found by the id it watches.
	commands := []struct {
		name      string
		args      []string
		readOther string
	}{
		{name: "exec", args: []string{"exec", "--"}, readOther: readEnvOf("$PPID")},
		{name: "run", args: []string{"run", "--vault", "vlt_1", "--"},
			readOther: `for p in $(ps -axo pid=,command= | awk -v want="--parent-pid $$" '$2 ~ /onecli$/ && index($0, want) {print $1}'); do ` + readEnvOf("$p") + `; done`},
	}
	for _, cmd := range commands {
		for _, key := range keys {
			t.Run(cmd.name+" with "+key.name, func(t *testing.T) {
				h, s := sessionHarness(t, sessionVaults[:1])
				home := t.TempDir()
				run := func(script string) (string, string) {
					c := exec.Command(bin, append(append([]string{}, cmd.args...), "sh", "-c", script)...)
					c.Dir = t.TempDir()
					c.Env = append([]string{
						"HOME=" + home, "PATH=" + os.Getenv("PATH"), marker,
						"ONECLI_API_HOST=" + h.api.srv.URL, "ONECLI_UPDATE=off", "ONECLI_SKILL=off", "NO_COLOR=1",
					}, key.env...)
					var o, e bytes.Buffer
					c.Stdout, c.Stderr = &o, &e
					if err := c.Run(); err != nil {
						t.Fatalf("%s: %v\n%s\n%s", cmd.name, err, o.String(), e.String())
					}
					return o.String(), e.String()
				}
				holdsKey := func(text string) bool {
					for _, name := range config.KeyVars {
						if strings.Contains(text, name+"=") {
							return true
						}
					}
					return strings.Contains(text, testKey) || strings.Contains(text, testAuthKey)
				}

				// The command's own environment: no key, and no variable of one.
				own, errOut := run("env")
				if holdsKey(own) {
					t.Fatalf("the command got a key:\n%s", own)
				}
				if !strings.Contains(own, marker) {
					t.Fatalf("the command's environment was not read:\n%s\n%s", own, errOut)
				}
				// The other onecli's first environment: read for real (the
				// marker shows the read works), and no key in it.
				other, errOut := run(cmd.readOther)
				if !strings.Contains(other, marker) {
					t.Fatalf("the environment of the onecli beside the command could not be read, so this proves nothing:\n%s\n%s", other, errOut)
				}
				if holdsKey(other) {
					t.Fatalf("the command read a key from the onecli beside it:\n%s", other)
				}
				// And onecli still had its keys: it started each session,
				// with the key that starts one.
				s.mu.Lock()
				starters := append([]string(nil), s.starters...)
				s.mu.Unlock()
				if len(starters) == 0 {
					t.Fatal("no session was started: onecli lost its key")
				}
				for _, got := range starters {
					if got != key.starter {
						t.Fatal("a session was started with another key than the one that starts sessions")
					}
				}
			})
		}
	}
}

// When onecli cannot start itself again without its keys, it says so: the
// help's promise would otherwise be untrue with no sign.
func TestAFailedKeyHandOffIsSaid(t *testing.T) {
	long := strings.Repeat("k", maxHandedKeys+1)
	if err := restartWithoutKeys(map[string]string{config.APIKeyVar: long}); err == nil {
		t.Fatal("a key too long to hand over was handed over")
	}
	// The real binary says it, once, on stderr, and never prints the key.
	bin := builtOnecli(t)
	run := func(env ...string) string {
		cmd := exec.Command(bin, "version")
		cmd.Env = append([]string{"HOME=" + t.TempDir(), "ONECLI_API_HOST=http://127.0.0.1:1", "ONECLI_UPDATE=off", "ONECLI_SKILL=off", "NO_COLOR=1"}, env...)
		var e bytes.Buffer
		cmd.Stderr = &e
		if err := cmd.Run(); err != nil {
			t.Fatalf("version: %v\n%s", err, e.String())
		}
		return e.String()
	}
	for _, name := range config.KeyVars {
		said := run(name + "=" + long)
		if strings.Count(said, "warning: could not take "+name+" out of this process's environment") != 1 || strings.Contains(said, long) {
			t.Fatalf("a hand-off of %s that failed is not said once, without the key:\n%.300s", name, said)
		}
	}
	if said := run(keyFDVar + "=99"); !strings.Contains(said, "warning: could not read the key back") {
		t.Fatalf("a key that could not be read back is not said:\n%s", said)
	}
	if said := run(config.APIKeyVar+"="+testKey, config.AuthKeyVar+"="+testAuthKey); strings.Contains(said, "warning") {
		t.Fatalf("a good hand-off warns:\n%s", said)
	}
}

// A descriptor that is not one, or that holds nothing a key can be read
// from, is an error the new process says, never a silent run with no key.
// Only the key variables are taken from it.
func TestHandedKeysThatCannotBeReadAreAnError(t *testing.T) {
	for _, fd := range []string{"", "x", "0", "2"} {
		if _, err := readHandedKeys(fd); err == nil {
			t.Errorf("descriptor %q was read", fd)
		}
	}
	for _, content := range []string{"", "not json", "{}", `{"OTHER":"value"}`, `{"` + config.APIKeyVar + `":""}`} {
		if got, err := readHandedKeys(handedPipe(t, content)); err == nil {
			t.Errorf("%q gave %d keys", content, len(got))
		}
	}
	handed, _ := json.Marshal(map[string]string{config.APIKeyVar: testKey, config.AuthKeyVar: testAuthKey, "OTHER": "value"})
	got, err := readHandedKeys(handedPipe(t, string(handed)))
	if err != nil || len(got) != 2 || got[config.APIKeyVar] != testKey || got[config.AuthKeyVar] != testAuthKey {
		t.Errorf("keys read back: %d of them, %v", len(got), err)
	}
}

// handedPipe is the number of a descriptor that reads content and that
// the test gives away, as the first onecli gives one to the second:
// readHandedKeys closes it, and nothing else here owns that number. The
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
