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
	jcodeHome, shown := envLookup(env, "JCODE_HOME"), "$JCODE_HOME/auth.json"
	home := ""
	if jcodeHome == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return
		}
		shown = "~/.jcode/auth.json"
	}
	dir := jcodeDir(jcodeHome, home)
	err := os.MkdirAll(dir, 0o700)
	created := false
	if err == nil {
		created, err = createJcodeAuthStub(dir)
	}
	if err != nil {
		out.Stderr(fmt.Sprintf("onecli: warning: could not write jcode auth stub: %v", err))
		return
	}
	if created {
		out.Stderr(fmt.Sprintf("onecli: created %s stub for gateway auth.", shown))
	}
}

// createJcodeAuthStub writes the placeholder login as auth.json in dir,
// jcode's folder, when there is none, and reports whether it wrote it. A
// file that is there is left as it is.
func createJcodeAuthStub(dir string) (bool, error) {
	content, err := jcodeAuthStub()
	if err != nil {
		return false, err
	}
	err = writeNewFile(filepath.Join(dir, "auth.json"), content)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	return err == nil, err
}

// writeNewFile publishes data at path with mode 0600, and fails with
// fs.ErrExist when something is already there: it never overwrites. The
// data is written whole to a temporary file beside path first, then linked
// into place, so path never holds a partial file: not for a second run
// starting at the same moment, and not after a run that stopped halfway.
func writeNewFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	// CreateTemp makes the file 0600.
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}
