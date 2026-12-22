package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
)

// codexAuthFile is Codex's auth.json with a ChatGPT login in it (field
// names as Codex reads them).
type codexAuthFile struct {
	AuthMode    string     `json:"auth_mode"`
	OpenAIKey   *string    `json:"OPENAI_API_KEY"`
	Tokens      codexLogin `json:"tokens"`
	LastRefresh string     `json:"last_refresh"`
}

type codexLogin struct {
	IDToken      string `json:"id_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	AccountID    string `json:"account_id,omitempty"`
}

// codexAuthIn reads an auth.json. One that cannot be read is empty.
func codexAuthIn(data []byte) codexAuthFile {
	var file codexAuthFile
	if json.Unmarshal(data, &file) != nil {
		return codexAuthFile{}
	}
	return file
}

// codexIDClaims are the claims of the placeholder login's id token. Codex
// decodes them and never checks the signature.
const codexIDClaims = `{"sub":"onecli-managed","email":"onecli@onecli.sh","exp":4102444800,"iat":1735689600,` +
	`"https://api.openai.com/auth":{"chatgpt_user_id":"onecli-managed"}}`

// builtInCodexAuth is an auth.json with a placeholder ChatGPT login: the
// gateway puts the real one on every call. It names no account and no
// plan, because this command knows neither. Codex 0.156 and later refuses
// every turn on an account the real login does not have, and skips that
// check when there is none. last_refresh is now, so Codex does not try to
// refresh the placeholder.
func builtInCodexAuth() ([]byte, error) {
	enc := base64.RawURLEncoding.EncodeToString
	return json.MarshalIndent(codexAuthFile{
		AuthMode: "chatgpt",
		Tokens: codexLogin{
			IDToken: enc([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." +
				enc([]byte(codexIDClaims)) + "." +
				enc([]byte(gatewayManagedToken+"-signature")),
			AccessToken:  gatewayManagedToken,
			RefreshToken: gatewayManagedToken,
		},
		LastRefresh: time.Now().UTC().Format(time.RFC3339),
	}, "", "  ")
}

// newCodexAuth is the auth.json for a home that has none: builtIn, or the
// API's when it says the vault holds only API keys. A ChatGPT login the API
// gives is not used: it can name the account of another vault than the
// run's, and Codex refuses that.
func newCodexAuth(ctx context.Context, client *api.Client, builtIn []byte) []byte {
	if client != nil {
		stub, err := client.GetCredentialStub(ctx, "codex")
		if err == nil && codexAuthIn([]byte(stub.Content)).AuthMode == "apikey" {
			return []byte(stub.Content)
		}
	}
	return builtIn
}

// ensureCodexAuthStub makes sure ~/.codex/auth.json holds a login Codex can
// start with, and says when it wrote one. A failure is a warning: the run
// goes on.
func ensureCodexAuthStub(ctx context.Context, out *output.Printer, client *api.Client) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	done, err := writeCodexAuth(ctx, client, filepath.Join(home, ".codex", "auth.json"))
	if err != nil {
		out.Stderr(fmt.Sprintf("onecli: warning: could not write codex auth stub: %v", err))
		return
	}
	if done != "" {
		out.Stderr(fmt.Sprintf("onecli: %s ~/.codex/auth.json stub for gateway auth.", done))
	}
}

// writeCodexAuth creates the auth.json at path when there is none, and
// replaces a placeholder login that is not the built-in one: older versions
// named an account in it that Codex now refuses. A login of the person's own
// is left as it is, also one they make while the API is asked: a new file
// never lands on another, and a replacement asks nothing and follows its
// read at once. It returns what it did, or "" when it wrote nothing.
func writeCodexAuth(ctx context.Context, client *api.Client, path string) (string, error) {
	builtIn, err := builtInCodexAuth()
	if err != nil {
		return "", err
	}
	held, err := os.ReadFile(path)
	if err == nil {
		login := codexAuthIn(held).Tokens
		if login.AccessToken != gatewayManagedToken || login == codexAuthIn(builtIn).Tokens {
			return "", nil
		}
		return "updated", writePrivateInPlace(path, builtIn)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}

	content := newCodexAuth(ctx, client, builtIn)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return "", err
	}
	err = writeNewFile(path, content)
	if errors.Is(err, fs.ErrExist) {
		return "", nil
	}
	return "created", err
}
