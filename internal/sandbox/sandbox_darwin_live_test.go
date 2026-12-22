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

// A read-deny matches a path. An agent that cannot read a hidden folder
// could move it, or a folder above it, to a path the deny does not name,
// and read it there. The profile denies unlink and rename of each hidden
// folder, its contents, and every folder above it, so none of the moves
// below works.
//
// Each move first runs under a profile that denies nothing and must read
// the key there. A move that fails for another reason (no python3, a typo)
// would otherwise pass for one the profile refused.
func TestLiveProfileResistsMovingAHiddenFolder(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	const secret = "oc_device_live_SECRET"
	permissive := filepath.Join(t.TempDir(), "permissive.sb")
	if err := os.WriteFile(permissive, []byte("(version 1)\n(allow default)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// newHome makes a home two folders deep, so a folder above it can be
	// moved too, with a key in each hidden folder.
	newHome := func(t *testing.T) (base, home string) {
		t.Helper()
		// Seatbelt matches the real path: on macOS a temp folder is under
		// /private, which t.TempDir does not say.
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		home = filepath.Join(base, "homes", "work")
		for _, dir := range []string{".onecli/credentials", ".onecli/credentials-dev", ".ssh", ".aws"} {
			if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, dir, "key"), []byte(secret), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("HOME", home)
		return base, home
	}
	run := func(profile, dir, script string) (string, error) {
		cmd := exec.Command(sandboxExecPath, "-f", profile, "/bin/bash", "-c", script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// Each runs in the folder above "homes", and ends by reading the key
	// where the move put it.
	for _, tc := range []struct{ name, script string }{
		{"rename the credentials folder", "/bin/mv homes/work/.onecli/credentials x && /bin/cat x/key"},
		{"rename the dev credentials folder", "/bin/mv homes/work/.onecli/credentials-dev x && /bin/cat x/key"},
		{"rename ~/.ssh", "/bin/mv homes/work/.ssh x && /bin/cat x/key"},
		{"rename ~/.aws", "/bin/mv homes/work/.aws x && /bin/cat x/key"},
		{"move the key file out", "/bin/mv homes/work/.onecli/credentials/key x && /bin/cat x"},
		{"rename ~/.onecli", "/bin/mv homes/work/.onecli x && /bin/cat x/credentials/key"},
		{"rename the home folder", "/bin/mv homes/work x && /bin/cat x/.onecli/credentials/key"},
		{"rename the folder above the home", "/bin/mv homes x && /bin/cat x/work/.onecli/credentials/key"},
		{"swap the folder with a decoy", "/bin/mkdir x && /usr/bin/python3 -c 'import ctypes, sys; " +
			"sys.exit(ctypes.CDLL(None).renamex_np(b\"homes/work/.onecli/credentials\", b\"x\", 2) != 0)' && /bin/cat x/key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := newHome(t)
			if out, err := run(permissive, base, tc.script); err != nil || !strings.Contains(out, secret) {
				t.Fatalf("the move does not read the key with nothing denied, so it proves nothing: %v %q", err, out)
			}
			base, home := newHome(t)
			profile, err := materialize(1)
			if err != nil {
				t.Fatalf("materialize: %v", err)
			}
			if out, err := run(profile, base, tc.script); err == nil || strings.Contains(out, secret) {
				t.Errorf("the key was reachable by moving: %q", out)
			}
			// A refused move changes nothing on disk.
			for _, dir := range []string{".onecli/credentials", ".onecli/credentials-dev", ".ssh", ".aws"} {
				if got, err := os.ReadFile(filepath.Join(home, dir, "key")); err != nil || string(got) != secret {
					t.Errorf("the key in %s is not where it was: %v", dir, err)
				}
			}
		})
	}

	// ~/.onecli itself cannot move, but what is in it can: onecli replaces
	// config.json there by a temp file and a rename.
	t.Run("config.json by temp and rename", func(t *testing.T) {
		_, home := newHome(t)
		profile, err := materialize(1)
		if err != nil {
			t.Fatalf("materialize: %v", err)
		}
		if out, err := run(profile, filepath.Join(home, ".onecli"), "echo '{}' > config.json.tmp && /bin/mv config.json.tmp config.json"); err != nil {
			t.Errorf("a write onecli itself makes was refused: %v %q", err, out)
		}
	})
}
