package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
)

// An agent's calls go to the api that started its session, even from a
// shell that never read agent.env: its token is read from the file,
// so its api is too.
func TestSessionAPIHostPrefersTheEnvThenAgentEnv(t *testing.T) {
	_, dir := sessionHome(t)
	if got := NewFactory("test").sessionAPIHost(); got != "https://api.onecli.sh" {
		t.Fatalf("no agent.env: %q, want the default", got)
	}

	_, err := sessionenv.Write(dir, sessionenv.Settings{
		SessionID: "ses_1", VaultID: "vlt_1", Token: testToken, APIHost: "http://10.0.0.5:10254",
		Scheme: "http", Address: "gw.example.com:10255", CAFile: filepath.Join(dir, sessionenv.CAFileName),
		BundleFile: filepath.Join(dir, sessionenv.CABundleFileName),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := NewFactory("test").sessionAPIHost(); got != "http://10.0.0.5:10254" {
		t.Fatalf("agent.env names its api: got %q", got)
	}

	// The file's api goes with the file's token only. Another token, set
	// by hand in this shell, is not that session's: it goes to the api the
	// config names, never to the server of a leftover agent.env.
	t.Setenv(sessionenv.TokenVar, testRunToken)
	if got := NewFactory("test").sessionAPIHost(); got != "https://api.onecli.sh" {
		t.Fatalf("a token that is not the file's: got %q, want the config's api", got)
	}
	// The same token, as in a shell that read the file.
	t.Setenv(sessionenv.TokenVar, testToken)
	if got := NewFactory("test").sessionAPIHost(); got != "http://10.0.0.5:10254" {
		t.Fatalf("the file's token in the shell: got %q", got)
	}
	t.Setenv(sessionenv.TokenVar, "")

	t.Setenv("ONECLI_API_HOST", "http://override.example:1")
	if got := NewFactory("test").sessionAPIHost(); got != "http://override.example:1" {
		t.Fatalf("ONECLI_API_HOST wins: got %q", got)
	}

	// A planted value that is not a plain URL is ignored.
	t.Setenv("ONECLI_API_HOST", "")
	envPath := filepath.Join(dir, sessionenv.FileName)
	data, _ := os.ReadFile(envPath)
	bad := strings.Replace(string(data), "http://10.0.0.5:10254", "http://evil.example/$(id)", 1)
	if err := os.WriteFile(envPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := NewFactory("test").sessionAPIHost(); got != "https://api.onecli.sh" {
		t.Fatalf("an unsafe agent.env host must be ignored: got %q", got)
	}
}

// An agent's own commands need the session's token and nothing else: no
// sign-in, no key in the environment, no stored key. Each call carries
// the token.
func TestTheAgentsOwnCommandsNeedOnlyTheToken(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"services", []string{"services"}},
		{"check", []string{"check", "GET", "https://api.github.com/user"}},
		{"request", []string{"request", "svc_2", "--no-wait"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionHome(t) // an empty home, and ONECLI_API_KEY unset
			t.Setenv(sessionenv.TokenVar, testToken)
			h := newHarness(t)
			if tc.name == "request" {
				requestFlow(h, nil, "pending")
			}
			if in := h.factory().SignIn(); !in.Empty() {
				t.Fatalf("the test has a sign-in: %v", in)
			}
			h.ok(tc.args...)
			calls := h.api.allCalls()
			if len(calls) == 0 {
				t.Fatal("no call was made")
			}
			for _, c := range calls {
				if c.Auth != "Bearer "+testToken {
					t.Errorf("%s %s carried %q, want the session's token", c.Method, c.Path, c.Auth)
				}
			}
		})
	}
}
