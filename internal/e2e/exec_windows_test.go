package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A command Windows cannot start is refused before a session starts for it,
// and a dry run says the same.
func TestExecRefusesBeforeASessionStarts(t *testing.T) {
	need(t, "go")
	server := newAPI(t, newGateway(t))
	m := newMachine(t, buildOnecli(t), "dana", "ONECLI_API_HOST="+server.url, "ONECLI_API_KEY="+fakeKey)
	tool := filepath.Join(m.dir, "tool")
	for end, text := range map[string]string{".ps1": "exit 0", ".cmd": "@exit /b 0\r\n"} {
		if err := os.WriteFile(tool+end, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, command := range [][]string{{tool + ".ps1"}, {tool + ".cmd", "two\nlines"}} {
		for _, way := range [][]string{{"exec", "--dry-run", "--"}, {"exec", "--"}} {
			code, _, stderr := m.run(append(append([]string{m.onecli}, way...), command...)...)
			if code == 0 || !strings.Contains(stderr, "VALIDATION_ERROR") {
				t.Errorf("%q %q: exit %d, want a refusal\n%s", way, command, code, stderr)
			}
		}
	}
	if started := server.sessions(); len(started) != 0 {
		t.Errorf("sessions started for refused commands: %+v", started)
	}
	if code, stdout, stderr := m.run(m.onecli, "exec", "--", tool+".cmd", "one line"); code != 0 || len(server.sessions()) != 1 {
		t.Errorf("exit %d, %d sessions, want 0 and 1\nstdout: %s\nstderr: %s", code, len(server.sessions()), stdout, stderr)
	}
}

// git with Windows' own TLS reaches the gateway and trusts it, also when
// this exec runs inside one whose command does not trust it (--no-ca).
func TestExecGitWithWindowsTLS(t *testing.T) {
	need(t, "go")
	need(t, "git")
	onecli := buildOnecli(t)
	for name, before := range map[string][]string{"alone": nil, "inside --no-ca": {onecli, "exec", "--no-ca", "--"}} {
		t.Run(name, func(t *testing.T) {
			g := newGateway(t)
			m := newMachine(t, onecli, "dana", "ONECLI_API_HOST="+newAPI(t, g).url, "ONECLI_AGENT_TOKEN="+fakeToken, "GIT_TERMINAL_PROMPT=0")
			git := func(host string) string {
				t.Helper()
				// The stand-in is no git server, so git fails whatever happens.
				_, _, stderr := m.run(append(before, onecli, "exec", "--", "git",
					"-c", "http.sslBackend=schannel", "-c", "credential.helper=", "ls-remote", "https://"+host+"/x.git")...)
				return stderr
			}
			if stderr := git(knownHost); len(g.seen()) != 1 {
				t.Errorf("%d calls reached the gateway, want 1\n%s", len(g.seen()), stderr)
			}
			git(strangerHost)
			for _, c := range g.seen() {
				if c.Host == strangerHost {
					t.Error("git sent its call to a server with an unknown CA")
				}
			}
		})
	}
}
