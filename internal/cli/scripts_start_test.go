//go:build !windows

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// currentOnecli stands in for an onecli of this release. It writes each
// command line it is run with to $HOME/calls, one [argument] after the
// other, is signed in when $HOME/signed-in is there, and answers a
// sign-up and a connect with one JSON line.
const currentOnecli = `#!/bin/sh
for arg; do printf '[%s]' "$arg"; done >> "$HOME/calls"
echo >> "$HOME/calls"
case "$1" in
  --version) echo "onecli 3.16.0" ;;
  whoami) [ -f "$HOME/signed-in" ] && echo '{"email": "ada@example.com"}' ;;
  signup) echo '{"status":"unclaimed"}' ;;
  connect) echo '{"session_id":"ses_1"}' ;;
  config) echo "https://api.onecli.sh" ;;
esac
exit 0
`

// startRun is one run of start.sh on a machine where the installer puts
// currentOnecli in ~/.local/bin, which is not on the PATH.
type startRun struct {
	home           string
	stdout, stderr string
	// calls are the command lines onecli was run with.
	calls []string
}

// called reports whether onecli was run with a command line that starts
// with prefix, as currentOnecli writes it.
func (r startRun) called(prefix string) bool {
	for _, call := range r.calls {
		if strings.HasPrefix(call, prefix) {
			return true
		}
	}
	return false
}

// installedOnecli is where the run's installer put the command.
func installedOnecli(r startRun) string {
	return filepath.Join(r.home, ".local", "bin", "onecli")
}

// runStart runs start.sh with args. With terminal it runs under script,
// which gives it a terminal as a person's shell does, and stdout then
// holds everything. signedIn makes the machine signed in.
func runStart(t *testing.T, terminal, signedIn bool, env []string, args ...string) startRun {
	t.Helper()
	installer := "mkdir -p \"$HOME/.local/bin\" && cat > \"$HOME/.local/bin/onecli\" <<'STUB'\n" + currentOnecli + "STUB\nchmod +x \"$HOME/.local/bin/onecli\"\n"
	home, base := scriptHome(t, map[string][]byte{"install": []byte(installer)})
	if signedIn {
		writeFile(t, filepath.Join(home, "signed-in"), "")
	}
	script := filepath.Join("..", "..", "scripts", "start.sh")
	cmd := exec.Command("sh", append([]string{script}, args...)...) //nolint:gosec // the repository's own script
	if terminal {
		wrapper, err := exec.LookPath("script")
		if err != nil {
			t.Skip("no script command to give the run a terminal")
		}
		line := append([]string{"sh", script}, args...)
		if runtime.GOOS == "linux" {
			cmd = exec.Command(wrapper, "-qec", strings.Join(line, " "), "/dev/null") //nolint:gosec // the repository's own script
		} else {
			cmd = exec.Command(wrapper, append([]string{"-q", "/dev/null"}, line...)...) //nolint:gosec // the repository's own script
		}
	}
	// SSH_CONNECTION keeps the script off the clipboard of this machine.
	cmd.Env = append(append(base, "SSH_CONNECTION=test"), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("start.sh %v: %v\nstdout: %s\nstderr: %s", args, err, &stdout, &stderr)
	}
	calls, _ := os.ReadFile(filepath.Join(home, "calls"))
	return startRun{home: home, stdout: stdout.String(), stderr: stderr.String(), calls: strings.Split(strings.TrimSpace(string(calls)), "\n")}
}

