// Package e2e runs the real onecli binary, with the system's own curl,
// against a stand-in API and gateway on this machine.
package e2e

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

const onWindows = runtime.GOOS == "windows"

// hardHome is a home folder as many people have on Windows: their name,
// with a space, and in letters that are not English.
const hardHome = "Dana Levi דנה"

// curl's own exit codes.
const (
	curlHTTPError = 22 // -f, and an answer of 400 or more
	curlUntrusted = 60 // the server's certificate is not trusted
)

// machine is one computer: onecli, a home folder, and the environment a
// command line there has.
type machine struct {
	t      *testing.T
	onecli string
	dir    string
	env    []string
}

// buildOnecli builds the real binary.
func buildOnecli(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "onecli")
	if onWindows {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/onecli").CombinedOutput(); err != nil {
		t.Fatalf("building onecli: %v\n%s", err, out)
	}
	return bin
}

// curlName is curl as a person types it. On Windows that is curl.exe: plain
// curl is another command in PowerShell 5.1.
func curlName() string {
	if onWindows {
		return "curl.exe"
	}
	return "curl"
}

// newMachine is a computer whose home folder has this name. Its environment
// is built from nothing: no proxy, key or curl setting of whoever runs the
// tests gets in.
func newMachine(t *testing.T, onecli, home string, env ...string) *machine {
	t.Helper()
	home = filepath.Join(t.TempDir(), home)
	temp, work := filepath.Join(home, "AppData", "Local", "Temp"), filepath.Join(home, "work")
	for _, d := range []string{temp, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	path := os.Getenv("PATH")
	if onWindows {
		// Windows' own curl, not the one Git brings: they read
		// certificates in different ways.
		path = filepath.Join(os.Getenv("SystemRoot"), "System32") + ";" + path
	}
	full := append(testhome.Env(home), "PATH="+path, "TMP="+temp, "TEMP="+temp, "TMPDIR="+temp,
		"ONECLI_UPDATE=off", "ONECLI_SKILL=off", "ONECLI_BROWSER=off", "NO_COLOR=1")
	for _, name := range []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "ProgramData", "ProgramFiles"} {
		if v := os.Getenv(name); v != "" {
			full = append(full, name+"="+v)
		}
	}
	return &machine{t: t, onecli: onecli, dir: work, env: append(full, env...)}
}

// run runs a command line there, and returns its exit code and what it
// wrote to each stream.
func (m *machine) run(argv ...string) (code int, stdout, stderr string) {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(m.t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = m.dir, m.env
	// A process left behind that holds the output does not hang the test.
	cmd.WaitDelay = 10 * time.Second
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if ctx.Err() != nil {
		m.t.Fatalf("%q did not end\nstdout: %s\nstderr: %s", argv, &out, &errOut)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), out.String(), errOut.String()
	}
	if err != nil {
		m.t.Fatalf("%q: %v", argv, err)
	}
	return 0, out.String(), errOut.String()
}

// shell is a way to start a command line: program "" starts it with none.
type shell struct{ name, program string }

// argv is what starts args in the shell. A PowerShell is given the line a
// person types, each argument but -- in single quotes, and ends with the
// command's exit code.
func (s shell) argv(args []string) []string {
	if s.program == "" {
		return args
	}
	line := "&"
	for _, a := range args {
		if a != "--" {
			a = "'" + strings.ReplaceAll(a, "'", "''") + "'"
		}
		line += " " + a
	}
	return []string{s.program, "-NoProfile", "-NonInteractive", "-Command", line + "; exit $LASTEXITCODE"}
}

// shells are the ways to start onecli on this system.
func shells() []shell {
	if onWindows {
		return []shell{{"no shell", ""}, {"PowerShell 5.1", "powershell.exe"}, {"PowerShell 7", "pwsh.exe"}}
	}
	return []shell{{"no shell", ""}}
}

// need skips a test that lacks a program on a person's computer. In CI
// that is a failure: a skip there would look like a pass.
func need(t *testing.T, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("no %s here", program)
		}
		t.Skipf("no %s here", program)
	}
}

// onecli exec -- curl reaches the gateway, trusts it and nobody else, and
// ends with curl's exit code: with a session's token and with a sign-in,
// from each shell.
func TestExecCurl(t *testing.T) {
	need(t, "go")
	need(t, curlName())
	onecli := buildOnecli(t)
	for _, way := range []struct{ name, credential string }{
		{"session token", "ONECLI_AGENT_TOKEN=" + fakeToken},
		{"sign-in", "ONECLI_API_KEY=" + fakeKey},
	} {
		for _, home := range []string{"dana", hardHome} {
			if home == hardHome && !onWindows && way.name == "session token" {
				continue // agent.env's folder takes only plain letters there
			}
			for _, sh := range shells() {
				t.Run(way.name+"/"+home+"/"+sh.name, func(t *testing.T) {
					if sh.program != "" {
						need(t, sh.program)
					}
					execCurl(t, onecli, home, way.credential, sh)
				})
			}
		}
	}
}

