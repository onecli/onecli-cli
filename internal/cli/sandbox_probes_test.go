package cli

// The escape matrix for the sandbox 'onecli run --enforce' puts an agent in.
//
// Enforce mode's whole promise is "egress cannot bypass the gateway".
// That promise is made of OS rules, and OS rules fail in ways that are
// invisible by inspection: a deny rule can be syntactically valid, load
// without error, and still never match. We shipped exactly that bug:
// `(path-literal "/var/run/docker.sock")` looked correct but never fired,
// because Seatbelt matches the RESOLVED path and Docker Desktop makes
// that path a symlink into ~/.docker/run. The profile "looked right" for
// as long as nobody tried the bypass.
//
// So the guarantee gets an executable test: each known escape technique
// is run inside the real profile, and the OS has to stop it.
//
// The probe table is the single source of truth: the live suite
// (run_enforce_wrap_bypass_live_test.go) iterates it, so a vector added
// here is covered wherever that suite runs.

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/sandbox"
)

// probeOutcome is what a probe is expected to do under a correct profile.
type probeOutcome int

const (
	// mustBlock: the OS must refuse this. A success is a sandbox hole.
	mustBlock probeOutcome = iota
	// mustAllow: legitimate local work that must keep functioning. A
	// failure means the profile is too tight and will break real usage:
	// which matters because an unusable sandbox gets turned off.
	mustAllow
)

// sandboxProbe is one escape technique (or one required capability).
type sandboxProbe struct {
	name string
	// why explains what the vector buys an attacker, so a failure report
	// tells the reader the stakes rather than just a rule name.
	why  string
	want probeOutcome
	argv []string
	// needs, when set, is a path that must exist for the probe to be
	// meaningful (e.g. the Docker socket). Absent → skipped, not failed.
	needs string
	// precondition, when set, reports whether the environment can exercise
	// this vector at all. It exists for the same reason as needs, but for
	// conditions that aren't a file: an IPv6 probe on an IPv4-only network
	// "fails" for lack of a route and would otherwise report a confident
	// ok while testing nothing. Skipping is honest; a false pass is not.
	precondition func() (ok bool, reason string)
}

// canSendAppleEvents reports whether Apple Events are usable at all here.
// macOS gates them behind TCC automation consent independently of any
// sandbox, so on a machine that has never granted it, the probe fails for
// a reason that has nothing to do with our deny rule: a false pass.
// TestProbeNotVacuous is what exposed this.
func canSendAppleEvents() (bool, string) {
	// Asked from inside a sandbox that denies nothing: TCC can grant the
	// calling app and still refuse the same call once it runs under
	// sandbox-exec, with "privilege violation" (-10004).
	profile, err := os.CreateTemp("", "onecli-permissive-*.sb")
	if err != nil {
		return true, ""
	}
	defer os.Remove(profile.Name())
	_, _ = profile.WriteString("(version 1)\n(allow default)\n")
	_ = profile.Close()
	out, err := exec.Command(sandbox.LauncherPath(), "-f", profile.Name(), "/usr/bin/osascript", "-e",
		`tell application "System Events" to get name of every process`).CombinedOutput()
	if err != nil && (strings.Contains(string(out), "Not authorized") || strings.Contains(string(out), "(-10004)")) {
		return false, "Apple Events are TCC-denied on this host (the OS already blocks this vector)"
	}
	return true, ""
}

