package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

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

// ensureCodexAuthStub gives Codex a stand-in login for a run when it has
// none of its own, in the folder Codex reads with env, and says when it
// wrote one. It is a key when the session holds OpenAI keys only. Else it
// is a ChatGPT login, also when the services could not be read. A failure
// is a warning: the run goes on.
func ensureCodexAuthStub(ctx context.Context, out *output.Printer, session sessionAccess, env []string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	path := filepath.Join(codexDir(home, func(name string) string { return envLookup(env, name) }), "auth.json")
	if codexHasLogin(path) {
		return
	}
	services, err := session.client.Services(ctx, session.token)
	if err != nil {
		out.Warn("could not read the session's services, so Codex gets a stand-in ChatGPT login: " + err.Error())
	}
	hosts, held := modelKeyHosts(services)[openAIProvider]
	wrote := false
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		wrote, err = giveCodexLogin(path, !held || slices.Contains(hosts, chatGPTHost))
	}
	if err != nil {
		out.Warn("could not write Codex's stand-in login: " + err.Error())
		return
	}
	if wrote {
		out.Stderr(fmt.Sprintf("onecli: wrote %s stub for gateway auth.", path))
	}
}
