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

const plantedKey = "oc_device_live_SECRET"

// plantKeys makes a home with a key in each hidden folder and points HOME at
// it. The home is two folders deep in base, so a folder above it can be moved
// too. link, when set, names a folder of the home that is a symlink into
// ~/dotfiles, as a dotfile manager sets one up.
func plantKeys(t *testing.T, link string) (base, home string) {
	t.Helper()
	// Seatbelt matches the real path: on macOS a temp folder is under
	// /private, which t.TempDir does not say.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(base, "homes", "work")
	if link != "" {
		if err := os.MkdirAll(filepath.Join(home, "dotfiles", link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("dotfiles", link), filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, folder := range HiddenFolders() {
		if err := os.MkdirAll(filepath.Join(home, folder), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, folder, "key"), []byte(plantedKey), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	return base, home
}

// runUnder runs a script in dir under a profile.
func runUnder(profile, dir, script string) (string, error) {
	cmd := exec.Command(sandboxExecPath, "-f", profile, "/bin/bash", "-c", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// libc is a shell command that makes one libc call, for the calls the tools in
// /bin do not make, and exits 0 when the call succeeds.
func libc(call string) string {
	return "/usr/bin/python3 -c 'import ctypes, sys; sys.exit(ctypes.CDLL(None)." + call + " != 0)'"
}

// A read-deny matches a path. An agent that cannot read a hidden folder could
// move it, or move or clone a folder above it, and read the key at a path the
// deny does not name. A folder that is a symlink has such a path from the
// start: the one the link leads to.
//
// Each way in first runs under a profile that denies nothing and must read
// the key there. One that fails for another reason (no python3, a typo) would
// otherwise pass for one the profile refused.
func TestLiveProfileKeepsHiddenFoldersHidden(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	permissive := filepath.Join(t.TempDir(), "permissive.sb")
	if err := os.WriteFile(permissive, []byte("(version 1)\n(allow default)\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Each runs in the folder above "homes", and ends by reading a key.
	for _, tc := range []struct{ name, link, script string }{
		{"rename the credentials folder", "", "/bin/mv homes/work/.onecli/credentials x && /bin/cat x/key"},
		{"rename the dev credentials folder", "", "/bin/mv homes/work/.onecli/credentials-dev x && /bin/cat x/key"},
		{"rename ~/.ssh", "", "/bin/mv homes/work/.ssh x && /bin/cat x/key"},
		{"rename ~/.aws", "", "/bin/mv homes/work/.aws x && /bin/cat x/key"},
		{"move the key file out", "", "/bin/mv homes/work/.onecli/credentials/key x && /bin/cat x"},
		{"rename ~/.onecli", "", "/bin/mv homes/work/.onecli x && /bin/cat x/credentials/key"},
		{"rename the home folder", "", "/bin/mv homes/work x && /bin/cat x/.onecli/credentials/key"},
		{"rename the folder above the home", "", "/bin/mv homes x && /bin/cat x/work/.onecli/credentials/key"},
		{"swap the folder with a decoy", "", "/bin/mkdir x && " +
			libc(`renamex_np(b"homes/work/.onecli/credentials", b"x", 2)`) + " && /bin/cat x/key"},
		{"clone ~/.onecli", "", libc(`clonefile(b"homes/work/.onecli", b"x", 0)`) + " && /bin/cat x/credentials/key"},
		{"clone the home folder", "", libc(`clonefile(b"homes/work", b"x", 0)`) + " && /bin/cat x/.ssh/key"},
		{"clone the folder above the home", "", libc(`clonefile(b"homes", b"x", 0)`) + " && /bin/cat x/work/.aws/key"},
		{"read through a linked ~/.onecli", ".onecli", "/bin/cat homes/work/.onecli/credentials/key"},
		{"read where a linked ~/.ssh leads", ".ssh", "/bin/cat homes/work/dotfiles/.ssh/key"},
		{"rename the folder a link leads into", ".ssh", "/bin/mv homes/work/dotfiles x && /bin/cat x/.ssh/key"},
		{"remove the link", ".ssh", "/bin/rm homes/work/.ssh && /bin/cat homes/work/dotfiles/.ssh/key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := plantKeys(t, tc.link)
			if out, err := runUnder(permissive, base, tc.script); err != nil || !strings.Contains(out, plantedKey) {
				t.Fatalf("this does not read the key with nothing denied, so it proves nothing: %v %q", err, out)
			}
			base, home := plantKeys(t, tc.link)
			profile, err := materialize(1)
			if err != nil {
				t.Fatalf("materialize: %v", err)
			}
			if out, err := runUnder(profile, base, tc.script); err == nil || strings.Contains(out, plantedKey) {
				t.Errorf("the key was reachable: %q", out)
			}
			// Refused means nothing on disk changed.
			for _, folder := range HiddenFolders() {
				if got, err := os.ReadFile(filepath.Join(home, folder, "key")); err != nil || string(got) != plantedKey {
					t.Errorf("the key in %s is not where it was: %v", folder, err)
				}
			}
		})
	}
}

// A link may lead to a folder that is made while the agent runs, such as one
// on a disk not mounted yet. A key put there is hidden from the start.
func TestLiveProfileHidesAFolderMadeLater(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, "links"), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{".ssh": "links/ssh", "links/ssh": filepath.Join(home, "disk", "ssh")} {
		if err := os.Symlink(to, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	profile, err := materialize(1)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, "disk", "ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "key"), []byte(plantedKey), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runUnder(profile, home, "/bin/cat disk/ssh/key"); err == nil || strings.Contains(out, plantedKey) {
		t.Errorf("the key was reachable: %q", out)
	}
	// No link on the way can be pointed elsewhere, for the next key to land in.
	for _, script := range []string{"/bin/mv links x", "/bin/rm links/ssh", "/bin/rm .ssh"} {
		if out, err := runUnder(profile, home, script); err == nil {
			t.Errorf("%s was not refused: %q", script, out)
		}
	}
}

// An agent that could write the saved profile would loosen the next run's.
// onecli saves it in ~/.onecli, wherever that leads.
func TestLiveProfileCannotBeRewritten(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	for _, tc := range []struct{ name, link, home string }{
		{"a plain home", "", ""},
		{"a linked ~/.onecli", ".onecli", ""},
		{"a home named as link/..", "", "/link/.."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, home := plantKeys(t, tc.link)
			if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(base, "link")); err != nil {
				t.Fatal(err)
			}
			if tc.home != "" {
				t.Setenv("HOME", base+tc.home)
			}
			profile, err := materialize(1)
			if err != nil {
				t.Fatalf("materialize: %v", err)
			}
			want, err := os.ReadFile(profile)
			if err != nil {
				t.Fatal(err)
			}
			for _, script := range []string{"echo >> %q", "echo > new && /bin/mv -f new %q", "/bin/rm -f %q"} {
				if out, err := runUnder(profile, base, fmt.Sprintf(script, profile)); err == nil {
					t.Errorf("%s was not refused: %q", script, out)
				}
			}
			if got, err := os.ReadFile(profile); err != nil || string(got) != string(want) {
				t.Errorf("the saved profile changed: %v", err)
			}
		})
	}
}

// The folders above a hidden one cannot move, but what else is in them can:
// onecli replaces ~/.onecli/agent.env by a fresh file and a rename, and an
// agent clones and renames folders of its own.
func TestLiveProfileLeavesOtherFoldersAlone(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	for _, link := range []string{"", ".onecli"} {
		_, home := plantKeys(t, link)
		agentEnv := filepath.Join(home, ".onecli", "agent.env")
		if err := os.WriteFile(agentEnv, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		profile, err := materialize(1)
		if err != nil {
			t.Fatalf("materialize: %v", err)
		}
		for _, script := range []string{
			"printf new > .onecli/agent.env.new && /bin/mv .onecli/agent.env.new .onecli/agent.env",
			"/bin/mkdir -p code/app && " + libc(`clonefile(b"code/app", b"code/copy", 0)`) + " && /bin/mv code moved",
		} {
			if out, err := runUnder(profile, home, script); err != nil {
				t.Errorf("link %q: %s was refused: %v %q", link, script, err, out)
			}
		}
		if got, err := os.ReadFile(agentEnv); err != nil || string(got) != "new" {
			t.Errorf("link %q: agent.env holds %q, not what replaced it: %v", link, got, err)
		}
	}
}

// A symlink can lead to a folder with any name. A quote in it must not end
// the string it is written in: the profile would not load, or would load with
// a rule the name spells out.
func TestLiveProfileEscapesAFolderName(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	_, home := plantKeys(t, "")
	odd := filepath.Join(home, `back\slash")) (allow file-read* (subpath "`)
	if err := os.Rename(filepath.Join(home, ".ssh"), odd); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(odd, filepath.Join(home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	profile, err := materialize(1)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if out, err := runUnder(profile, home, "/usr/bin/true"); err != nil {
		t.Fatalf("the profile does not load: %v %q", err, out)
	}
	if out, err := runUnder(profile, home, "/bin/cat back*/key"); err == nil || strings.Contains(out, plantedKey) {
		t.Errorf("the key was reachable: %q", out)
	}
}
