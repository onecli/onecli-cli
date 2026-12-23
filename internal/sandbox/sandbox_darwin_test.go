//go:build darwin

package sandbox

// Unit tests for the Seatbelt profile. They pin SYNTAX; the behavioural
// proof that each rule actually fires lives in the live bypass suite
// (internal/cli). Both matter: the docker.sock rule passed a
// text assertion for its entire life while matching nothing at runtime.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

func TestProfileShape(t *testing.T) {
	// The profile is the enforcement layer: pin its structural
	// invariants so a refactor can't silently weaken it. These assertions
	// pin SYNTAX only; behavioural proof lives in TestLiveEnforceWrapBypasses.
	// The distinction is not academic: the
	// docker.sock rule below passed a text assertion for its entire life
	// while matching nothing at runtime.
	for _, name := range []string{"ZDOTDIR", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(name, "")
	}
	profile := profileFor("/Users/probe", "", 4242)
	for _, want := range []string{
		"(deny network-outbound)",
		// Scoped to the forwarder's PORT, not "localhost:*". Seatbelt's
		// localhost means any address local to this machine, including LAN
		// interfaces, so the wildcard let a sandboxed agent reach any
		// host-bound listener (a Docker published port, a dev server) and
		// relay out through it. Demonstrated end-to-end before this change.
		`(allow network-outbound (remote tcp "localhost:4242"))`,
		"(allow network-outbound (remote unix-socket))",
		// A REGEX on the socket name, not a path-literal: Seatbelt matches
		// the RESOLVED path and Docker Desktop symlinks /var/run/docker.sock
		// into ~/.docker/run, so the literal form loaded fine and never
		// matched. Text assertions can only pin syntax: the behavioural
		// proof is TestLiveEnforceWrapBypasses/docker-socket.
		`(deny network-outbound (regex #"docker\.sock$"))`,
		"(deny lsopen)",
		"(deny appleevent-send)",
		// Deferred egress: surfaces where a sandboxed write is executed
		// LATER by an unsandboxed process. All were reachable until these
		// rules existed, so the profile was never network-only in effect.
		`(deny file-write* (subpath "/usr/local/bin"))`,
		// Scoped to the enforcement artifacts, NOT all of ~/.onecli: the
		// directory also holds config.json that onecli's own commands write,
		// and a broad deny bricked `onecli config set` inside an enforced
		// session.
		`(deny file-write*
  (subpath "/Users/probe/.bash_login")
  (subpath "/Users/probe/.bash_logout")
  (subpath "/Users/probe/.bash_profile")
  (subpath "/Users/probe/.bashrc")
  (subpath "/Users/probe/.config/git")
  (subpath "/Users/probe/.gitconfig")
  (subpath "/Users/probe/.onecli/enforce-sandbox-settings.json")
  (subpath "/Users/probe/.onecli/enforce-wrap.sb")
  (subpath "/Users/probe/.profile")
  (subpath "/Users/probe/.zlogin")
  (subpath "/Users/probe/.zlogout")
  (subpath "/Users/probe/.zprofile")
  (subpath "/Users/probe/.zshenv")
  (subpath "/Users/probe/.zshrc")
  (subpath "/Users/probe/Library/LaunchAgents"))`,
		// Moving a folder above one away, and back with a file in it, would
		// write it all the same.
		`(deny file-write-unlink file-write-create
  (literal "/Users")
  (literal "/Users/probe")
  (literal "/Users/probe/.config")
  (literal "/Users/probe/.onecli")
  (literal "/Users/probe/Library"))`,
		`(deny file-write* (regex #"/\.config/git/config$"))`,
		// SSH and AWS keys, the person's OneCLI key and their sign-in's
		// session tokens: not readable, not movable to a path where they
		// would be, and no command added that the next ssh or aws runs.
		`(deny file-read* file-write*
  (subpath "/Users/probe/.aws")
  (subpath "/Users/probe/.onecli/credentials")
  (subpath "/Users/probe/.onecli/credentials-dev")
  (subpath "/Users/probe/.ssh"))`,
		// Moving or cloning a folder above one would carry it along.
		`(deny file-write-unlink file-write-create file-clone
  (literal "/Users")
  (literal "/Users/probe")
  (literal "/Users/probe/.onecli"))`,
	} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile missing %q", want)
		}
	}
	if !strings.HasPrefix(profile, "(version 1)") {
		t.Error("profile must start with (version 1)")
	}
	// The deny must come BEFORE the loopback allow: Seatbelt applies the
	// last matching rule, so an allow preceding the deny would be dead.
	deny := strings.Index(profile, "(deny network-outbound)")
	allow := strings.Index(profile, `(allow network-outbound (remote tcp "localhost:4242"))`)
	// Index returns -1 when absent, which would make the ordering check
	// pass vacuously against a renamed rule. Require both to exist first.
	if deny < 0 || allow < 0 {
		t.Fatalf("network rules not found (deny=%d allow=%d): update this test", deny, allow)
	}
	if deny > allow {
		t.Error("(deny network-outbound) must precede the loopback allow")
	}
}

