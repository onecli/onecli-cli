//go:build darwin

package cli

// Live test, on a real macOS sandbox, of what `onecli run --enforce`
// with a sign-in gives its agent: the agent's own onecli commands work
// through the run's forwarder, the one address the sandbox lets it reach,
// and the person's key cannot be read, by the agent or by onecli itself.

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sandbox"
	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

func TestLiveAgentCommandsInsideAnEnforcedRun(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain on PATH to build onecli with")
	}
	bin := filepath.Join(t.TempDir(), "onecli")
	if out, err := exec.Command(goBin, "build", "-o", bin, "../../cmd/onecli").CombinedOutput(); err != nil {
		t.Fatalf("building onecli: %v\n%s", err, out)
	}

	h, run := startTestRun(t, nil)
	// Seatbelt matches real paths, and a temp folder is under /private.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testhome.Set(t, home)
	keyFile := filepath.Join(home, ".onecli", "credentials", "api-key")
	writeFile(t, keyFile, testKey)
	profile, err := sandbox.Materialize(uint16(run.ln.Addr().(*net.TCPAddr).Port))
	if err != nil {
		t.Fatal(err)
	}

	// The agent's environment as run gives it: the handle, and no key.
	// The API itself is out of the sandbox's reach, as the real one is.
	env := []string{
		"HOME=" + home, "PATH=/usr/bin:/bin", runSessionVar + "=" + run.handle,
		"ONECLI_API_HOST=" + h.api.srv.URL, "ONECLI_UPDATE=off", "ONECLI_SKILL=off", "NO_COLOR=1",
	}
	inside := func(args ...string) (stdout, stderr string, err error) {
		cmd := exec.Command(sandbox.LauncherPath(), append([]string{"-f", profile}, args...)...)
		cmd.Env = env
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		return o.String(), e.String(), err
	}

	t.Run("the agent's own commands work through the forwarder", func(t *testing.T) {
		out, errOut, err := inside(bin, "services")
		if err != nil {
			t.Fatalf("services: %v\n%s", err, errOut)
		}
		var services []map[string]any
		if json.Unmarshal([]byte(out), &services) != nil || len(services) != 2 || services[0]["id"] != "svc_1" {
			t.Fatalf("services = %s", out)
		}
		out, errOut, err = inside(bin, "status")
		if err != nil || !strings.Contains(out, `"token_source":"onecli run"`) {
			t.Fatalf("status: %v\n%s\n%s", err, out, errOut)
		}
		out, errOut, err = inside(bin, "check", "GET", "https://api.github.com/user")
		if err != nil || !strings.Contains(out, `"decision":"allowed"`) {
			t.Fatalf("check: %v\n%s\n%s", err, out, errOut)
		}
		for _, c := range h.api.allCalls() {
			if strings.HasPrefix(c.Path, "/v2/agent-sessions/me") && c.Auth != "Bearer "+testRunToken {
				t.Errorf("%s %s carried %q", c.Method, c.Path, c.Auth)
			}
		}
	})
	t.Run("the person's key cannot be read", func(t *testing.T) {
		if got, err := os.ReadFile(keyFile); err != nil || string(got) != testKey {
			t.Fatalf("outside the sandbox: %v", err)
		}
		out, errOut, err := inside("/bin/cat", keyFile)
		if err == nil || strings.Contains(out+errOut, testKey) {
			t.Fatalf("cat read the key: %q", out)
		}
		// onecli itself cannot use the sign-in from in there: an owner
		// command fails, and never prints the key.
		out, errOut, err = inside(bin, "vaults", "list")
		if err == nil || strings.Contains(out+errOut, testKey) {
			t.Fatalf("an owner command ran inside the sandbox: %q %q", out, errOut)
		}
	})
	t.Run("the API is out of reach but through the forwarder", func(t *testing.T) {
		out, _, err := inside("/usr/bin/curl", "-sS", "--max-time", "5", h.api.srv.URL+"/v1/health")
		if err == nil {
			t.Fatalf("the sandbox reached the API directly: %q", out)
		}
	})
}
