//go:build darwin

package sandbox

// Unit tests for the Seatbelt profile. They pin SYNTAX; the behavioural
// proof that each rule actually fires lives in the live bypass suite
// (internal/cli). Both matter: the docker.sock rule passed a
// text assertion for its entire life while matching nothing at runtime.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
)

func TestProfileShape(t *testing.T) {
	// The profile is the enforcement layer: pin its structural
	// invariants so a refactor can't silently weaken it. These assertions
	// pin SYNTAX only; behavioural proof lives in TestLiveEnforceWrapBypasses.
	// The distinction is not academic: the
	// docker.sock rule below passed a text assertion for its entire life
	// while matching nothing at runtime.
	profile := profileFor("/Users/probe", 4242)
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
		`(deny file-write* (subpath "/Users/probe/Library/LaunchAgents"))`,
		`(literal "/Users/probe/.zshrc")`,
		`(deny file-write* (subpath "/usr/local/bin"))`,
		// Scoped to the enforcement artifacts, NOT all of ~/.onecli: the
		// directory also holds config.json and credentials that onecli's
		// own commands write, and a broad deny bricked `onecli config set`
		// inside an enforced session.
		`(deny file-write* (literal "/Users/probe/.onecli/enforce-wrap.sb"))`,
		`(deny file-write* (literal "/Users/probe/.onecli/enforce-sandbox-settings.json"))`,
		`(deny file-read* (subpath "/Users/probe/.ssh"))`,
		// The person's key and their sign-in's session tokens.
		`(deny file-read* (subpath "/Users/probe/.onecli/credentials"))`,
		`(deny file-read* (subpath "/Users/probe/.onecli/credentials-dev"))`,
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
	profile := profileFor("/Users/probe", 4242)
	deny := strings.Index(profile, `(deny file-write* (regex #"/\.git/hooks/"))`)
	allow := strings.Index(profile, `(allow file-write* (regex #"/\.git/hooks/[^/]*\.sample$"))`)
	if deny < 0 || allow < 0 {
		t.Fatalf("git hook rules not found (deny=%d allow=%d)", deny, allow)
	}
	if allow < deny {
		t.Error("the .sample allow must come AFTER the hooks deny, or git clone breaks")
	}
}

func TestMaterializeWritesRenderedProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(config.CredentialsDirVar, "")

	path, err := materialize(4242)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading profile: %v", err)
	}
	home, _ := os.UserHomeDir()
	if string(data) != profileFor(home, 4242) {
		t.Error("written profile differs from the rendered template")
	}
	// The template must be MATERIALIZED: Seatbelt does no $HOME expansion,
	// so a leaked placeholder would load cleanly and match nothing: the
	// same silent-no-op shape as the docker.sock bug.
	if strings.Contains(string(data), "{{HOME}}") {
		t.Error("profile still contains an unexpanded {{HOME}} placeholder")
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
	got := profileFor(link, 1)
	if !strings.Contains(got, `(subpath "`+target+`/.onecli/credentials")`) || strings.Contains(got, link+"/") {
		t.Fatalf("the profile names the link, not the folder:\n%s", got)
	}
}

// A run whose sign-in is kept in the folder ONECLI_CREDENTIALS_DIR names
// hides that folder too: its key is there, not in the home's two folders.
// These pin the text. That the rule fires is
// TestLiveProfileHidesTheNamedSignInFolder's to prove.
func TestProfileHidesTheNamedSignInFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A space, a quote and a backslash: each must reach Seatbelt as itself.
	t.Setenv(config.CredentialsDirVar, filepath.Join(base, `App "Support"\one`, "onecli"))

	rule := `(deny file-read* (subpath "` + base + `/App \"Support\"\\one/onecli"))` + "\n"
	got := profile(4242)
	// Last, since Seatbelt applies the last rule that matches. And added
	// to the rest: the home's two folders hold the person's own sign-in.
	if !strings.HasSuffix(got, rule) || !strings.HasPrefix(got, profileFor(home, 4242)) {
		t.Fatalf("the profile does not end with the named folder's rule, after every other one:\n%s", got)
	}
	// The run applies the same text.
	path, err := materialize(4242)
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != got {
		t.Fatalf("the written profile is not the rendered one (%v):\n%s", err, data)
	}

	// A run with no folder named, after one with: the profile is written
	// again, without the rule.
	t.Setenv(config.CredentialsDirVar, "")
	if profile(4242) != profileFor(home, 4242) {
		t.Fatal("with no folder named, the profile is not the template's alone")
	}
	if _, err := materialize(4242); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != profileFor(home, 4242) {
		t.Fatalf("the profile of the run before was left in place (%v):\n%s", err, data)
	}
}

// The named folder is written as Seatbelt sees it, by its real path: when
// it is reached through a link, and when it is not made yet.
func TestProfileUsesTheRealPathOfTheNamedFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(real, "sign-in")
	link := filepath.Join(real, "link")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ named, want string }{
		"through a link":                {link, target},
		"not made yet, behind a link":   {filepath.Join(link, "new", "onecli"), filepath.Join(target, "new", "onecli")},
		"with dots and a doubled slash": {real + "//sign-in/../sign-in/.", target},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(config.CredentialsDirVar, tc.named)
			got := profile(1)
			if !strings.HasSuffix(got, `(deny file-read* (subpath "`+tc.want+`"))`+"\n") || strings.Contains(got, link) {
				t.Fatalf("the profile does not name the folder %s:\n%s", tc.want, got)
			}
		})
	}
}

// A folder that cannot be hidden fails the run. The other choice is a
// profile that loads cleanly and hides nothing.
func TestProfileRefusesANamedFolderItCannotHide(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, named := range []string{"relative/onecli", "/tmp/two\nlines/onecli", "/tmp/a\ttab"} {
		t.Run(named, func(t *testing.T) {
			t.Setenv(config.CredentialsDirVar, named)
			if path, err := materialize(4242); err == nil {
				t.Errorf("a profile was written, at %s", path)
			}
			if got := profile(4242); got != "" {
				t.Errorf("a profile was rendered:\n%s", got)
			}
		})
	}
}