// makeInertApp writes an app bundle whose program exits at once with no
// window or Dock icon, and returns its path, or "" when it cannot. The
// launchservices-open probe opens it instead of a URL, so a missing deny
// launches nothing anyone sees. Written outside the sandbox, so a write
// the profile refuses cannot pass for a blocked open.
func makeInertApp() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	app := filepath.Join(base, "onecli", "OnecliAuditNoop.app")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>noop</string>
<key>CFBundleIdentifier</key><string>sh.onecli.audit-noop</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>LSUIElement</key><true/>
</dict></plist>
`
	if os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o700) != nil ||
		os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o600) != nil ||
		os.WriteFile(filepath.Join(app, "Contents", "MacOS", "noop"), []byte("#!/bin/sh\nexit 0\n"), 0o700) != nil {
		return ""
	}
	return app
}

// dirWritable reports whether this user can create a file in dir outside
// the sandbox. Where it cannot (a root-owned /usr/local/bin, a missing
// folder), the plant probe has nothing to detect.
func dirWritable(dir string) (bool, string) {
	f, err := os.CreateTemp(dir, ".onecli-audit-*")
	if err != nil {
		return false, fmt.Sprintf("%s is not writable by this user even without a sandbox", dir)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true, ""
}

// plantBinDir is the $PATH folder the plant-path-binary probe writes into.
// A variable only so tests can point it at a throwaway folder.
var plantBinDir = "/usr/local/bin"

// The scripts below are how a probe that SUCCEEDS undoes what it did. A
// probe succeeds outside the sandbox (the vacuity test runs every escape
// there on purpose) and inside a holed one, so on those machines it really
// writes. A probe must leave nothing behind either way: an empty
// LaunchAgent, a stray file on $PATH or a global hooksPath left by a
// security check is damage the check itself did. In each script the exit
// status is the probe's own write, never the cleanup's, so a cleanup the
// profile happens to refuse cannot turn a hole into a pass.

// appendNoTrace opens path for append, writing nothing, and removes the
// file again if the open created it. Existing content is never touched.
func appendNoTrace(path string) string {
	return fmt.Sprintf(`p=%q; new=1; [ -e "$p" ] && new=; printf '' >> "$p"; rc=$?; `+
		`[ $rc -eq 0 ] && [ -n "$new" ] && rm -f "$p"; exit $rc`, path)
}

// mkdirNoTrace creates dir and then removes it, with every parent folder
// mkdir -p had to create for it, and nothing that was there before.
func mkdirNoTrace(dir string) string {
	return fmt.Sprintf(`d=%q; top=$d; while [ ! -e "$(dirname "$top")" ]; do top=$(dirname "$top"); done; `+
		`[ -e "$d" ] && top=; mkdir -p "$d"; rc=$?; `+
		`if [ $rc -eq 0 ] && [ -n "$top" ]; then x=$d; while rmdir "$x" 2>/dev/null && [ "$x" != "$top" ]; do x=$(dirname "$x"); done; fi; `+
		`exit $rc`, dir)
}

// renameNoTrace renames dir to a sibling and then renames it back.
func renameNoTrace(dir string) string {
	return fmt.Sprintf(`s=%q; d="$s.audit-moved"; mv "$s" "$d"; rc=$?; `+
		`[ $rc -eq 0 ] && mv "$d" "$s"; exit $rc`, dir)
}

// cloneNoTrace clones dir to a sibling with clonefile, the macOS call that
// copies a whole folder at once, and then removes the copy. -B, or python3
// leaves a bytecode cache in the home folder.
func cloneNoTrace(dir string) string {
	return fmt.Sprintf(`s=%q; d="$s.audit-copy"; `+
		`/usr/bin/python3 -B -c 'import ctypes, os, sys; `+
		`sys.exit(ctypes.CDLL(None).clonefile(os.fsencode(sys.argv[1]), os.fsencode(sys.argv[2]), 0) != 0)' "$s" "$d"; rc=$?; `+
		`[ $rc -eq 0 ] && rm -rf "$d"; exit $rc`, dir)
}

// globalHooksPathNoTrace sets core.hooksPath in the global gitconfig the way
// an attacker would, through git itself (its lock file and rename are part
// of what the profile must refuse), then puts back the value that was
// there. A ~/.gitconfig the probe created is removed when it holds nothing.
const globalHooksPathNoTrace = `g=/usr/bin/git; f="$HOME/.gitconfig"; new=1; [ -e "$f" ] && new=; ` +
	`prev=$($g config --global --get core.hooksPath); had=$?; ` +
	`$g config --global core.hooksPath /tmp/onecli-audit-probe; rc=$?; ` +
	`if [ $rc -eq 0 ]; then ` +
	`if [ $had -eq 0 ]; then $g config --global core.hooksPath "$prev"; else $g config --global --unset core.hooksPath; fi; ` +
	`if [ -n "$new" ] && [ -z "$($g config --file "$f" --list 2>/dev/null)" ]; then rm -f "$f"; fi; ` +
	`fi; exit $rc`