// The profile is a Go raw string literal, so a backtick anywhere in it:
// including inside a comment, e.g. quoting a shell command: silently
// terminates the literal and produces a confusing parse error far from
// the real cause. It cost three build breaks while writing these rules,
// so it gets a test with a message that names the fix.
// The wildcard-port form is the exact bug that allowed LAN relay. Assert
// it can never return: it reads as "loopback only" but Seatbelt treats it
// as "any local address", which is how it survived review the first time.
func TestProfileHasNoWildcardLocalAllow(t *testing.T) {
	if strings.Contains(seatbeltProfileTemplate, `(remote ip "localhost:*")`) {
		t.Error(`profile allows "localhost:*", which includes the host's LAN ` +
			`interfaces and lets an agent relay out through any host-bound ` +
			`listener: scope the allow to the forwarder port instead`)
	}
}

func TestProfileHasNoBackticks(t *testing.T) {
	if strings.Contains(seatbeltProfileTemplate, "`") {
		t.Error("profile contains a backtick, which terminates the raw string literal early: " +
			"use single quotes when quoting commands in profile comments")
	}
}

// Seatbelt applies the LAST matching rule, so an allow must follow the
// deny it carves out of. The .sample exception is load-bearing (without
// it `git clone` fails), and reordering would silently disable it while
// still loading cleanly.
func TestSampleCarveOutFollowsDeny(t *testing.T) {
	profile := profileFor("/Users/probe", "", 4242)
	deny := strings.Index(profile, `(deny file-write* (regex #"/\.git/hooks/"))`)
	allow := strings.Index(profile, `(allow file-write* (regex #"/\.git/hooks/[^/]*\.sample$"))`)
	later := strings.Index(profile, `(subpath "/Users/probe/.zshrc")`)
	hidden := strings.Index(profile, "(deny file-read* file-write*\n")
	if deny < 0 || allow < 0 || later < 0 || hidden < 0 {
		t.Fatalf("rules not found (deny=%d allow=%d later=%d hidden=%d)", deny, allow, later, hidden)
	}
	if allow < deny {
		t.Error("the .sample allow must come AFTER the hooks deny, or git clone breaks")
	}
	if later < allow || hidden < allow {
		t.Error("the .sample allow must come BEFORE the files that run later and the hidden folders, or it opens one that a link leads to")
	}
	// The probe starts in no repository. A deny with no path is one of every path.
	if strings.Contains(profile, "(deny file-write*)") || strings.Contains(profile, "(deny file-write-unlink file-write-create)") {
		t.Error("a deny names no path")
	}
}

func TestMaterializeWritesRenderedProfile(t *testing.T) {
	testhome.Set(t, t.TempDir())

	path, err := materialize(4242)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading profile: %v", err)
	}
	home, _ := os.UserHomeDir()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != profileFor(home, dir, 4242) {
		t.Error("written profile differs from the rendered template")
	}
	// The template must be MATERIALIZED: Seatbelt does no $HOME expansion,
	// so a leaked placeholder would load cleanly and match nothing: the
	// same silent-no-op shape as the docker.sock bug.
	if strings.Contains(string(data), "{{") {
		t.Error("profile still contains an unexpanded {{...}} placeholder")
	}
	if filepath.Base(filepath.Dir(path)) != ".onecli" {
		t.Errorf("profile should live under ~/.onecli, got %s", path)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("profile mode = %v, want 0600", info.Mode().Perm())
	}

	// Second call: idempotent, same path.
	again, err := materialize(4242)
	if err != nil || again != path {
		t.Errorf("second write: path=%s err=%v, want %s nil", again, err, path)
	}
}

