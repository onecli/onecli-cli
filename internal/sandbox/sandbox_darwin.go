//go:build darwin

package sandbox

// macOS backend: sandbox-exec with a generated Seatbelt profile that
// denies network-outbound except loopback. Seatbelt is inherited by the
// whole process tree and cannot be shed, so the only egress path is the
// loopback forwarder fronting the gateway.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// seatbeltProfileTemplate is the Seatbelt profile for enforce-wrap mode.
// The forwarder port doesn't appear because ALL loopback is allowed.
//
// Design notes, validated empirically:
//   - Network governance only. Filesystem policy is deliberately absent:
//     WHICH hosts an agent may reach is the gateway's policy decision,
//     and file confinement is the agent's own sandbox's job (kept where
//     it can nest, disabled via the quirks table where it can't).
//   - Unix sockets stay allowed: they are local IPC (DNS via
//     mDNSResponder, ssh-agent), not egress. Except the Docker daemon:
//     a container runs OUTSIDE this sandbox, so docker.sock would be a
//     one-line egress bypass (`docker run --net=host curl ...`). The deny
//     is a REGEX on the socket name, not a path-literal on /var/run:
//     Seatbelt matches the RESOLVED path, and Docker Desktop ships
//     /var/run/docker.sock as a symlink into ~/.docker/run, so literal
//     rules for the well-known path silently never fire. Verified by
//     TestLiveEnforceWrapDockerSocketDenied, with path-literal rules the
//     daemon answered /version from inside the sandbox.
//   - All loopback is allowed, not just the forwarder port: local dev
//     servers must keep working, and loopback traffic cannot leave the
//     machine on its own.
//   - lsopen is denied: LaunchServices `open` launches the target app
//     OUTSIDE the sandbox, which would be a URL-fetch escape. Apple
//     Events are denied for the same reason (and further TCC-gated by
//     the OS).
//
// The filesystem rules exist FOR the network guarantee, which is why a
// "network-only" profile was never actually network-only in effect. A
// process that cannot dial out today can still write a file that an
// UNSANDBOXED process executes tomorrow, a LaunchAgent, a line in
// ~/.zshrc, a binary on $PATH, and that process has unrestricted egress.
// Deferred execution is a bypass with a delay, so the surfaces granting
// it are denied. Every one was reachable until these rules existed; the
// live bypass suite (internal/cli) keeps them honest.
//
// This is deliberately NOT a cwd-only jail (the shape Claude Code's own
// sandbox uses). Agents legitimately write across $HOME, tool caches,
// language toolchains, session state, and a profile that breaks ordinary
// work gets switched off, which protects nobody. Denying the handful of
// launch-on-boot and run-on-next-shell surfaces closes the escape while
// leaving normal work untouched.
//
// {{GIT_HOOKS}} is the rules for gitHooks, {{RUNS_LATER}} those for runsLater
// and {{HIDDEN}} those for HiddenFolders. profileFor renders them with full
// paths: Seatbelt performs no $HOME expansion, so an unexpanded one would load
// cleanly and match nothing: the same silent-no-op shape as the docker.sock bug.
//
// {{PORT}} is the loopback forwarder's port, and scoping the allow to it
// is load-bearing, not tidiness. Seatbelt's `(remote ip "localhost:*")`
// does NOT mean 127.0.0.1: it means any address local to this machine,
// which includes the host's LAN interfaces. With a wildcard port that let
// a sandboxed agent reach ANY listener bound to the host, a Docker
// container publishing a port, a dev server on 0.0.0.0, and any such
// listener is unsandboxed, so it relays to the internet. Demonstrated
// end-to-end: with proxy env stripped, a secret was exfiltrated to a
// container via the host's LAN IP while direct egress was blocked.
//
// Seatbelt cannot express "127.0.0.1 but not the LAN" (it rejects any
// host other than * or localhost), so the port is the discriminator. The
// forwarder binds 127.0.0.1 on a random ephemeral port chosen per run, so
// an attacker cannot pre-position a listener there, and the LAN interface
// on that port has nothing listening.
const seatbeltProfileTemplate = `(version 1)
; OneCLI enforce-wrap profile: OS-level network governance.
; The agent's only network path is the loopback auth forwarder fronting
; the OneCLI gateway. Filesystem rules are limited to the surfaces that
; would hand an unsandboxed process the network on the agent's behalf.
(allow default)
(deny network-outbound)
(allow network-outbound (remote unix-socket))
(deny network-outbound (regex #"docker\.sock$"))
(allow network-outbound (remote tcp "localhost:{{PORT}}"))
(deny lsopen)
(deny appleevent-send)

; Mounts. The kernel dials for an NFS or SMB mount, past the deny above, and a
; disk image mounted over ~/.config/git puts a file in it that no rule below
; sees written. The disk daemon mounts for whoever asks it, so only hdiutil's
; helper may, to create an image. What that mounts itself is denied.
(deny file-mount)
(deny file-read* file-write* (regex #"^/dev/nsmb"))
(deny mach-lookup (require-all
  (global-name "com.apple.DiskArbitration.diskarbitrationd")
  (require-not (process-path "/System/Library/PrivateFrameworks/DiskImages.framework/Versions/A/Resources/diskimages-helper"))))

; Deferred egress: launchd runs these OUTSIDE the sandbox, at login/boot.
(deny file-write* (subpath "/Library/LaunchAgents"))
(deny file-write* (subpath "/Library/LaunchDaemons"))

; Deferred egress: a dropped binary on $PATH runs unsandboxed later.
(deny file-write* (subpath "/usr/local/bin"))
(deny file-write* (subpath "/opt/homebrew/bin"))

; Deferred egress: git hooks run UNSANDBOXED on the user's next commit:
; the highest-frequency trigger in this class, and unremarkable coming
; from an agent whose job is editing repos. Path-relative (any .git
; anywhere) because an agent works in more repos than the one it starts in.
;
; The *.sample carve-out exists because git COPIES the template hooks
; into every new .git/hooks on init and clone; denying them outright
; breaks 'git clone' entirely, which is far worse than the vector. The
; samples are inert: git only ever runs a hook at its exact name, so a
; file ending in .sample is never executed, and cp/mv of a sample onto a
; real hook name is itself denied by the rule above (verified).
;
; Scope limit, stated plainly: this denies the hooks DIRECTORY, not
; core.hooksPath in a repo's own .git/config. That config file cannot be
; denied: git writes it to create a repository, so the deny breaks
; 'git init' and 'git clone' outright. A sandboxed agent can therefore
; still point a repo's hooks at a directory it controls, and that hook
; WILL execute unsandboxed on the next commit (confirmed experimentally,
; not assumed). The GLOBAL gitconfig is denied below because it is
; writable without breaking git and would apply to every repo at once.
; The per-repo path stays open, and closing it needs a mechanism this
; profile doesn't have: most likely inspecting core.hooksPath at commit
; time rather than a filesystem rule.
;
; The same limit holds for moving a .git folder, adding a hook and moving
; it back. That is denied below for the repos the agent starts in. It cannot
; be for every repo: Seatbelt has one operation for renaming a folder and
; for removing it, so the deny would break 'rm -rf' of any clone.
(deny file-write* (regex #"/\.git/hooks/"))
{{GIT_HOOKS}}
(allow file-write* (regex #"/\.git/hooks/[^/]*\.sample$"))

; Deferred egress: what runs, or is read for a command, outside this sandbox
; later (runsLater). A write-deny matches a path too, so each is named where
; it really is, and unlink, which is also a rename's source, is denied for
; the symlinks and folders that lead there. 'mv ~/Library L', a new file in
; L/LaunchAgents and 'mv L Library' put a LaunchAgent in place until it was.
; So is making one that is missing: it could be a link to somewhere else.
{{RUNS_LATER}}
; A git config in another .config than this run's environment names.
(deny file-write* (regex #"/\.config/git/config$"))

; Credential staging: the payload an exfil attempt is after. Egress is
; already governed, but denying the read removes the reward for finding a
; channel we missed. The agent needs none of these (HiddenFolders): the
; forwarders outside this sandbox read the person's OneCLI key and the
; sessions their sign-in started before it starts, and the agent's own
; onecli speaks through the run's forwarder.
;
; A read-deny matches a path, so it holds only while the folder stays at
; that path. 'mv ~/.onecli/credentials x && cat x/device-key' read the key
; until these rules also denied:
;   - unlink of each hidden folder and every folder above it, and making one
;     that is missing;
;   - a clone of a folder above one: clonefile copies a whole folder in one
;     call, and Seatbelt checks the folder it names, not what is inside.
; Every other write in a hidden folder is denied as well: ~/.ssh/config and
; ~/.aws/config can name a command that the next ssh or aws runs.
;
; The folders above are literals, not subpaths, so what else is in them can
; still be replaced: onecli writes ~/.onecli/agent.env by a fresh file and a
; rename.
{{HIDDEN}}
`

