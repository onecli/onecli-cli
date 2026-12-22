//go:build darwin

package sandbox

// macOS backend: sandbox-exec with a generated Seatbelt profile that
// denies network-outbound except loopback. Seatbelt is inherited by the
// whole process tree and cannot be shed, so the only egress path is the
// loopback forwarder fronting the gateway.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/config"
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
// {{HOME}} is materialized by profileFor: Seatbelt performs no
// $HOME expansion, so an unexpanded placeholder would load cleanly and
// match nothing: the same silent-no-op shape as the docker.sock bug.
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

; Deferred egress: launchd runs these OUTSIDE the sandbox, at login/boot.
(deny file-write* (subpath "{{HOME}}/Library/LaunchAgents"))
(deny file-write* (subpath "/Library/LaunchAgents"))
(deny file-write* (subpath "/Library/LaunchDaemons"))

; Deferred egress: the user's next interactive shell is unsandboxed.
(deny file-write*
  (literal "{{HOME}}/.zshrc")
  (literal "{{HOME}}/.zshenv")
  (literal "{{HOME}}/.zprofile")
  (literal "{{HOME}}/.bashrc")
  (literal "{{HOME}}/.bash_profile")
  (literal "{{HOME}}/.profile"))

; Deferred egress: a dropped binary on $PATH runs unsandboxed later.
(deny file-write* (subpath "/usr/local/bin"))
(deny file-write* (subpath "/opt/homebrew/bin"))

; Deferred egress: git hooks run UNSANDBOXED on the user's next commit:
; the highest-frequency trigger in this class, and unremarkable coming
; from an agent whose job is editing repos. Path-relative (any .git
; anywhere) because the agent's repo isn't known when this is rendered.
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
(deny file-write* (regex #"/\.git/hooks/"))
(allow file-write* (regex #"/\.git/hooks/[^/]*\.sample$"))
(deny file-write* (literal "{{HOME}}/.gitconfig"))
(deny file-write* (regex #"/\.config/git/config$"))

; Self-protection: the sandbox profile and the Claude enforce settings
; are what make the NEXT run enforced. A sandboxed process that rewrites
; them disables enforcement on itself, so they are denied by name.
;
; Scoped to those two artifacts rather than all of ~/.onecli: the
; directory also holds config.json and credentials, which onecli's own
; commands legitimately write. Denying the whole subpath broke
; 'onecli config set' and 'onecli auth login' from inside an enforced
; session, with a raw "operation not permitted": a real regression that
; the audit's own probes missed because they only tested writes to a
; made-up path under the directory, never the paths the product uses.
; config.json stays readable: the agent's own onecli needs it.
(deny file-write* (literal "{{HOME}}/.onecli/enforce-wrap.sb"))
(deny file-write* (literal "{{HOME}}/.onecli/enforce-sandbox-settings.json"))

; Credential staging: the payload an exfil attempt is after. Egress is
; already governed, but denying the read removes the reward for finding a
; channel we missed.
(deny file-read* (subpath "{{HOME}}/.ssh"))
(deny file-read* (subpath "{{HOME}}/.aws"))

; The person's OneCLI key and the sessions their sign-in started (with
; their tokens). The agent holds neither: the forwarders outside this
; sandbox read them before it starts, and the agent's own onecli speaks
; through the run's forwarder. Both folders, since ONECLI_ENV=dev picks
; the second. A run whose sign-in is kept in the folder
; ONECLI_CREDENTIALS_DIR names gets one more rule, for that folder, after
; this text (see hidingNamedSignIn).
(deny file-read* (subpath "{{HOME}}/.onecli/credentials"))
(deny file-read* (subpath "{{HOME}}/.onecli/credentials-dev"))
`

// profileFor renders the profile for a home directory. Exported through
// Profile()/Materialize() so the audit and the enforced run share one
// definition: two copies of a security policy is how the docker.sock
// rule stayed broken while a text assertion passed.
//
// Seatbelt matches the real path of a file, so a home reached through a
// symlink is written as the folder it points to: with the link's own
// path every {{HOME}} rule would load cleanly and match nothing.
func profileFor(home string, forwarderPort uint16) string {
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	out := strings.ReplaceAll(seatbeltProfileTemplate, "{{HOME}}", home)
	return strings.ReplaceAll(out, "{{PORT}}", strconv.Itoa(int(forwarderPort)))
}

// hidingNamedSignIn adds to a rendered profile the folder
// ONECLI_CREDENTIALS_DIR names. A run with the variable set keeps its key
// and its sessions there, not in the home's two folders, so without this
// rule the agent could read them. The rule comes last: Seatbelt applies
// the last one that matches.
//
// The variable is read here, as the home folder is, and is not handed in
// by the caller: a caller that forgot it would get a profile that loads
// and hides nothing. For the same reason, a folder that cannot be written
// into the profile fails the run.
func hidingNamedSignIn(profile string) (string, error) {
	dir, err := config.NamedCredentialsDir()
	if err != nil {
		return "", err
	}
	if dir == "" {
		return profile, nil
	}
	path, err := seatbeltString(realPath(dir))
	if err != nil {
		return "", fmt.Errorf("the folder %s names cannot be hidden from the agent: %w", config.CredentialsDirVar, err)
	}
	return profile + "\n; The folder " + config.CredentialsDirVar + " names: this run's sign-in is kept there.\n" +
		"(deny file-read* (subpath " + path + "))\n", nil
}

// realPath is path with its symlinks followed, as Seatbelt matches it. A
// part that does not exist yet stays as written, under the real path of
// the part that does: /tmp/new is /private/tmp/new.
func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(realPath(parent), filepath.Base(path))
}

// seatbeltString writes s as a string of a Seatbelt profile. A control
// character is refused: a line break would end a comment or split a rule,
// and no folder of a sign-in needs one.
func seatbeltString(s string) (string, error) {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("its path has a control character")
		}
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`, nil
}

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
// is not silently tolerated: an unrendered {{HOME}} would load cleanly
// and match nothing, which is the silent-no-op failure this package
// exists to avoid. Nor is a folder ONECLI_CREDENTIALS_DIR names that
// cannot be hidden.
func profile(forwarderPort uint16) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	rendered, err := hidingNamedSignIn(profileFor(home, forwarderPort))
	if err != nil {
		return ""
	}
	return rendered
}

// materialize writes the Seatbelt profile under ~/.onecli and returns its
// path, rewriting only when stale.
func materialize(forwarderPort uint16) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home dir: %w", err)
	}
	dir := filepath.Join(home, ".onecli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating profile dir: %w", err)
	}
	rendered, err := hidingNamedSignIn(profileFor(home, forwarderPort))
	if err != nil {
		return "", err
	}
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