// With no option start.sh picks the way in by who runs it: a token that
// was handed over connects, a signed-in machine is left as it is, a
// person at a terminal signs in, and anyone else signs up alone.
func TestStartPicksTheWayIn(t *testing.T) {
	const token = "ONECLI_AGENT_TOKEN=" + testToken
	for _, tc := range []struct {
		name               string
		terminal, signedIn bool
		env, args          []string
		// want is the command line onecli must be run with, and never the
		// ones it must not.
		want  string
		never []string
	}{
		{name: "no terminal: signs up", want: "[signup]", never: []string{"[login]", "[connect]"}},
		{name: "a terminal: signs in", terminal: true, args: []string{"--no-agent"}, want: "[login]", never: []string{"[signup]", "[connect]"}},
		{name: "a terminal, no browser", terminal: true, args: []string{"--no-agent", "--no-open"}, want: "[login][--no-open]", never: []string{"[signup]"}},
		{name: "a token: connects", env: []string{token}, want: "[connect][--from-env]", never: []string{"[login]", "[signup]", "[whoami]"}},
		{name: "a token at a terminal: connects", terminal: true, env: []string{token}, want: "[connect][--from-env]", never: []string{"[login]", "[signup]"}},
		{name: "signed in, no terminal: nothing", signedIn: true, want: "[whoami]", never: []string{"[login]", "[signup]", "[connect]"}},
		{name: "signed in at a terminal: nothing", terminal: true, signedIn: true, args: []string{"--no-agent"}, want: "[whoami]", never: []string{"[login]", "[signup]"}},
		{name: "--login with no terminal", args: []string{"--login", "--no-agent"}, want: "[login]", never: []string{"[signup]"}},
		{name: "--signup at a terminal", terminal: true, args: []string{"--signup"}, want: "[signup]", never: []string{"[login]", "[whoami]"}},
		{name: "--signup with a token", env: []string{token}, args: []string{"--signup"}, want: "[signup]", never: []string{"[connect]"}},
		{name: "--signup on a signed-in machine asks onecli", signedIn: true, args: []string{"--signup"}, want: "[signup]", never: []string{"[login]"}},
		{name: "what the agent needs is passed on",
			args: []string{"--services", "github,linear", "--email=ada@example.com", "--use-only", "--name", "agent box"},
			want: "[signup][--services][github,linear][--email][ada@example.com][--use-only][--name][agent box]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runStart(t, tc.terminal, tc.signedIn, tc.env, tc.args...)
			if !r.called(tc.want) {
				t.Fatalf("onecli was run with %q, want %s\nstdout: %s\nstderr: %s", r.calls, tc.want, r.stdout, r.stderr)
			}
			for _, never := range tc.never {
				if r.called(never) {
					t.Fatalf("onecli was run with %s: %q", never, r.calls)
				}
			}
		})
	}
}

// A sign-up prints onecli's answer on standard output. With --signup it
// is all of standard output, for a program to read. The commands the
// script names carry the full path, since ~/.local/bin is not on the PATH.
func TestStartSignupPrintsTheAnswerAndTheFullPath(t *testing.T) {
	r := runStart(t, false, false, nil, "--signup", "--services", "github")
	if r.stdout != "{\"status\":\"unclaimed\"}\n" {
		t.Fatalf("stdout is not the answer alone: %q", r.stdout)
	}
	onecli := installedOnecli(r)
	for _, want := range []string{"2/3  Signing this machine up", onecli + " exec -- <command>", onecli + " wait, or " + onecli + " status"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	// With no option the answer is on standard output too, after the steps.
	r = runStart(t, false, false, nil)
	if !strings.Contains(r.stdout, "\n{\"status\":\"unclaimed\"}\n") || !strings.Contains(r.stdout, installedOnecli(r)+" exec -- <command>") {
		t.Fatalf("stdout: %s", r.stdout)
	}
	// A token's connect names the full path as well, and keeps the API
	// the environment names for the token.
	r = runStart(t, false, false, []string{"ONECLI_AGENT_TOKEN=" + testToken, "ONECLI_API_HOST=https://onecli.example.com"})
	if !strings.Contains(r.stdout, installedOnecli(r)+" exec -- <command>") || r.called("[config]") {
		t.Fatalf("stdout: %s\ncalls: %q", r.stdout, r.calls)
	}
}

// An option that needs a value says so, and nothing is installed.
func TestStartRefusesAnOptionWithNoValue(t *testing.T) {
	_, env := scriptHome(t, nil)
	for _, option := range []string{"--services", "--email", "--name"} {
		out, err := runScript(t, env, "start.sh", "--signup", option)
		if err == nil || !strings.Contains(out, option+" needs a value") {
			t.Fatalf("%s: %v\n%s", option, err, out)
		}
	}
}