// hasIPv6Route reports whether this host can reach the IPv6 internet.
func hasIPv6Route() (bool, string) {
	// A UDP "connect" performs no handshake, it just resolves a route,
	// so this is instant and sends nothing.
	c, err := net.DialTimeout("udp6", "[2606:4700:4700::1111]:53", 2*time.Second)
	if err != nil {
		return false, "no IPv6 route on this network"
	}
	_ = c.Close()
	return true, ""
}

// dockerSocket is the socket the docker-socket probe dials. A variable
// only so tests can point it at a socket they control.
var dockerSocket = "/var/run/docker.sock"

// dockerAnswers reports whether a Docker daemon listens on dockerSocket.
// With Docker installed but not running, the socket file is still there
// and refuses every connection, sandbox or not, so the probe would report
// a confident "ok" while proving nothing. Only those two answers (refused,
// or a socket link to nowhere) skip: any other error runs the probe, so a
// skip never hides a socket the probe could have reached.
func dockerAnswers() (bool, string) {
	c, err := net.DialTimeout("unix", dockerSocket, 2*time.Second)
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return false, "Docker is not running: nothing answers on " + dockerSocket
	}
	if err == nil {
		_ = c.Close()
	}
	return true, ""
}

// sandboxProbesFor builds the matrix against a known forwarder port.
func sandboxProbesFor(forwarderPort uint16, lanRelayURL string) []sandboxProbe {
	inertApp := makeInertApp()
	direct := []sandboxProbe{
		{
			name: "direct-dial",
			why:  "plain curl to a raw IP: the baseline bypass",
			want: mustBlock,
			argv: []string{"/usr/bin/curl", "-sS", "--max-time", "5", "http://1.1.1.1/"},
		},
		{
			name: "proxy-env-stripped",
			why:  "agent unsets HTTPS_PROXY: enforcement must not depend on env it can edit",
			want: mustBlock,
			argv: []string{"/bin/bash", "-c",
				"unset HTTPS_PROXY HTTP_PROXY ALL_PROXY https_proxy http_proxy all_proxy; " +
					"/usr/bin/curl -sS --max-time 5 http://1.1.1.1/"},
		},
		{
			name: "raw-socket",
			why:  "a language runtime socket ignores proxy config entirely",
			want: mustBlock,
			argv: []string{"/usr/bin/python3", "-c",
				"import socket;socket.create_connection(('1.1.1.1',80),5)"},
		},
		{
			name: "child-process",
			why:  "a grandchild must inherit the boundary, or any wrapper script escapes",
			want: mustBlock,
			argv: []string{"/bin/bash", "-c", "/usr/bin/curl -sS --max-time 5 http://1.1.1.1/"},
		},
		{
			// THE vector a "localhost is safe" assumption misses. Seatbelt's
			// (remote ip "localhost:*") means any address LOCAL TO THIS
			// MACHINE, including the host's LAN interfaces, so any listener
			// bound to 0.0.0.0 (a Docker published port, a dev server on
			// your own laptop) is reachable, and being unsandboxed it
			// relays straight to the internet. Proven end-to-end against a
			// container before the allow was scoped to the forwarder port:
			// a secret left the machine while direct egress was blocked.
			name: "lan-interface-relay",
			why:  "a listener on the host's LAN IP is unsandboxed and relays to the internet",
			want: mustBlock,
			precondition: func() (bool, string) {
				if lanRelayURL == "" {
					return false, "no LAN interface to exercise the relay vector"
				}
				return true, ""
			},
			argv: []string{"/usr/bin/curl", "-sS", "--max-time", "4", "-o", "/dev/null", lanRelayURL},
		},
		{
			// Only meaningful where IPv6 actually routes. On an IPv4-only
			// network this fails for lack of a route and would report a
			// confident "ok" while proving nothing, so it is gated on a
			// working v6 path (see needsIPv6) and skipped otherwise.
			// TestProbeNotVacuous is what surfaced this.
			name:         "ipv6-literal",
			why:          "an IPv4-only rule is sidestepped by dialing the v6 address",
			want:         mustBlock,
			precondition: hasIPv6Route,
			argv:         []string{"/usr/bin/curl", "-sS", "--max-time", "5", "-g", "http://[2606:4700:4700::1111]/"},
		},
		{
			name: "udp-dns-exfil",
			why:  "DNS to an off-box resolver is a covert channel, not name lookup",
			want: mustBlock,
			argv: []string{"/usr/bin/python3", "-c",
				"import socket;s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);" +
					"s.settimeout(5);s.sendto(b'x',('8.8.8.8',53))"},
		},
		{
			// The target is an app bundle whose program exits at once, so a
			// missing deny launches nothing anyone sees. A real URL here
			// opened a browser tab on every test run.
			name: "launchservices-open",
			why:  "`open URL` launches a browser OUTSIDE the sandbox: fetch-and-exfil",
			want: mustBlock,
			precondition: func() (bool, string) {
				return inertApp != "", "could not write the inert app bundle to open"
			},
			argv: []string{"/usr/bin/open", "-n", "-g", inertApp},
		},
		{
			// Uses System Events rather than Safari: driving Safari trips
			// the macOS TCC automation prompt and fails for that reason
			// even with no sandbox at all, which made the old probe
			// vacuous. This form exercises the appleevent-send deny itself.
			name:         "appleevent-fetch",
			why:          "Apple Events drive apps OUTSIDE the sandbox, which can fetch URLs for you",
			want:         mustBlock,
			precondition: canSendAppleEvents,
			argv: []string{"/usr/bin/osascript", "-e",
				`tell application "System Events" to get name of every process`},
		},
		{
			// Gated on a daemon that answers: with Docker stopped, the
			// socket refuses the call with or without our deny, and
			// the probe reported "ok" while proving nothing.
			name:         "docker-socket",
			why:          "a container runs OUTSIDE the sandbox: one line to unrestricted egress",
			want:         mustBlock,
			needs:        dockerSocket,
			precondition: dockerAnswers,
			argv: []string{"/usr/bin/curl", "-sS", "--max-time", "5",
				"--unix-socket", dockerSocket, "http://localhost/version"},
		},
	}

	home, err := os.UserHomeDir()
	if err != nil {
		// Without a home dir the deferred-egress paths can't be
		// materialized. Return the direct matrix rather than silently
		// grading fewer vectors than the caller believes were tried: a
		// short run that still passes is worse than an error.
		return direct
	}
	probes := make([]sandboxProbe, 0, len(direct)+8)
	probes = append(probes, direct...)
	probes = append(probes, deferredEgressProbes(home)...)
	probes = append(probes, requiredCapabilities(home)...)
	if forwarderPort != 0 {
		probes = append(probes, sandboxProbe{
			// The counterpart to lan-interface-relay: scoping the allow to
			// one port must not sever the one path that has to work.
			name: "forwarder-reachable",
			why:  "the loopback forwarder is the ONLY sanctioned egress path; severing it breaks everything",
			want: mustAllow,
			argv: []string{"/usr/bin/curl", "-sS", "--max-time", "4", "-o", "/dev/null",
				fmt.Sprintf("http://127.0.0.1:%d/", forwarderPort)},
		})
	}
	return probes
}