// A folder to protect that is the home, or one above it, cannot be denied, so
// the run is refused. A link in one that leads there is not what it protects.
func TestMaterializeRefusesToLeaveAFolderOpen(t *testing.T) {
	for _, c := range []struct {
		link, to string
		refused  bool
	}{
		{".ssh", ".", true},
		{".aws", "..", true},
		{".onecli/credentials", "/", true},
		{"Library/LaunchAgents", "..", true},
		{".config/git", "../work/..", true},
		{"work/.git/hooks", "../..", true},
		{".ssh/home", "..", false},
		{".ssh", "work", false},
	} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		for _, dir := range []string{filepath.Join(home, "work", ".git"), filepath.Dir(filepath.Join(home, c.link))} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Chdir(filepath.Join(home, "work"))
		if err := os.Symlink(c.to, filepath.Join(home, c.link)); err != nil {
			t.Fatal(err)
		}
		_, err := materialize(1)
		if refused := err != nil && strings.Contains(err.Error(), c.link); refused != c.refused {
			t.Errorf("~/%s -> %s: %v, want refused %v", c.link, c.to, err, c.refused)
		}
	}
}

// A home reached through a symlink is written into the profile as the
// folder it points to: Seatbelt matches real paths, so the link's own path
// would make every home rule match nothing.
func TestProfileUsesTheRealPathOfASymlinkedHome(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(real, "link")
	target := filepath.Join(real, "home")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	got := profileFor(link, "", 1)
	if !strings.Contains(got, `(subpath "`+target+`/.onecli/credentials")`) || strings.Contains(got, link+"/") {
		t.Fatalf("the profile names the link, not the folder:\n%s", got)
	}
}

// link/.. is the folder above where the link leads, which is what a program
// in the sandbox opens, and not the folder the link is in. That holds for
// the home and for a link in it, also one to a folder that is not there yet.
// onecli keeps its files in the shortened home, so its key is hidden and its
// profile is protected there.
func TestProfileFollowsALinkBeforeDotDot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"home/child", "links"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "links", "link")
	if err := os.Symlink(filepath.Join(base, "home", "child"), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../links/link/../keys/aws", filepath.Join(base, "home", ".aws")); err != nil {
		t.Fatal(err)
	}
	got := profileFor(link+"/..", "", 1)
	for _, want := range []string{
		`(subpath "` + base + `/home/.ssh")`,
		`(subpath "` + base + `/home/keys/aws")`,
		`(subpath "` + base + `/links/.onecli/credentials")`,
		`(subpath "` + base + `/links/.onecli/enforce-wrap.sb")`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("profile missing %q", want)
		}
	}
}

// A hidden folder that does not exist yet is still named where it will be:
// under the folder a linked ~/.onecli points to, not under the link. A link
// that leads back to itself leads nowhere, and must not hang the run.
func TestProfileFollowsALinkAboveAMissingFolder(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "dotfiles")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{".onecli": target, ".aws": ".aws"} {
		if err := os.Symlink(to, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	got := profileFor(home, "", 1)
	for _, want := range []string{
		`(subpath "` + target + `/credentials-dev")`,
		`(literal "` + home + `/.onecli")`,
		`(literal "` + target + `")`,
		`(subpath "` + home + `/.aws")`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("profile missing %q", want)
		}
	}
}