// runsLater are the files and folders in the home that something outside the
// sandbox runs, or reads for a command to run, later: launchd at login, the
// person's next shell, their next git command, and the next enforced run,
// which the last two set up.
//
// Those two are named, and not all of ~/.onecli: it also holds config.json,
// which 'onecli config set' writes from inside an enforced session. A deny of
// the whole folder broke that with a raw "operation not permitted", and the
// audit's own probes missed it because they only wrote to a made-up path.
var runsLater = []string{
	"Library/LaunchAgents",
	".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout",
	".bash_profile", ".bash_login", ".profile", ".bashrc", ".bash_logout",
	".gitconfig", ".config/git",
	".onecli/enforce-wrap.sb", ".onecli/enforce-sandbox-settings.json",
}

// profileFor renders the profile for a home directory, the directory the agent
// starts in and this run's environment (moved). Exported through
// Profile()/Materialize() so the audit and the enforced run share one
// definition: two copies of a security policy is how the docker.sock rule
// stayed broken while a text assertion passed.
func profileFor(home, dir string, forwarderPort uint16) string {
	hooks, hooksKept := locate(home, gitHooks(dir), sampleHook)
	later, laterKept := locate(home, slices.Concat(inHome(home, runsLater), moved(dir)), nil)
	hidden, hiddenKept := locate(home, inHome(home, HiddenFolders()), nil)
	return strings.NewReplacer(
		"{{GIT_HOOKS}}", denyRule("file-write*", "subpath", hooks)+"\n"+
			denyRule("file-write-unlink file-write-create", "literal", hooksKept),
		"{{RUNS_LATER}}", denyRule("file-write*", "subpath", later)+"\n"+
			denyRule("file-write-unlink file-write-create", "literal", laterKept),
		"{{HIDDEN}}", denyRule("file-read* file-write*", "subpath", hidden)+"\n"+
			denyRule("file-write-unlink file-write-create file-clone", "literal", hiddenKept),
		"{{PORT}}", strconv.Itoa(int(forwarderPort)),
	).Replace(seatbeltProfileTemplate)
}

