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

// codexLoginIn is the ChatGPT login an auth.json holds, empty when it
// holds none or cannot be read.
func codexLoginIn(data []byte) codexLogin {
	var file codexAuthFile
	if json.Unmarshal(data, &file) != nil {
		return codexLogin{}
	}
	return file.Tokens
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

// codexAuthStub is the auth.json the API gives for the vault, which can
// name its account and plan. It is the built-in one with no client, when
// the call fails, and when an API older than this command names the
// placeholder as the account.
func codexAuthStub(ctx context.Context, client *api.Client) ([]byte, error) {
	if client != nil {
		stub, err := client.GetCredentialStub(ctx, "codex")
		if err == nil && stub.Content != "" && codexLoginIn([]byte(stub.Content)).AccountID != gatewayManagedToken {
			return []byte(stub.Content), nil
		}
	}
	return builtInCodexAuth()
}

// ensureCodexAuthStub makes sure ~/.codex/auth.json holds a login Codex can
// start with. A login of the person's own is left as it is. A placeholder
// login from an earlier run is replaced when it is not the one this run
// would write: older versions named an account Codex now refuses, and the
// vault's account can change. A failure is a warning: the run goes on.
func ensureCodexAuthStub(ctx context.Context, out *output.Printer, client *api.Client) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	path := filepath.Join(home, ".codex", "auth.json")
	held, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	exists := err == nil
	if exists && codexLoginIn(held).AccessToken != gatewayManagedToken {
		return
	}

	content, err := codexAuthStub(ctx, client)
	if err == nil && exists && codexLoginIn(content) == codexLoginIn(held) {
		return
	}
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o750)
	}
	if err == nil {
		err = writePrivateInPlace(path, content)
	}
	if err != nil {
		out.Stderr(fmt.Sprintf("onecli: warning: could not write codex auth stub: %v", err))
		return
	}
	done := "created"
	if exists {
		done = "updated"
	}
	out.Stderr(fmt.Sprintf("onecli: %s ~/.codex/auth.json stub for gateway auth.", done))
}
