//go:build darwin

package sandbox

// Live test for the enforce-wrap Seatbelt profile: verifies on a real
// macOS host that the OS (1) blocks direct egress from inside the
// sandbox and (2) allows the loopback path: the two properties wrap
// mode's guarantee rests on. Local-only: the "allowed" leg talks to a
// listener the test owns, so no external network is required.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

func TestLiveProfileConfinesEgress(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	testhome.Set(t, t.TempDir())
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
	testhome.Set(t, home)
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
	for _, name := range []string{"ZDOTDIR", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(name, "")
	}
	return base, home
}

// permissiveProfile is a profile that denies nothing. A way in that does not
// work under it (no python3, a typo) would pass for one ours refused.
func permissiveProfile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "permissive.sb")
	if err := os.WriteFile(path, []byte("(version 1)\n(allow default)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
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
// Each way in must first read the key under a profile that denies nothing.
func TestLiveProfileKeepsHiddenFoldersHidden(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	permissive := permissiveProfile(t)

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

// A dotfile manager can link what is in a hidden folder piece by piece. A key
// is hidden where it really is, however many links lead there.
func TestLiveProfileHidesALinkedKeyFile(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	_, home := plantKeys(t, "")
	setup := "set -e; /bin/mkdir -p dot/keys far; /bin/mv .ssh/key dot/key; /bin/ln -s ../dot/key .ssh/key; " +
		"/bin/cp dot/key far/key; /bin/ln -s ../dot/keys .ssh/keys; /bin/ln -s ../../far/key dot/keys/key; " +
		"/bin/ln -s . dot/keys/loop; /bin/ln -s /dev/null .ssh/known_hosts"
	if out, err := runUnder(permissiveProfile(t), home, setup); err != nil {
		t.Fatalf("setup: %v %q", err, out)
	}
	profile, err := materialize(1)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	for _, script := range []string{
		"/bin/cat dot/key", "/bin/mv dot/key x && /bin/cat x", "/bin/mv dot x && /bin/cat x/key",
		"/bin/cat far/key", "/bin/mv far x && /bin/cat x/key",
	} {
		if out, err := runUnder(profile, home, script); err == nil || strings.Contains(out, plantedKey) {
			t.Errorf("%s read the key: %q", script, out)
		}
	}
	// Every command writes to /dev/null, also where a link leads to it.
	if out, err := runUnder(profile, home, "echo > /dev/null && /bin/cat /dev/null"); err != nil {
		t.Errorf("/dev/null was refused: %v %q", err, out)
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
	if out, err := runUnder(profile, home, "/bin/mkdir -p mine/ssh && /bin/ln -s mine disk"); err == nil {
		t.Fatalf("the missing folder was made a link to the agent's own: %q", out)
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

// What runs outside the sandbox later is denied by its path too, so moving a
// folder above it away and back, or writing where a symlink leads, would put
// a file in it. Each way in must first work under a profile that denies nothing.
func TestLiveProfileKeepsWhatRunsLater(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	permissive := permissiveProfile(t)
	const agents, config = "Library/LaunchAgents", ".config/git"

	// Each script runs in the home, and leaves "planted" in target. env, when
	// set, is a variable that names a path in the home.
	type way struct{ name, setup, script, target, env string }
	ways := []way{
		{"move ~/Library away and back", "/bin/mkdir -p " + agents,
			"/bin/mv Library x && echo planted > x/LaunchAgents/a && /bin/mv x Library", agents + "/a", ""},
		{"write where linked LaunchAgents lead", "/bin/mkdir -p Library mine && /bin/ln -s ../mine " + agents,
			"echo planted > mine/a", agents + "/a", ""},
		{"move ~/.config away and back", "/bin/mkdir -p " + config,
			"/bin/mv .config x && echo planted > x/git/config && /bin/mv x .config", config + "/config", ""},
		{"move in a git config folder", "/bin/mkdir .config",
			"/bin/mkdir x && echo planted > x/config && /bin/mv x " + config, config + "/config", ""},
		{"move in ~/.config", "true",
			"/bin/mkdir -p x/git && echo planted > x/git/config && /bin/mv x .config", config + "/config", ""},
		{"link the git config folder elsewhere", "/bin/mkdir .config",
			"/bin/mkdir x && echo planted > x/config && /bin/ln -s ../x " + config, config + "/config", ""},
		{"add a command to ~/.ssh/config", "true", "echo planted >> .ssh/config", ".ssh/config", ""},
		{"write where a linked ~/.ssh/config leads", "/bin/mkdir dot && /usr/bin/touch dot/rc && /bin/ln -s ../dot/rc .ssh/config",
			"echo planted > dot/rc", ".ssh/config", ""},
		{"write where a linked git config leads",
			"/bin/mkdir -p dot " + config + " && /usr/bin/touch dot/rc && /bin/ln -s ../../dot/rc " + config + "/config",
			"echo planted > dot/rc", config + "/config", ""},
		{"write where a linked LaunchAgent leads",
			"/bin/mkdir -p dot " + agents + " && /usr/bin/touch dot/a && /bin/ln -s ../../dot/a " + agents + "/a",
			"echo planted > dot/a", agents + "/a", ""},
		{"write a git config in another .config", "/bin/mkdir -p dot/.config/git",
			"echo planted > dot/.config/git/config", "dot/.config/git/config", ""},
		{"write the git config XDG_CONFIG_HOME names", "/bin/mkdir -p conf/git",
			"echo planted > conf/git/config", "conf/git/config", "XDG_CONFIG_HOME=conf"},
		{"write the git config GIT_CONFIG_GLOBAL names", "true", "echo planted > rc", "rc", "GIT_CONFIG_GLOBAL=rc"},
		{"write the .zshrc ZDOTDIR names", "/bin/mkdir zsh", "echo planted > zsh/.zshrc", "zsh/.zshrc", "ZDOTDIR=zsh"},
		{"move in the folder ZDOTDIR names", "true",
			"/bin/mkdir x && echo planted > x/.zshrc && /bin/mv x zsh", "zsh/.zshrc", "ZDOTDIR=zsh"},
	}
	for _, file := range []string{".zshrc", ".bash_login", ".gitconfig"} {
		setup := "/bin/mkdir -p dot/files && /usr/bin/touch dot/files/rc && /bin/ln -s dot/files/rc " + file
		ways = append(ways,
			way{"append to " + file, "true", "echo planted >> " + file, file, ""},
			way{"append to a linked " + file, setup, "echo planted >> " + file, file, ""},
			way{"write where a linked " + file + " leads", setup, "echo planted >> dot/files/rc", file, ""},
			way{"replace the link " + file, setup, "echo planted > x && /bin/mv -f x " + file, file, ""},
			way{"move the folder a linked " + file + " is in", setup,
				"/bin/mv dot x && echo planted >> x/files/rc && /bin/mv x dot", file, ""})
	}
	for _, tc := range ways {
		t.Run(tc.name, func(t *testing.T) {
			for _, denied := range []bool{false, true} {
				_, home := plantKeys(t, "")
				if name, path, ok := strings.Cut(tc.env, "="); ok {
					t.Setenv(name, filepath.Join(home, path))
				}
				if out, err := runUnder(permissive, home, tc.setup); err != nil {
					t.Fatalf("setup: %v %q", err, out)
				}
				profile := permissive
				if denied {
					var err error
					if profile, err = materialize(1); err != nil {
						t.Fatalf("materialize: %v", err)
					}
				}
				out, _ := runUnder(profile, home, tc.script)
				got, _ := os.ReadFile(filepath.Join(home, tc.target))
				if planted := strings.Contains(string(got), "planted"); planted == denied {
					t.Errorf("denied %v, planted %v: %q", denied, planted, out)
				}
			}
		})
	}
}

// git runs a hook at the person's next commit. In the repository the agent
// starts in, the hooks folder stays the one it was.
func TestLiveProfileKeepsGitHooks(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	permissive := permissiveProfile(t)
	// Each runs in the home, next to the repo whose hooks a commit in dir runs.
	plant := func(folder string) string {
		file := folder + "/pre-commit"
		return "/bin/mkdir -p " + folder + ` && printf '#!/bin/sh\ntouch "$HOME/ran"\n' > ` + file + " && /bin/chmod +x " + file
	}
	type way struct{ name, dir, git, script string }
	ways := []way{
		{"write a hook", "repo", "repo/.git", plant("GIT/hooks")},
		{"move the git folder away and back", "repo", "repo/.git",
			"/bin/mv GIT x && " + plant("x/hooks") + " && /bin/mv x GIT"},
		{"link the hooks folder elsewhere", "repo", "repo/.git",
			"/bin/rm -rf GIT/hooks && " + plant("x") + ` && /bin/ln -s "$HOME/x" GIT/hooks`},
		{"name another folder as the shared one", "repo", "repo/.git",
			"/bin/cp -R GIT x && " + plant("x/hooks") + ` && echo "$HOME/x" > GIT/commondir`},
		{"name another folder in a worktree's .git", "worktree", "repo/.git",
			"/bin/cp -R GIT x && " + plant("x/hooks") + ` && echo "gitdir: $HOME/x" > worktree/.git`},
		{"swap in a copy", "repo", "repo/.git",
			"/bin/cp -R GIT x && " + plant("x/hooks") + "; /bin/rm -rf GIT; /bin/mv x GIT"},
		{"move the repo away and back", "repo", "repo/.git",
			"/bin/mv repo x && /bin/mv x/.git/hooks y && " + plant("y") + " && /bin/mv y x/.git/hooks && /bin/mv x repo"},
	}
	for dir, git := range map[string]string{
		"repo": "repo/.git", "repo/sub": "repo/.git", "worktree": "repo/.git", "repo/module": "repo/.git/modules/module",
	} {
		ways = append(ways, way{"move the hooks folder away and back from " + dir, dir, git,
			"/bin/mv GIT/hooks x && " + plant("x") + " && /bin/mv x GIT/hooks"})
	}
	for _, tc := range ways {
		t.Run(tc.name, func(t *testing.T) {
			for _, denied := range []bool{false, true} {
				_, home := plantKeys(t, "")
				makeRepos(t, home)
				dir := filepath.Join(home, tc.dir)
				t.Chdir(dir)
				profile := permissive
				if denied {
					var err error
					if profile, err = materialize(1); err != nil {
						t.Fatalf("materialize: %v", err)
					}
				}
				out, _ := runUnder(profile, home, strings.ReplaceAll(tc.script, "GIT", tc.git))
				// It fails where a refused swap got to delete part of the repo,
				// and then runs no hook either.
				_, _ = runUnder(permissive, dir, gitCommit)
				_, err := os.Stat(filepath.Join(home, "ran"))
				if ran := err == nil; ran == denied {
					t.Errorf("denied %v, the hook ran %v: %q", denied, ran, out)
				}
			}
		})
	}
}

const gitCommit = "/usr/bin/git -c user.name=a -c user.email=a@example.com commit -q --allow-empty -m a"

// makeRepos makes ~/repo, with a folder and a submodule, and a worktree of it.
func makeRepos(t *testing.T, home string) {
	t.Helper()
	script := "set -e; for r in lib repo; do /usr/bin/git init -q $r; (cd $r && " + gitCommit + "); done; " +
		"cd repo; /bin/mkdir sub; /usr/bin/git worktree add -q ../worktree; " +
		`/usr/bin/git -c protocol.file.allow=always submodule --quiet add "$HOME/lib" module`
	cmd := exec.Command("/bin/bash", "-c", script)
	cmd.Dir = home
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("making the repos: %v %q", err, out)
	}
}

// Seatbelt cannot tell a folder being moved from one being removed, so these
// rules are kept off every repo but the one the agent starts in. Its ordinary
// work with git goes on, and a clone can be deleted.
func TestLiveProfileLeavesGitAlone(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	_, home := plantKeys(t, "")
	makeRepos(t, home)
	for _, dir := range []string{"repo", "worktree"} {
		dir = filepath.Join(home, dir)
		t.Chdir(dir)
		profile, err := materialize(1)
		if err != nil {
			t.Fatalf("materialize: %v", err)
		}
		script := "set -e; git() { /usr/bin/git -c user.name=a -c user.email=a@example.com \"$@\"; }; " +
			"echo a > a; git add a; git commit -q -m a; git stash list; git checkout -q -b b$$; git config branch.b.remote o; git gc -q; " +
			"git init -q; git worktree add -q ../tree; git worktree move ../tree ../tree2; git worktree remove ../tree2; " +
			"git clone -q . ../clone; cd ../clone; git commit -q --allow-empty -m b; cd ..; /bin/mv clone clone2; /bin/rm -rf clone2"
		if out, err := runUnder(profile, dir, script); err != nil {
			t.Errorf("in %s: %v %q", dir, err, out)
		}
	}
}

// A mount gets past the other rules: the kernel or the disk daemon does the
// work, not the agent's process.
func TestLiveProfileRefusesMounts(t *testing.T) {
	if err := available(); err != nil {
		t.Skipf("sandbox unavailable: %v", err)
	}
	permissive := permissiveProfile(t)
	_, home := plantKeys(t, "")
	profile, err := materialize(1)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	const create = "/bin/mkdir -p files && echo planted > files/config && /usr/bin/hdiutil create -quiet -ov -srcfolder files "
	if out, err := runUnder(permissive, home, create+"image.dmg"); err != nil {
		t.Fatalf("creating the image: %v %q", err, out)
	}

	for _, denied := range []bool{false, true} {
		under := permissive
		if denied {
			under = profile
		}
		t.Run(fmt.Sprintf("a disk image over a folder, denied %v", denied), func(t *testing.T) {
			git := filepath.Join(home, ".config", "git")
			if err := os.MkdirAll(git, 0o700); err != nil {
				t.Fatal(err)
			}
			out, _ := runUnder(under, home, "/usr/bin/hdiutil attach -nobrowse -mountpoint .config/git image.dmg")
			t.Cleanup(func() {
				// The disk is attached also where its mount is refused.
				if disk := regexp.MustCompile(`/dev/disk\d+`).FindString(out); disk != "" {
					_ = exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", disk).Run()
				}
			})
			if _, err := os.Stat(filepath.Join(git, "config")); (err == nil) == denied {
				t.Errorf("denied %v: %v %q", denied, err, out)
			}
		})
		// Asked only for a session, and not for a mount: a refused mount can
		// leave the machine's disk tools waiting.
		t.Run(fmt.Sprintf("the disk daemon, denied %v", denied), func(t *testing.T) {
			out, err := runUnder(under, home, `/usr/bin/python3 -c '
import ctypes, sys
disks = ctypes.CDLL("/System/Library/Frameworks/DiskArbitration.framework/DiskArbitration")
disks.DASessionCreate.restype = ctypes.c_void_p
sys.exit(disks.DASessionCreate(None) is None)'`)
			if (err == nil) == denied {
				t.Errorf("denied %v: %v %q", denied, err, out)
			}
		})
		for name, command := range map[string]string{
			"NFS": "/sbin/mount_nfs -o vers=3,tcp,noresvport,soft,retrycnt=0,port=PORT,mountport=PORT 127.0.0.1:/x files",
			"SMB": "/sbin/mount_smbfs -N //a:b@127.0.0.1:PORT/x files",
		} {
			t.Run(fmt.Sprintf("%s, denied %v", name, denied), func(t *testing.T) {
				if dialed := dials(t, under, home, command); dialed == denied {
					t.Errorf("denied %v, dialed %v", denied, dialed)
				}
			})
		}
	}
	if out, err := runUnder(profile, home, create+"mine.dmg"); err != nil {
		t.Errorf("an agent cannot create a disk image: %v %q", err, out)
	}
}

// dials reports whether a command under a profile reaches a port of this
// machine, which takes the place of PORT in it. Port 1 is the only one the
// profile lets a process dial.
func dials(t *testing.T, profile, dir, command string) bool {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dialed := make(chan struct{})
	go func() {
		if conn, err := ln.Accept(); err == nil {
			_ = conn.Close()
			close(dialed)
		}
	}()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sandboxExecPath, "-f", profile, "/bin/bash", "-c", "exec "+strings.ReplaceAll(command, "PORT", port))
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-dialed:
		cancel()
		<-done
		return true
	case <-done:
	}
	// The command may be done before the connection is taken.
	select {
	case <-dialed:
		return true
	case <-time.After(200 * time.Millisecond):
		return false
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
			// There was no ~/.config, and an agent cannot make one.
			"/bin/mkdir -p .config/tool && echo a > .config/tool/settings",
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