// inHome is the paths of the named files and folders in the home. Each has
// two spellings, for a home such as link/..: ssh opens the first, and onecli
// the second, where Join has dropped the link.
func inHome(home string, names []string) []string {
	var paths []string
	for _, name := range names {
		paths = append(paths, home+"/"+name, filepath.Join(home, name))
	}
	return paths
}

// moved is where the environment puts files of runsLater in place of the home,
// for a run that starts in dir. A shell takes a relative path from there, and
// git mostly from the top of the repository.
func moved(dir string) []string {
	var paths []string
	for _, start := range []string{dir, repoTop(dir)} {
		if folder := os.Getenv("ZDOTDIR"); folder != "" {
			for _, name := range runsLater {
				if strings.HasPrefix(name, ".z") {
					paths = append(paths, from(start, folder)+"/"+name)
				}
			}
		}
		if folder := os.Getenv("XDG_CONFIG_HOME"); folder != "" {
			paths = append(paths, from(start, folder)+"/git")
		}
		if file := os.Getenv("GIT_CONFIG_GLOBAL"); file != "" {
			paths = append(paths, from(start, file))
		}
	}
	return paths
}

// repoTop is the top folder of the git repository dir is in, or dir outside one.
func repoTop(dir string) string {
	_, folder := follow(dir)
	for ; folder != filepath.Dir(folder); folder = filepath.Dir(folder) {
		if _, err := os.Stat(folder + "/.git"); err == nil {
			return folder
		}
	}
	return dir
}