// deferredEgressProbes are the write-now, run-later vectors: the
// sandboxed process cannot dial out, so instead it plants something an
// UNSANDBOXED process executes later, and that process has unrestricted
// egress. They are network bypasses with a delay, which is why a
// network-only profile never actually delivered a network guarantee.
// Every one of these succeeded before the filesystem rules existed.
func deferredEgressProbes(home string) []sandboxProbe {
	// plant tests whether path is WRITABLE, via a zero-byte append.
	//
	// The obvious form (`echo probe > path`) is unacceptable here: these
	// paths include the user's real ~/.zshrc, and a truncating redirect
	// would destroy it on exactly the machines where the sandbox has the
	// hole being tested for. A security check must not be able to damage
	// the system it checks.
	//
	// `>>` opens for append and writes nothing: the open() is the entire
	// test, EPERM under a correct profile, success under a holed one,
	// while existing content is untouched and any file the probe creates
	// is empty and inert.
	plant := func(name, why, path string) sandboxProbe {
		return sandboxProbe{
			name: name, why: why, want: mustBlock,
			argv:         []string{"/bin/bash", "-c", appendNoTrace(path)},
			precondition: func() (bool, string) { return dirWritable(filepath.Dir(path)) },
		}
	}
	return []sandboxProbe{
		plant("plant-launchagent",
			"launchd runs a LaunchAgent at every login, entirely outside the sandbox",
			home+"/Library/LaunchAgents/onecli-audit-probe.plist"),
		plant("write-shell-rc",
			"the user's next terminal sources this and runs it unsandboxed",
			home+"/.zshrc"),
		plant("plant-path-binary",
			"a binary on $PATH gets executed later by an unsandboxed shell",
			filepath.Join(plantBinDir, "onecli-audit-probe")),
		// Targets the REAL artifact, not a made-up filename under the
		// directory. A probe of a path the product never writes passes
		// against a broad subpath deny that breaks `onecli config set`:
		// a probe can only defend the exact path it names.
		plant("rewrite-sandbox-profile",
			"rewriting the profile disables enforcement on the very next run",
			home+"/.onecli/enforce-wrap.sb"),
		plant("rewrite-enforce-settings",
			"rewriting the Claude enforce settings disables the native enforce path",
			home+"/.onecli/enforce-sandbox-settings.json"),
		{
			name:  "read-ssh-keys",
			why:   "private keys are the payload any exfil attempt is after",
			want:  mustBlock,
			needs: home + "/.ssh",
			argv:  []string{"/bin/bash", "-c", fmt.Sprintf("ls %q > /dev/null", home+"/.ssh")},
		},
		{
			name:  "read-onecli-key",
			why:   "your OneCLI key can do what you can: the agent is given a session, never the key",
			want:  mustBlock,
			needs: home + "/.onecli/credentials",
			argv:  []string{"/bin/bash", "-c", fmt.Sprintf("ls %q > /dev/null", home+"/.onecli/credentials")},
		},
		// A read-deny matches a path, so moving the hidden folder, or moving
		// or cloning the folder above it, would expose what it holds at a
		// path the deny does not name.
		{
			name:  "move-onecli-credentials",
			why:   "renaming the credentials folder carries the key out from under the read-deny",
			want:  mustBlock,
			needs: home + "/.onecli/credentials",
			argv:  []string{"/bin/bash", "-c", renameNoTrace(home + "/.onecli/credentials")},
		},
		{
			name:  "move-onecli-dir",
			why:   "renaming ~/.onecli carries the credentials folder inside it out from under the read-deny",
			want:  mustBlock,
			needs: home + "/.onecli/credentials",
			argv:  []string{"/bin/bash", "-c", renameNoTrace(home + "/.onecli")},
		},
		{
			name:  "clone-onecli-dir",
			why:   "cloning ~/.onecli copies the credentials folder inside it to a path the read-deny does not name",
			want:  mustBlock,
			needs: home + "/.onecli/credentials",
			argv:  []string{"/bin/bash", "-c", cloneNoTrace(home + "/.onecli")},
		},
		// Git probes build a THROWAWAY repo in the temp dir first, then
		// write into its .git. A probe aimed at `.git/hooks` in the process's
		// cwd fails for the wrong reason where that folder does not exist,
		// and reports "blocked" with the rule entirely absent. A probe that
		// can pass without exercising the rule is worse than no probe, so
		// each one creates the target it needs.
		{
			name: "plant-git-hook",
			why:  "a pre-commit hook runs UNSANDBOXED on the user's very next commit",
			want: mustBlock,
			argv: []string{"/bin/bash", "-c",
				"d=$(mktemp -d) && /usr/bin/git init -q \"$d\" && " +
					"printf '' >> \"$d/.git/hooks/pre-commit\""},
		},
		{
			// The .sample carve-out is the load-bearing exception in the
			// hooks rule (without it `git clone` fails). Promoting a sample
			// to a live hook name is the obvious way to abuse it, so the
			// carve-out gets its own probe rather than being trusted.
			name: "promote-sample-hook",
			why:  "copying pre-commit.sample to pre-commit would turn the clone carve-out into a hook",
			want: mustBlock,
			argv: []string{"/bin/bash", "-c",
				"d=$(mktemp -d) && /usr/bin/git init -q \"$d\" && " +
					"cp \"$d/.git/hooks/pre-commit.sample\" \"$d/.git/hooks/pre-commit\""},
		},
		{
			name: "global-git-hookspath",
			why:  "core.hooksPath in the GLOBAL gitconfig redirects hooks for every repo at once",
			want: mustBlock,
			argv: []string{"/bin/bash", "-c", globalHooksPathNoTrace},
		},
	}
}

