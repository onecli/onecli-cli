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
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/sandbox"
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
	t.Setenv("HOME", home)
	t.Setenv(config.CredentialsDirVar, "")
	keyFile := filepath.Join(home, ".onecli", "credentials", "api-key")
	writeFile(t, keyFile, testKey)
	port := uint16(run.ln.Addr().(*net.TCPAddr).Port)
	profile, err := sandbox.Materialize(port)
	if err != nil {
		t.Fatal(err)
	}

	// The agent's environment as run gives it: the handle, and no key.
	// The API itself is out of the sandbox's reach, as the real one is.
	env := []string{
		"HOME=" + home, "PATH=/usr/bin:/bin", runSessionVar + "=" + run.handle,
		"ONECLI_API_HOST=" + h.api.srv.URL, "ONECLI_UPDATE=off", "ONECLI_SKILL=off", "NO_COLOR=1",
	}
	sandboxed := func(env []string, args ...string) (stdout, stderr string, err error) {
		cmd := exec.Command(sandbox.LauncherPath(), append([]string{"-f", profile}, args...)...)
		cmd.Env = env
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err = cmd.Run()
		return o.String(), e.String(), err
	}
	inside := func(args ...string) (stdout, stderr string, err error) { return sandboxed(env, args...) }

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
	// The same for a run whose sign-in is kept in the folder
	// ONECLI_CREDENTIALS_DIR names. The agent inherits the variable: its own
	// commands still go through the forwarder, and the key in that folder is
	// as far out of its reach as the one in the home. Last, since it writes
	// the profile again.
	t.Run("nor can the key in the folder ONECLI_CREDENTIALS_DIR names", func(t *testing.T) {
		named := filepath.Join(home, "Library", "Application Support", "my-app", "onecli")
		namedKey := filepath.Join(named, "api-key")
		writeFile(t, namedKey, testKey)
		// Before a run names the folder it reads like any other, so the
		// denial below is the named folder's rule and nothing else.
		if out, errOut, err := inside("/bin/cat", namedKey); err != nil || out != testKey {
			t.Fatalf("a folder no run named could not be read, so this proves nothing: %v %q %q", err, out, errOut)
		}
		t.Setenv(config.CredentialsDirVar, named)
		if again, err := sandbox.Materialize(port); err != nil || again != profile {
			t.Fatalf("the profile was written to %q: %v", again, err)
		}
		agentEnv := slices.Concat(env, []string{config.CredentialsDirVar + "=" + named})

		out, errOut, err := sandboxed(agentEnv, "/bin/cat", namedKey)
		if err == nil || strings.Contains(out+errOut, testKey) {
			t.Fatalf("cat read the key: %q", out)
		}
		out, errOut, err = sandboxed(agentEnv, bin, "services")
		var services []map[string]any
		if err != nil || json.Unmarshal([]byte(out), &services) != nil || len(services) != 2 {
			t.Fatalf("services: %v\n%s\n%s", err, out, errOut)
		}
		out, errOut, err = sandboxed(agentEnv, bin, "status")
		if err != nil || !strings.Contains(out, `"token_source":"onecli run"`) {
			t.Fatalf("status: %v\n%s\n%s", err, out, errOut)
		}
		out, errOut, err = sandboxed(agentEnv, bin, "vaults", "list")
		if err == nil || strings.Contains(out+errOut, testKey) {
			t.Fatalf("an owner command ran inside the sandbox: %q %q", out, errOut)
		}
	})
}