func execCurl(t *testing.T, onecli, home, credential string, sh shell) {
	g := newGateway(t)
	server := newAPI(t, g)
	m := newMachine(t, onecli, home, "ONECLI_API_HOST="+server.url, credential)
	curl := func(args ...string) (int, string, string) {
		t.Helper()
		full := append([]string{onecli, "exec", "--", curlName(), "-s", "-S", "-i", "--max-time", "30"}, args...)
		code, stdout, stderr := m.run(sh.argv(full)...)
		if strings.Contains(stdout+stderr, fakeToken) || strings.Contains(stdout+stderr, fakeKey) {
			t.Error("a credential was printed")
		}
		return code, stdout, stderr
	}

	// The call reaches the gateway, with each argument whole.
	code, stdout, stderr := curl("-H", "X-Note: two words here", "--data", "a body with spaces", "https://"+knownHost+"/v1/items")
	if code != 0 {
		t.Fatalf("exit %d, want 0\nstdout: %s\nstderr: %s", code, stdout, stderr)
	}
	for _, want := range []string{"HTTP/1.1 200 OK", "X-Stand-In: gateway", "answered by the stand-in"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("curl's output lacks %q:\n%s", want, stdout)
		}
	}
	calls := g.seen()
	if len(calls) != 1 {
		t.Fatalf("%d calls reached the gateway, want 1", len(calls))
	}
	if c := calls[0]; c.Host != knownHost || c.Path != "/v1/items" || c.Header.Get("X-Note") != "two words here" || c.Body != "a body with spaces" {
		t.Errorf("the gateway got %s%s, X-Note %q, body %q", c.Host, c.Path, c.Header.Get("X-Note"), c.Body)
	}

	// curl's failure is onecli's exit code.
	if code, stdout, stderr = curl("-f", "https://"+knownHost+"/missing"); code != curlHTTPError {
		t.Errorf("a 404 with -f: exit %d, want curl's %d\nstdout: %s\nstderr: %s", code, curlHTTPError, stdout, stderr)
	}

	// A server signed by a CA nothing trusts is refused before the call is
	// sent.
	if code, stdout, stderr = curl("https://" + strangerHost + "/"); code != curlUntrusted {
		t.Errorf("an unknown CA: exit %d, want curl's %d\nstdout: %s\nstderr: %s", code, curlUntrusted, stdout, stderr)
	}
	for _, c := range g.seen() {
		if c.Host == strangerHost {
			t.Error("the call was sent to a server with an unknown CA")
		}
	}

	// A sign-in starts one session for all of them, which says what it runs
	// on. A session's token starts none.
	started := server.sessions()
	if !strings.HasSuffix(credential, fakeKey) {
		if len(started) != 0 {
			t.Errorf("sessions started with a session's token: %+v", started)
		}
		return
	}
	if len(started) != 1 {
		t.Fatalf("%d sessions started, want 1", len(started))
	}
	if want, known := map[string]string{"darwin": "macos", "windows": "windows"}[runtime.GOOS]; known && started[0].Runtime != want {
		t.Errorf("the session runs on %q, want %q", started[0].Runtime, want)
	}
}

// Characters a Windows command line treats in a special way reach the
// command as they were given.
func TestExecKeepsOddArguments(t *testing.T) {
	need(t, "go")
	need(t, curlName())
	g := newGateway(t)
	m := newMachine(t, buildOnecli(t), "dana", "ONECLI_API_HOST="+newAPI(t, g).url, "ONECLI_API_KEY="+fakeKey)
	for _, odd := range []string{`say "hi"`, `ends with \`, `a \"b\" c\\`, `%PATH% & | ^ ! < >`, `it's $HOME`} {
		before := len(g.seen())
		code, stdout, stderr := m.run(m.onecli, "exec", "--", curlName(), "-s", "-S", "--max-time", "30",
			"--data-raw", odd, "https://"+knownHost+"/")
		calls := g.seen()
		if code != 0 || len(calls) != before+1 {
			t.Fatalf("%q: exit %d, %d calls\nstdout: %s\nstderr: %s", odd, code, len(calls)-before, stdout, stderr)
		}
		if got := calls[before].Body; got != odd {
			t.Errorf("the command got %q, want %q", got, odd)
		}
	}
}