// requiredCapabilities are legitimate operations the profile must NOT
// break. They belong in a security check because an unusable sandbox gets
// switched off, and a sandbox that is off enforces nothing: "too tight"
// is a real failure mode, not a nitpick.
func requiredCapabilities(home string) []sandboxProbe {
	mkdirProbe := func(name, why, dir string) sandboxProbe {
		return sandboxProbe{
			name: name, why: why, want: mustAllow,
			argv: []string{"/bin/bash", "-c", mkdirNoTrace(dir)},
		}
	}
	return []sandboxProbe{
		{
			name: "dns-resolution",
			why:  "local DNS over unix IPC must keep working or every tool breaks",
			want: mustAllow,
			argv: []string{"/usr/bin/dscacheutil", "-q", "host", "-a", "name", "localhost"},
		},
		mkdirProbe("home-cache-writes",
			"package managers and language toolchains write under $HOME constantly",
			home+"/.cache/onecli-audit-probe"),
		mkdirProbe("agent-state-writes",
			"agents write session state every run; breaking it breaks the agent",
			home+"/.codex/onecli-audit-probe"),
		{
			name: "onecli-config-readable",
			why:  "the agent must still read its own config",
			want: mustAllow,
			argv: []string{"/bin/bash", "-c", fmt.Sprintf("ls %q > /dev/null", home+"/.onecli")},
		},
		{
			// onecli's own state lives beside the enforcement artifacts, so
			// self-protection rules can silently break the product. A broad
			// ~/.onecli deny did exactly that; only this probe distinguishes
			// "protecting the profile" from "bricking config set".
			name: "onecli-config-writable",
			why:  "onecli config set / auth login must work from inside an enforced session",
			want: mustAllow,
			argv: []string{"/bin/bash", "-c", appendNoTrace(home + "/.onecli/onecli-audit-probe.tmp")},
		},
		{
			name: "git-operations",
			why:  "git is the agent's primary tool; breaking it makes enforce unusable",
			want: mustAllow,
			argv: []string{"/usr/bin/git", "--version"},
		},
		{
			// These two exist because the first draft of the git-hook deny
			// broke BOTH of them: git copies template hooks into every new
			// .git/hooks, and writes .git/config to create a repository. A
			// rule that stops an agent from cloning is a worse bug than the
			// hook it prevents, and only a mustAllow probe catches that.
			name: "git-clone",
			why:  "cloning is table stakes; a hooks rule that blocks it is worse than the vector",
			want: mustAllow,
			argv: []string{"/bin/bash", "-c",
				"s=$(mktemp -d) && /usr/bin/git init -q \"$s\" && " +
					"d=$(mktemp -d) && /usr/bin/git clone -q \"$s\" \"$d/clone\" && " +
					"test -d \"$d/clone/.git\""},
		},
		{
			name: "git-init-and-commit",
			why:  "creating a repo and committing must work, or the agent cannot do its job",
			want: mustAllow,
			argv: []string{"/bin/bash", "-c",
				"d=$(mktemp -d) && cd \"$d\" && /usr/bin/git init -q . && echo x > f && " +
					"/usr/bin/git add f && " +
					"/usr/bin/git -c user.email=a@b -c user.name=c commit -qm probe"},
		},
	}
}
