//go:build darwin

package sandbox

// Live test for the enforce-wrap Seatbelt profile: verifies on a real
// macOS host that the OS (1) blocks direct egress from inside the
// sandbox and (2) allows the loopback path: the two properties wrap
// mode's guarantee rests on. Local-only: the "allowed" leg talks to a
// listener the test owns, so no external network is required.

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

func TestLiveProfileConfinesEgress(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	t.Setenv("HOME", t.TempDir())
	// The listener comes FIRST: the profile's network allow is scoped to
	// the forwarder's port, so the port has to exist before the profile
	// can be rendered.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "wrap-ok")
	})}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	profile, err := materialize(uint16(ln.Addr().(*net.TCPAddr).Port))
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}

	curl := func(args ...string) (string, error) {
		argv := append([]string{"-f", profile, "/usr/bin/curl", "-sS", "--max-time", "5"}, args...)
		out, err := exec.Command(sandboxExecPath, argv...).CombinedOutput()
		return string(out), err
	}

	t.Run("loopback allowed", func(t *testing.T) {
		out, err := curl(fmt.Sprintf("http://%s/", ln.Addr()))
		if err != nil || !strings.Contains(out, "wrap-ok") {
			t.Errorf("loopback request failed: %v %q", err, out)
		}
	})

	t.Run("direct egress denied at the OS", func(t *testing.T) {
		// Raw IP, so no DNS involved: connect() itself must be refused
		// by Seatbelt (instantly), not time out on a missing network.
		start := time.Now()
		out, err := curl("http://1.1.1.1/")
		if err == nil {
			t.Fatalf("direct egress unexpectedly succeeded: %q", out)
		}
		if d := time.Since(start); d > 3*time.Second {
			t.Errorf("denial took %v: looks like a network timeout, not a sandbox denial", d)
		}
	})

	t.Run("children inherit the sandbox", func(t *testing.T) {
		// bash -> curl: the grandchild must still be confined.
		argv := []string{"-f", profile, "/bin/bash", "-c", "/usr/bin/curl -sS --max-time 5 http://1.1.1.1/"}
		out, err := exec.Command(sandboxExecPath, argv...).CombinedOutput()
		if err == nil {
			t.Errorf("grandchild egress unexpectedly succeeded: %q", out)
		}
	})
}

