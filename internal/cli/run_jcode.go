package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/onecli/onecli-cli/v3/internal/output"
)

// jcodeAuthFile is the part of jcode's auth.json that holds its Anthropic
// logins (field names as jcode reads them).
type jcodeAuthFile struct {
	AnthropicAccounts      []jcodeAnthropicAccount `json:"anthropic_accounts"`
	ActiveAnthropicAccount string                  `json:"active_anthropic_account"`
}

type jcodeAnthropicAccount struct {
	Label   string `json:"label"`
	Access  string `json:"access"`
	Refresh string `json:"refresh"` // required by jcode, even when empty
	Expires int64  `json:"expires"` // Unix milliseconds
}

// jcodeAuthStub is a single placeholder Anthropic OAuth login, so jcode
// starts with no login of its own. It expires in 2100 and has no refresh
// token, so jcode never refreshes it and never calls Anthropic's token
// endpoint; the gateway puts the vault's credential on every call.
func jcodeAuthStub() ([]byte, error) {
	const label = "onecli"
	return json.Marshal(jcodeAuthFile{
		AnthropicAccounts: []jcodeAnthropicAccount{{
			Label:   label,
			Access:  "sk-ant-oat01-" + gatewayManagedToken,
			Expires: 4102444800000, // 2100-01-01T00:00:00Z
		}},
		ActiveAnthropicAccount: label,
	})
}

// maybeCreateJcodeAuthStub writes jcode's auth.json with the placeholder
// login when there is none: in $JCODE_HOME when the agent's env sets it
// (jcode uses it as its whole directory), else in ~/.jcode. A file that is
// there is left as it is: the gateway replaces its tokens on the wire.
// A failure is a warning: the run goes on.
func maybeCreateJcodeAuthStub(out *output.Printer, env []string) {
	dir, shown := envLookup(env, "JCODE_HOME"), "$JCODE_HOME/auth.json"
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dir, shown = filepath.Join(home, ".jcode"), "~/.jcode/auth.json"
	}
	content, err := jcodeAuthStub()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err == nil {
		err = writeNewFile(filepath.Join(dir, "auth.json"), content)
	}
	if errors.Is(err, fs.ErrExist) {
		return
	}
	if err != nil {
		out.Stderr(fmt.Sprintf("onecli: warning: could not write jcode auth stub: %v", err))
		return
	}
	out.Stderr(fmt.Sprintf("onecli: created %s stub for gateway auth.", shown))
}

// writeNewFile creates path with mode 0600, and fails with fs.ErrExist
// when something is already there: it never overwrites. A file it could
// not finish is removed, so a later run writes it whole instead of
// finding a broken one in its place.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
