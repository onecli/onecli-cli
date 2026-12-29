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
	Plan    string `json:"subscription_type"`
}

// jcodeStandInToken is the token of jcode's placeholder login. jcode takes
// a login for an OAuth one by the start of its token.
const jcodeStandInToken = "sk-ant-oat01-" + gatewayManagedToken

// jcodeAuthStub is a single placeholder Anthropic OAuth login, so jcode
// starts with no login of its own. It expires in 2100 and has no refresh
// token, so jcode never refreshes it and never calls Anthropic's token
// endpoint; the gateway puts the vault's credential on every call. It names
// the plan jcode puts first. With none, jcode ranks it level with GitHub
// Copilot, takes the GH_TOKEN placeholder for a Copilot login, starts with
// that one and stops when GitHub refuses it.
func jcodeAuthStub() ([]byte, error) {
	const label = "onecli"
	return json.Marshal(jcodeAuthFile{
		AnthropicAccounts: []jcodeAnthropicAccount{{
			Label:   label,
			Access:  jcodeStandInToken,
			Expires: 4102444800000, // 2100-01-01T00:00:00Z
			Plan:    "max",
		}},
		ActiveAnthropicAccount: label,
	})
}

// maybeCreateJcodeAuthStub writes jcode's auth.json with the placeholder
// login when jcode has no login (see jcodeHasLogin), in the folder jcode
// reads with env. A failure is a warning: the run goes on.
func maybeCreateJcodeAuthStub(out *output.Printer, env []string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	getenv := func(name string) string { return envLookup(env, name) }
	dir := jcodeDir(home, getenv)
	path := filepath.Join(dir, "auth.json")
	if jcodeHasLogin(path, getenv) {
		return
	}
	err = os.MkdirAll(dir, 0o700)
	created := false
	if err == nil {
		created, err = createJcodeAuthStub(dir)
	}
	if err != nil {
		out.Stderr(fmt.Sprintf("onecli: warning: could not write jcode auth stub: %v", err))
		return
	}
	if created {
		out.Stderr(fmt.Sprintf("onecli: created %s stub for gateway auth.", path))
	}
}

// createJcodeAuthStub writes the placeholder login as auth.json in dir,
// jcode's folder, and reports whether it wrote it. A file that is there is
// left as it is, but one that holds only the placeholder of an older
// version, which names no plan: that one is replaced.
func createJcodeAuthStub(dir string) (bool, error) {
	content, err := jcodeAuthStub()
	if err != nil {
		return false, err
	}
	path := filepath.Join(dir, "auth.json")
	if err := writeNewFile(path, content); !errors.Is(err, fs.ErrExist) {
		return err == nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	rest, found, err := jcodeWithoutStandIn(data)
	if err != nil || !found || rest != nil {
		return false, err
	}
	var held jcodeAuthFile
	if err := json.Unmarshal(data, &held); err != nil || held.AnthropicAccounts[0].Plan != "" {
		return false, err
	}
	return true, replaceLogin(path, content)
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
