package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/agentenv"
)

// TestSameAnswersAs3x runs each command line from before 3.4 through a 3.2 binary and
// through this CLI, against the same fake server, and wants the same JSON
// and exit code. It runs when ONECLI_V3_BIN names a 3.2 binary:
//
//	ONECLI_V3_BIN=/path/to/onecli-3.2.0 go test ./internal/cli -run SameAnswersAs3x
func TestSameAnswersAs3x(t *testing.T) {
	bin := os.Getenv("ONECLI_V3_BIN")
	if bin == "" {
		t.Skip("set ONECLI_V3_BIN to a 3.2 onecli binary")
	}
	cases := []struct {
		name  string
		args  []string
		key   string // the person's key, or ""
		agent bool   // the agent's credential is set
	}{
		{name: "vaults", args: []string{"manager", "vaults", "list"}, key: testKey},
		{name: "vaults quiet", args: []string{"manager", "vaults", "list", "--quiet", "id"}, key: testKey},
		{name: "vaults fields", args: []string{"manager", "vaults", "list", "--fields", "id,name"}, key: testKey},
		{name: "vaults signed out", args: []string{"manager", "vaults", "list"}},
		{name: "agents", args: []string{"manager", "agents", "list"}, key: testKey},
		{name: "agents filtered", args: []string{"manager", "agents", "list", "--vault", "vlt_1", "--mine"}, key: testKey},
		{name: "agents bad vault", args: []string{"manager", "agents", "list", "--vault", "../x"}, key: testKey},
		{name: "agent disconnect", args: []string{"manager", "agents", "disconnect", "--id", "agt_1"}, key: testKey},
		{name: "agent disconnect empty", args: []string{"manager", "agents", "disconnect", "--id", ""}, key: testKey},
		{name: "agent disconnect missing", args: []string{"manager", "agents", "disconnect", "--id", "agt_9"}, key: testKey},
		{name: "tokens", args: []string{"manager", "tokens", "list", "--vault", "vlt_2"}, key: testKey},
		{name: "token create", args: []string{"manager", "tokens", "create", "--vault", "vlt_2", "--name", "bot"}, key: testKey},
		{name: "token create dry run", args: []string{"manager", "tokens", "create", "--vault", "vlt_2", "--dry-run"}, key: testKey},
		{name: "token create bad expiry", args: []string{"manager", "tokens", "create", "--vault", "vlt_2", "--expires-in", "2h"}, key: testKey},
		{name: "token revoke", args: []string{"manager", "tokens", "revoke", "--vault", "vlt_2", "--id", "ctk_1"}, key: testKey},
		{name: "token revoke dry run", args: []string{"manager", "tokens", "revoke", "--vault", "vlt_2", "--id", "ctk_1", "--dry-run"}, key: testKey},
		{name: "auth login", args: []string{"auth", "login", "--api-key", testKey}},
		{name: "auth login refused", args: []string{"auth", "login", "--api-key", "oc_key_wrong"}},
		{name: "auth logout", args: []string{"auth", "logout"}},
		{name: "login", args: []string{"login", "--api-key", testKey}},
		{name: "login refused", args: []string{"login", "--api-key", "oc_key_wrong"}},
		{name: "login dry run", args: []string{"login", "--api-key", testKey, "--dry-run"}},
		{name: "auth status", args: []string{"auth", "status"}, key: testKey},
		{name: "auth api-key", args: []string{"auth", "api-key"}, key: testKey},
		{name: "auth regenerate", args: []string{"auth", "regenerate-api-key"}, key: testKey},
		{name: "status", args: []string{"status"}, agent: true},
		{name: "status quiet", args: []string{"status", "--quiet", "vault_id"}, agent: true},
		{name: "status signed out", args: []string{"status"}},
		{name: "items", args: []string{"items"}, agent: true},
		{name: "items quiet", args: []string{"items", "--quiet", "id"}, agent: true},
		{name: "connect dry run", args: []string{"connect", testToken, "--dry-run"}},
		{name: "connect bad token", args: []string{"connect", "oc_key_x"}},
		{name: "disconnect dry run", args: []string{"disconnect", "--dry-run"}, agent: true},
		{name: "check", args: []string{"check", "GET", "https://api.github.com/user"}, agent: true},
		{name: "check bad url", args: []string{"check", "GET", "ftp://x"}, agent: true},
		{name: "request", args: []string{"request", "github"}, agent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := ownerHarness(t)
			h.key = tc.key
			if tc.agent {
				t.Setenv(agentenv.CredentialVar, testCred)
			}

			cmd := exec.Command(bin, tc.args...)
			cmd.Env = append(os.Environ(), "ONECLI_API_HOST="+h.api.srv.URL, "ONECLI_API_KEY="+tc.key, "NO_COLOR=1")
			var oldOut, oldErr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &oldOut, &oldErr
			oldCode := 0
			if err := cmd.Run(); err != nil {
				var ee *exec.ExitError
				if !errors.As(err, &ee) {
					t.Fatal(err)
				}
				oldCode = ee.ExitCode()
			}

			newCode := h.run(tc.args...)
			if newCode != oldCode {
				t.Errorf("exit %d, 3.2 exit %d\n3.2 stderr: %s\nstderr: %s", newCode, oldCode, oldErr.String(), h.stderr)
			}
			if !sameJSON(withoutProse(oldOut.Bytes()), withoutProse(h.stdout.Bytes())) {
				t.Errorf("stdout differs\n3.2: %s\nnow: %s", oldOut.String(), h.stdout)
			}
			if oldCode != 0 {
				if o, n := errorCode(oldErr.String()), errorCode(h.stderr.String()); o != n {
					t.Errorf("error code %q, 3.2 %q\n3.2: %s\nnow: %s", n, o, oldErr.String(), h.stderr)
				}
			}
		})
	}
}

// withoutProse drops what 3.2 and 3.4 may word differently: the hint 3.2
// added to some answers (it named the API host as if it were the
// dashboard), and the text of advice. Every other key and value must match.
func withoutProse(out []byte) []byte {
	var m map[string]any
	if json.Unmarshal(out, &m) != nil {
		return out
	}
	delete(m, "hint")
	if _, ok := m["makeKey"]; ok {
		m["makeKey"] = "(advice)"
	}
	data, _ := json.Marshal(m)
	return data
}

// sameJSON says whether two outputs hold the same JSON values, however
// they are spaced. Output that is not JSON must match byte for byte.
func sameJSON(a, b []byte) bool {
	var va, vb any
	ea, eb := json.Unmarshal(a, &va), json.Unmarshal(b, &vb)
	if ea != nil || eb != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return reflect.DeepEqual(va, vb)
}

// errorCode is the code of the JSON error on stderr: all of it in 3.2
// (indented), its last line in 3.4 (after any warning).
func errorCode(stderr string) string {
	var e struct{ Code string }
	if json.Unmarshal([]byte(stderr), &e) == nil {
		return e.Code
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	_ = json.Unmarshal([]byte(lines[len(lines)-1]), &e)
	return e.Code
}