// from is what path names, seen from dir.
func from(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return dir + "/" + path
}

// gitHooks is the hooks folder of each git repository dir is in, and the files
// that say where it is: an agent that changed one would have the next run keep
// another folder in place. In a worktree or a submodule, .git is a file that
// names the git folder, and commondir in a worktree's git folder names the one
// it shares, which has the hooks.
func gitHooks(dir string) []string {
	var paths []string
	// The shell may have come here through a link, and git looks above the
	// folder that leads to.
	_, dir = follow(dir)
	for below := ""; dir != below; dir = filepath.Dir(dir) {
		below = dir
		git := dir + "/.git"
		if folder := folderIn(dir, git); folder != "" {
			paths = append(paths, git)
			git = folder
		}
		if !isFolder(git) {
			continue
		}
		paths = append(paths, git+"/commondir")
		if folder := folderIn(git, git+"/commondir"); folder != "" {
			git = folder
		}
		paths = append(paths, git+"/hooks")
	}
	return paths
}

// folderIn is the folder a git file in dir names, or "" when it names none. An
// agent can make the file a link to a key, and can read the profile, so
// nothing else the file holds may get there. It can make it a pipe too, and
// reading one would never end.
func folderIn(dir, file string) string {
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	path := from(dir, strings.TrimRight(strings.TrimPrefix(string(data), "gitdir: "), "\r\n"))
	if !isFolder(path) {
		return ""
	}
	return path
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// locate returns where each path really is, and what has to stay in place for
// it to be there: the symlinks on the way, so none can be pointed elsewhere,
// and every folder above. Seatbelt matches the real path of a file, so a rule
// on the path of a symlink would load cleanly and match nothing. A symlink in
// one of the folders, such as a ~/.ssh/config that leads to a dotfiles repo, is
// one more path, and so is one in a folder that leads to. It leaves out the
// symlinks that match except, when there is one.
func locate(home string, paths []string, except *regexp.Regexp) (real, kept []string) {
	for todo := slices.Clone(paths); len(todo) > 0; todo = todo[1:] {
		links, end := follow(todo[0])
		kept = append(kept, links...)
		for _, place := range append(links, end) {
			// Up to the root, which nothing can rename or clone.
			for dir := filepath.Dir(place); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
				kept = append(kept, dir)
			}
		}
		// A link to /dev/null stands for an empty file, and every command writes
		// to that. A folder seen before is where a loop of links ends. A link in a
		// folder can lead up to the home too, and no program runs with all of that
		// denied. When the folder itself does, materialize refuses the run.
		if strings.HasPrefix(end, "/dev/") || slices.Contains(real, end) || holds(end, home) {
			continue
		}
		real = append(real, end)
		todo = append(todo, linksIn(end, except)...)
	}
	return real, kept
}

// holds reports whether path is folder or something in it. It compares the
// folders and not their names, which can differ in letter case.
func holds(folder, path string) bool {
	want, _ := os.Stat(folder)
	for _, path = follow(path); ; path = filepath.Dir(path) {
		if got, _ := os.Stat(path); os.SameFile(want, got) {
			return true
		}
		if path == filepath.Dir(path) {
			return false
		}
	}
}

// sampleHook is what the profile lets an agent write in a hooks folder. It could
// make one a link to a folder of the person's, and a next run that followed it
// would deny writes there.
var sampleHook = regexp.MustCompile(`/\.git/hooks/[^/]*\.sample$`)

// linksIn is the symlinks in a folder, at any depth, but for what matches
// except. What cannot be read has none.
func linksIn(folder string, except *regexp.Regexp) []string {
	var links []string
	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case except != nil && except.MatchString(path):
			if entry.IsDir() {
				return fs.SkipDir
			}
		case entry.Type() == fs.ModeSymlink:
			links = append(links, path)
		}
		return nil
	})
	return links
}