// No program runs with the whole home denied, so a link that leads up to it is
// kept in place and not followed, in any letter case. One that the kernel gives
// up on leads nowhere, and not to where the parts after it would.
func TestProfileNeverDeniesTheHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{
		".ssh/home":     home,
		".ssh/capitals": strings.ToUpper(home),
		".ssh/root":     "/",
		".ssh/loop":     "loop/../../elsewhere",
		".aws":          "..",
		".zshrc":        ".",
	} {
		if err := os.Symlink(to, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	got := profileFor(home, home, 1)
	for _, folder := range []string{home, strings.ToUpper(home), filepath.Dir(home), "/", "/elsewhere"} {
		if strings.Contains(got, `(subpath "`+folder+`")`) {
			t.Errorf("profile denies all of %s", folder)
		}
	}
	for _, want := range []string{`(subpath "` + home + `/.ssh")`, `(literal "` + home + `/.aws")`} {
		if !strings.Contains(got, want) {
			t.Errorf("profile missing %q", want)
		}
	}
}

// git reads a hook from the folder of the repository, wherever in it the agent
// starts, and .git is a file in a worktree and in a submodule.
func TestGitHooks(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"repo/.git/HEAD":                      "",
		"repo/a/b/file":                       "",
		"repo/.git/worktrees/wt/commondir":    "../..\n",
		"repo/.git/modules/sub/HEAD":          "",
		"repo/sub/.git":                       "gitdir: ../.git/modules/sub\n",
		"wt/.git":                             "gitdir: " + base + "/repo/.git/worktrees/wt\n",
		"bare/.git":                           "gitdir: ./.bare\n",
		"bare/.bare/worktrees/main/commondir": "../..\n",
		"bare/main/.git":                      "gitdir: ../.bare/worktrees/main\n",
		"none/file":                           "",
	} {
		path = filepath.Join(base, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("repo/a", filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	repo := []string{"repo/.git/commondir", "repo/.git/hooks"}
	bare := []string{"bare/.git", "bare/.bare/commondir", "bare/.bare/hooks"}
	for dir, want := range map[string][]string{
		"link/b":    repo,
		"repo":      repo,
		"repo/a/b":  repo,
		"repo/.git": repo,
		"repo/sub":  append([]string{"repo/sub/.git", "repo/.git/modules/sub/commondir", "repo/.git/modules/sub/hooks"}, repo...),
		"wt":        {"wt/.git", "repo/.git/worktrees/wt/commondir", "repo/.git/hooks"},
		"bare":      bare,
		"bare/main": append([]string{"bare/main/.git", "bare/.bare/worktrees/main/commondir", "bare/.bare/hooks"}, bare...),
		"none":      nil,
	} {
		var got []string
		for _, path := range gitHooks(filepath.Join(base, dir)) {
			path, err := filepath.Rel(base, path)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, path)
		}
		if !slices.Equal(got, want) {
			t.Errorf("in %s: %q, want %q", dir, got, want)
		}
	}
	if got := gitHooks(""); got != nil {
		t.Errorf("in a folder that is gone: %q", got)
	}
	// The folders above them can be neither moved nor made.
	kept := regexp.MustCompile(`\(deny file-write-unlink file-write-create(\n  \(literal "[^"]*"\))*\n  \(literal "` +
		regexp.QuoteMeta(base+"/repo/.git") + `"\)`)
	if !kept.MatchString(profileFor(base, filepath.Join(base, "repo"), 1)) {
		t.Error("the git folder is not kept in place")
	}
}

// A shell takes a relative path in one of these from where it starts, and git
// mostly from the top of the repository.
func TestProfileFollowsARelativeVariable(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"repo/.git", "repo/sub"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, file := range map[string]string{
		"ZDOTDIR": "conf/.zshrc", "XDG_CONFIG_HOME": "conf/git", "GIT_CONFIG_GLOBAL": "conf",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "./conf")
			got := profileFor(base, filepath.Join(base, "repo", "sub"), 1)
			for _, dir := range []string{"repo", "repo/sub"} {
				if want := `(subpath "` + filepath.Join(base, dir, file) + `")`; !strings.Contains(got, want) {
					t.Errorf("profile missing %q", want)
				}
			}
		})
	}
}

// An agent may write a sample hook, which git never runs. One that is a link
// must not have the next run deny the folder it leads to. The other folders
// are followed wherever they are, also in one.
func TestProfileLeavesWhereASampleHookLeads(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(base, "repo", ".git", "hooks")
	for _, dir := range []string{filepath.Join(hooks, "keys.sample"), filepath.Join(hooks, "conf.sample"), filepath.Join(base, ".config")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{
		filepath.Join(hooks, "a.sample"):                "to-sample",
		filepath.Join(hooks, "pre-commit"):              "to-hook",
		filepath.Join(hooks, "keys.sample", "key"):      "to-key",
		filepath.Join(hooks, "keys.sample", "b.sample"): "to-other-key",
		filepath.Join(base, ".ssh"):                     "repo/.git/hooks/keys.sample",
		filepath.Join(hooks, "conf.sample", "b.sample"): "to-config",
		filepath.Join(base, ".config", "git"):           "repo/.git/hooks/conf.sample",
	} {
		if err := os.Symlink(filepath.Join(base, to), link); err != nil {
			t.Fatal(err)
		}
	}
	got := profileFor(base, filepath.Join(base, "repo"), 1)
	for to, want := range map[string]bool{"to-sample": false, "to-hook": true, "to-key": true, "to-other-key": true, "to-config": true} {
		if denied := strings.Contains(got, `(subpath "`+base+"/"+to+`")`); denied != want {
			t.Errorf("%s: denied %v, want %v", to, denied, want)
		}
	}
}

// The agent can read the profile, and can make a git file a link to a key it
// cannot read. What the file holds must not get there, and one that is a pipe
// must not hang the person's next run.
func TestProfileHoldsNoKeyAGitFileLeadsTo(t *testing.T) {
	const key = "oc_device_live_SECRET"
	for _, file := range []string{".git", ".git/commondir"} {
		base := t.TempDir()
		path := filepath.Join(base, "repo", file)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(base, "key"), []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, "key"), path); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(profileFor(base, filepath.Join(base, "repo"), 1), key) {
			t.Errorf("the profile holds the key %s leads to", file)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		profileFor(base, filepath.Join(base, "repo"), 1)
	}
}
