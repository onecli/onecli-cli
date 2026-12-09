package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/onecli/onecli-cli/v3/internal/sessionstore"
)

// Any process of the same user can read another's environment and
// arguments, from inside the sandbox too. So a helper gets what the agent
// must not hold (a session's token, the forwarder's password, the
// person's key) on its standard input, and none of it is in its
// environment or its arguments, whatever this process's own environment
// holds.
func TestAHelperGetsNoSecretInItsEnvironmentOrArguments(t *testing.T) {
	const password, secret = "PASSWORDofTheRun", "SECREThandle"
	environ := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/home/someone",
		config.APIKeyVar + "=" + testKey,
		sessionenv.TokenVar + "=" + testToken,
		"HTTPS_PROXY=http://x:" + testToken + "@gw.example.com:10255",
		"https_proxy=http://x:" + testRunToken + "@gw.example.com:10255",
		"SOMETHING=else",
	}
	cases := map[string]struct {
		flag     string
		settings forwarderSettings
	}{
		"the session forwarder": {sessionForwarderFlag, forwarderSettings{Password: password, Key: testKey,
			Session: &forwarderSession{Secret: secret, API: "http://127.0.0.1:1", Session: sessionstore.Session{Token: testRunToken}}}},
		"the enforce forwarder": {enforceForwarderFlag, forwarderSettings{
			ProxyURL: "http://x:" + testRunToken + "@gw.example.com:10255", RunHandle: "http://127.0.0.1:1/" + secret}},
		"the enforce forwarder over a session's forwarder": {enforceForwarderFlag, forwarderSettings{
			ProxyURL: "http://onecli:" + password + "@127.0.0.1:2", RunHandle: "http://127.0.0.1:1/" + secret}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cmd, data, err := forwarderCommand("/bin/onecli", tc.flag, tc.settings, environ)
			if err != nil {
				t.Fatal(err)
			}
			for _, kv := range slices.Concat(cmd.Env, cmd.Args) {
				for _, bad := range []string{testKey, testToken, testRunToken, password, "oc_agent_", "oc_key_"} {
					if strings.Contains(kv, bad) {
						t.Errorf("the helper's environment or arguments hold %q: %s", bad, kv)
					}
				}
			}
			// What holds no secret is passed on as it is.
			for _, keep := range []string{"PATH=/usr/bin:/bin", "HOME=/home/someone", "SOMETHING=else"} {
				if !slices.Contains(cmd.Env, keep) {
					t.Errorf("the helper lost %s", keep)
				}
			}
			if len(cmd.Args) != 4 || cmd.Args[1] != tc.flag || cmd.Args[2] != "--parent-pid" {
				t.Errorf("arguments = %v", cmd.Args)
			}
			// The settings arrive whole on standard input.
			got, err := readForwarderSettings(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if got.Password != tc.settings.Password || got.Key != tc.settings.Key || got.ProxyURL != tc.settings.ProxyURL ||
				got.RunHandle != tc.settings.RunHandle || (got.Session == nil) != (tc.settings.Session == nil) {
				t.Errorf("settings read back = %+v", got)
			}
			if got.Session != nil && got.Session.Session.Token != testRunToken {
				t.Errorf("the session read back = %+v", got.Session)
			}
		})
	}
}

// A helper started with nothing on standard input, or with something
// that is not its settings, serves nothing.
func TestAHelperWithoutItsSettingsIsRefused(t *testing.T) {
	if _, err := readForwarderSettings(strings.NewReader("")); err == nil {
		t.Error("empty settings were read")
	}
	if _, err := readForwarderSettings(strings.NewReader("ONECLI_FORWARDER_PASSWORD=pw")); err == nil {
		t.Error("settings that are not JSON were read")
	}
	if _, _, _, err := sessionForwarder(newHarness(t).factory(), forwarderSettings{Password: "pw"}); err == nil {
		t.Error("a session forwarder with no session was started")
	}
}