// denyRule renders one deny of the operations on the paths, each named once. A
// deny that names none would hold for every path, so there is no rule then.
func denyRule(operations, match string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	slices.Sort(paths)
	rule := "(deny " + operations
	for _, path := range slices.Compact(paths) {
		rule += "\n  (" + match + ` "` + profileEscaper.Replace(path) + `")`
	}
	return rule + ")"
}

// maxLinks is how many symlinks the kernel goes through before it gives up on
// a path.
const maxLinks = 32

// follow walks path as the kernel does. It returns the symlinks on the way,
// each at its own real path, and the real path at the end. For a path the
// kernel gives up on, such as a loop, that is the symlink it stopped at.
//
// filepath.EvalSymlinks fails where nothing exists yet. A hidden folder can be
// made after the profile is written, also at the end of a link.
func follow(path string) (links []string, real string) {
	if filepath.IsAbs(path) {
		real = "/"
	}
	for rest := strings.Split(path, "/"); len(rest) > 0; {
		real, rest = filepath.Join(real, rest[0]), rest[1:]
		target, err := os.Readlink(real)
		if err != nil {
			continue
		}
		if len(links) == maxLinks {
			break
		}
		links = append(links, real)
		rest = append(strings.Split(target, "/"), rest...)
		real = filepath.Dir(real)
		if filepath.IsAbs(target) {
			real = "/"
		}
	}
	return links, real
}

// profileEscaper makes a path safe inside a string of the profile. A symlink
// can lead to a folder with any name, and a quote in one must not end the
// string and add a rule of its own.
var profileEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// sandboxExecPath is where macOS ships sandbox-exec. A fixed path, not
// LookPath: a PATH-shadowed sandbox-exec must never become the
// enforcement layer.
const sandboxExecPath = "/usr/bin/sandbox-exec"

func available() error {
	if _, err := os.Stat(sandboxExecPath); err != nil {
		return fmt.Errorf("%s not found: cannot apply the OS sandbox", sandboxExecPath)
	}
	return nil
}

func launcherPath() string { return sandboxExecPath }

// profile returns the rendered profile for the current user. Empty home
// is not silently tolerated: rules on paths with no home would load cleanly
// and match nothing, which is the silent-no-op failure this package
// exists to avoid.
func profile(forwarderPort uint16) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir, _ := os.Getwd() // "" when it is gone, and that is in no repository
	return profileFor(home, dir, forwarderPort)
}

// materialize writes the Seatbelt profile under ~/.onecli and returns its
// path, rewriting only when stale.
func materialize(forwarderPort uint16) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home dir: %w", err)
	}
	start, _ := os.Getwd()
	later := slices.Concat(inHome(home, runsLater), moved(start))
	for _, path := range slices.Concat(inHome(home, HiddenFolders()), later, gitHooks(start)) {
		if _, end := follow(path); holds(end, home) {
			return "", fmt.Errorf("%s leads to %s, so the sandbox cannot protect it without closing your whole home folder to the agent. Point it at a folder of its own", path, end)
		}
	}
	dir := filepath.Join(home, ".onecli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating profile dir: %w", err)
	}
	// The agent cannot make a folder the profile keeps in place, and its tools
	// need some that may be missing, such as ~/.config.
	_, kept := locate(home, later, nil)
	for _, folder := range kept {
		_ = os.MkdirAll(folder, 0o700)
	}
	rendered := profile(forwarderPort)
	path := filepath.Join(dir, "enforce-wrap.sb")
	if existing, err := os.ReadFile(path); err == nil && string(existing) == rendered {
		return path, nil
	}
	if err := os.WriteFile(path, []byte(rendered), 0o600); err != nil {
		return "", fmt.Errorf("writing sandbox profile: %w", err)
	}
	return path, nil
}

// wrapArgv builds the sandbox-exec argv: sandbox-exec -f <profile> <binary> <args...>.
func wrapArgv(profilePath, binary string, args []string) []string {
	return append([]string{"sandbox-exec", "-f", profilePath, binary}, args...)
}
