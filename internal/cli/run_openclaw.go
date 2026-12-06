package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
)

// openClawPreflightTimeout bounds the whole check. It runs before every
// OpenClaw start, so a slow API must never hold the agent up.
const openClawPreflightTimeout = 4 * time.Second

// openClawProviderCalls maps the provider part of an OpenClaw model id
// ("anthropic/claude-…") to the call its model requests make. Only providers
// with one fixed public host are listed: for any other (a local model, a
// custom base URL, a cloud that signs requests) nothing is checked.
var openClawProviderCalls = map[string]string{
	"anthropic":  "https://api.anthropic.com/v1/messages",
	"openai":     "https://api.openai.com/v1/responses",
	"openrouter": "https://openrouter.ai/api/v1/chat/completions",
	"google":     "https://generativelanguage.googleapis.com/v1beta/models",
	"xai":        "https://api.x.ai/v1/chat/completions",
	"groq":       "https://api.groq.com/openai/v1/chat/completions",
	"mistral":    "https://api.mistral.ai/v1/chat/completions",
	"deepseek":   "https://api.deepseek.com/chat/completions",
}

// openClawSetupCommands are the OpenClaw subcommands that configure it or only
// print. They make no model call, so there is nothing to check.
var openClawSetupCommands = map[string]bool{
	"models": true, "config": true, "configure": true, "onboard": true,
	"doctor": true, "docs": true, "completion": true, "help": true,
}

// openClawChecker is the part of the agent API the preflight needs.
type openClawChecker interface {
	CheckCall(ctx context.Context, credential, method, rawURL string) (agentapi.Check, error)
	Me(ctx context.Context, credential string) (agentapi.Self, error)
	AppOrigin(ctx context.Context) (string, error)
}

// maybeWarnOpenClawNoKey runs before `onecli run -- openclaw …` starts
// OpenClaw. When the vault holds no key for the provider of OpenClaw's model,
// the gateway refuses every model call, and OpenClaw reports only "Couldn't
// sign in to the AI service … run `openclaw configure`" — advice that puts
// the key in OpenClaw, which is what OneCLI exists to prevent. This says what
// is actually missing, and where to add it.
//
// It only warns. It never blocks the start, never writes OpenClaw's config,
// and says nothing when it cannot tell (no model set, an unlisted provider,
// an API error).
func maybeWarnOpenClawNoKey(ctx context.Context, out *output.Printer, api openClawChecker, credential string, args []string, getenv func(string) string, home string) {
	if credential == "" {
		return
	}
	model := output.Clean(openClawModel(args, getenv, home))
	if model == "" {
		return
	}
	callURL, host, ok := openClawProviderCall(model)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, openClawPreflightTimeout)
	defer cancel()
	res, err := api.CheckCall(ctx, credential, "POST", callURL)
	if err != nil || res.Decision != "no_item" {
		return
	}
	out.Stderr(openClawNoKeyMessage(model, host, openClawVaultLink(ctx, api, credential)))
}

// openClawNoKeyMessage is the warning. vault is "" when the vault could not
// be read; its URL is "" when the dashboard's address is not known.
func openClawNoKeyMessage(model, host string, vault openClawVault) string {
	where := "this agent's vault"
	if vault.Name != "" {
		where = fmt.Sprintf("the vault %q", vault.Name)
	}
	msg := fmt.Sprintf("onecli: %s has no key for %s, which OpenClaw's model %s calls. "+
		"Every model call will be refused, and OpenClaw will say \"Couldn't sign in to the AI service\".",
		where, host, model)
	if vault.URL != "" {
		msg += " Add the key to the vault: " + vault.URL
	} else {
		msg += " Add the key to the vault on your OneCLI dashboard."
	}
	return msg + " Do not run 'openclaw configure': that puts the key in OpenClaw."
}

// openClawVault names the agent's vault and where a person opens it.
type openClawVault struct {
	Name string
	URL  string
}

// openClawVaultLink reads the agent's vault and builds the link a person
// opens to add a key: /w/<vault>, the same page `onecli request` links to.
func openClawVaultLink(ctx context.Context, api openClawChecker, credential string) openClawVault {
	self, err := api.Me(ctx, credential)
	if err != nil || validate.ResourceID(self.Vault.ID) != nil {
		return openClawVault{}
	}
	v := openClawVault{Name: output.Clean(self.Vault.Name)}
	if origin, err := api.AppOrigin(ctx); err == nil {
		v.URL = origin + "/w/" + url.PathEscape(self.Vault.ID)
	}
	return v
}

// openClawProviderCall returns the model call a model id's provider makes,
// and its host. ok is false for a provider that is not listed.
func openClawProviderCall(model string) (callURL, host string, ok bool) {
	provider, _, found := strings.Cut(model, "/")
	if !found {
		return "", "", false
	}
	callURL, ok = openClawProviderCalls[strings.ToLower(strings.TrimSpace(provider))]
	if !ok {
		return "", "", false
	}
	u, err := url.Parse(callURL)
	if err != nil {
		return "", "", false
	}
	return callURL, u.Host, true
}

// openClawModel returns the model this OpenClaw run will use: --model on the
// command line, else the default in OpenClaw's config. "" means it cannot be
// told, or that the command makes no model call.
func openClawModel(args []string, getenv func(string) string, home string) string {
	flagModel := ""
	for i, a := range args {
		switch {
		case a == "--profile", strings.HasPrefix(a, "--profile="), a == "--dev", a == "--container", strings.HasPrefix(a, "--container="):
			// Another profile or a container: its config is not the one read here.
			return ""
		case a == "-h", a == "--help", a == "-V", a == "--version":
			return ""
		case a == "--model" && i+1 < len(args):
			flagModel = args[i+1]
		case strings.HasPrefix(a, "--model="):
			flagModel = strings.TrimPrefix(a, "--model=")
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if openClawSetupCommands[a] {
			return ""
		}
		break
	}
	if flagModel != "" {
		return strings.TrimSpace(flagModel)
	}

	path := getenv("OPENCLAW_CONFIG_PATH")
	if path == "" {
		dir := getenv("OPENCLAW_STATE_DIR")
		if dir == "" {
			if home == "" {
				return ""
			}
			dir = filepath.Join(home, ".openclaw")
		}
		path = filepath.Join(dir, "openclaw.json")
	}
	data, err := os.ReadFile(path) //nolint:gosec // the person's own OpenClaw config
	if err != nil {
		return ""
	}
	var cfg struct {
		Agents struct {
			Defaults struct {
				Model json.RawMessage `json:"model"`
			} `json:"defaults"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		// OpenClaw accepts JSON5; a file this cannot read is not judged.
		return ""
	}
	return openClawConfigModel(cfg.Agents.Defaults.Model)
}

// openClawConfigModel reads agents.defaults.model: either a string, or an
// object with "primary".
func openClawConfigModel(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Primary string `json:"primary"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return strings.TrimSpace(obj.Primary)
	}
	return ""
}