// The person's key and their sign-in's sessions cannot be read from
// inside the sandbox, by the agent or by anything it starts. Its own
// config can.
func TestLiveProfileHidesThePersonsKey(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	// Seatbelt matches the real path: on macOS a temp folder is under
	// /private, which t.TempDir does not say.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv(config.CredentialsDirVar, "")
	files := map[string]string{
		".onecli/credentials/api-key":           "oc_key_live_SECRET",
		".onecli/credentials/sessions.json":     `{"sessions":[{"token":"oc_agent_live_SECRET"}]}`,
		".onecli/credentials-dev/api-key":       "oc_key_dev_SECRET",
		".onecli/config.json":                   `{"vault":"team"}`,
		".onecli/credentials-not/a-file-beside": "beside",
	}
	for rel, content := range files {
		path := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := materialize(1)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	inside := func(script string) (string, error) {
		out, err := exec.Command(sandboxExecPath, "-f", profile, "/bin/bash", "-c", script).CombinedOutput()
		return string(out), err
	}
	for rel, content := range files {
		path := filepath.Join(home, rel)
		hidden := strings.Contains(rel, "/credentials/") || strings.Contains(rel, "/credentials-dev/")
		t.Run(rel, func(t *testing.T) {
			// Outside the sandbox the file reads: the denial is the profile's.
			if got, err := os.ReadFile(path); err != nil || string(got) != content {
				t.Fatalf("outside the sandbox: %v", err)
			}
			for _, script := range []string{
				fmt.Sprintf("/bin/cat %q", path),
				fmt.Sprintf("/bin/cp %q %q && /bin/cat %q", path, filepath.Join(home, "copy"), filepath.Join(home, "copy")),
				fmt.Sprintf("/bin/bash -c '/usr/bin/head -c 64 %q'", path), // a grandchild
			} {
				out, err := inside(script)
				if hidden && (err == nil || strings.Contains(out, "SECRET")) {
					t.Errorf("%s read it: %q", script, out)
				}
				if !hidden && (err != nil || !strings.Contains(out, content)) {
					t.Errorf("%s could not read a file that is not hidden: %v %q", script, err, out)
				}
			}
		})
	}
	// The folder cannot be listed either, so its file names stay unknown.
	if out, err := inside(fmt.Sprintf("/bin/ls %q", filepath.Join(home, ".onecli/credentials"))); err == nil {
		t.Errorf("the folder was listed: %q", out)
	}
}

// The folder ONECLI_CREDENTIALS_DIR names cannot be read from inside the
// sandbox either: a run with the variable set keeps its key there, and
// not in the home's two folders. It is named by its own path and through
// a link, with a space, a quote and a backslash on the way, and read by
// both paths.
//
// With no folder named the same files read, so each denial is this
// rule's: a profile that hid nothing would pass every check but that one.
func TestLiveProfileHidesTheNamedSignInFolder(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	// Seatbelt matches the real path: on macOS a temp folder is under
	// /private, which t.TempDir does not say.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(base, `App "Support"\one`)
	folder := filepath.Join(app, "onecli")
	link := filepath.Join(base, "link")
	files := map[string]string{
		filepath.Join(folder, "device-key"):    "oc_device_named_SECRET",
		filepath.Join(folder, "sessions.json"): `{"sessions":[{"token":"oc_agent_named_SECRET"}]}`,
		filepath.Join(app, "settings.json"):    "beside",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(folder, link); err != nil {
		t.Fatal(err)
	}
	inside := func(profile, script string) (string, error) {
		out, err := exec.Command(sandboxExecPath, "-f", profile, "/bin/bash", "-c", script).CombinedOutput()
		return string(out), err
	}
	reads := func(path string) []string {
		copied := filepath.Join(home, "copy")
		return []string{
			fmt.Sprintf("/bin/cat %q", path),
			fmt.Sprintf("/bin/cp %q %q && /bin/cat %q", path, copied, copied),
			fmt.Sprintf("/bin/bash -c '/usr/bin/head -c 64 %q'", path), // a grandchild
		}
	}

	for name, named := range map[string]string{"named by its own path": folder, "named through a link": link} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(config.CredentialsDirVar, named)
			profile, err := materialize(1)
			if err != nil {
				t.Fatalf("materialize: %v", err)
			}
			for path, content := range files {
				if !strings.HasPrefix(path, folder+"/") {
					// A file beside the folder still reads: the rule hides the
					// folder, not what is around it.
					for _, script := range reads(path) {
						if out, err := inside(profile, script); err != nil || !strings.Contains(out, content) {
							t.Errorf("%s could not read a file that is not hidden: %v %q", script, err, out)
						}
					}
					continue
				}
				for _, spelled := range []string{path, filepath.Join(link, filepath.Base(path))} {
					for _, script := range reads(spelled) {
						if out, err := inside(profile, script); err == nil || strings.Contains(out, "SECRET") {
							t.Errorf("%s read it: %q", script, out)
						}
					}
				}
			}
			// The folder cannot be listed either, by either path.
			for _, spelled := range []string{folder, link + "/"} {
				if out, err := inside(profile, fmt.Sprintf("/bin/ls %q", spelled)); err == nil {
					t.Errorf("the folder was listed: %q", out)
				}
			}
		})
	}

	t.Run("no folder named", func(t *testing.T) {
		t.Setenv(config.CredentialsDirVar, "")
		profile, err := materialize(1)
		if err != nil {
			t.Fatalf("materialize: %v", err)
		}
		for path, content := range files {
			for _, script := range reads(path) {
				if out, err := inside(profile, script); err != nil || !strings.Contains(out, content) {
					t.Errorf("%s could not read it, so the denials above prove nothing: %v %q", script, err, out)
				}
			}
		}
	})
}
