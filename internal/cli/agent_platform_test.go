package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
)

// On Windows, the commands that need a CA bundle stop before any call to
// the server and write nothing.
func TestWindowsRefusesToConnect(t *testing.T) {
	for name, args := range map[string][]string{
		"connect": {"connect", testToken, "--name", "bot"},
		"signup":  {"signup", "--name", "bot"},
		"exec":    {"exec", "--", "true"},
		"run":     {"run", "true"},
	} {
		t.Run(name, func(t *testing.T) {
			_, dir := agentEnv(t)
			h := newHarness(t)
			h.goos = "windows"
			e := h.fails(exitcode.CodeError, exitcode.Error, args...)
			if e.Error != msgWindowsUnsupported || !strings.Contains(e.Action, "WSL") {
				t.Fatalf("error = %+v", e)
			}
			if n := len(h.api.allCalls()); n != 0 {
				t.Fatalf("%d calls to the server, want 0", n)
			}
			if _, err := os.Stat(filepath.Join(dir, agentenv.FileName)); !os.IsNotExist(err) {
				t.Fatalf("agent.env exists (err = %v)", err)
			}
		})
	}
}

func TestCheckPlatformAllowsUnix(t *testing.T) {
	for _, g := range []string{"darwin", "linux", "freebsd"} {
		if err := (&Factory{GOOS: g}).checkPlatform(); err != nil {
			t.Fatalf("%s: %v", g, err)
		}
	}
}

// No probe may hand a URL to open or xdg-open: if one did, the audit would
// launch a real browser on the machine running it.
func TestNoProbeOpensAURL(t *testing.T) {
	for _, p := range sandboxProbesFor(1, "http://127.0.0.1:1/") {
		if len(p.argv) == 0 {
			continue
		}
		base := filepath.Base(p.argv[0])
		if base != "open" && base != "xdg-open" {
			continue
		}
		for _, a := range p.argv[1:] {
			if strings.Contains(a, "://") {
				t.Errorf("probe %s opens %s", p.name, a)
			}
		}
	}
}
