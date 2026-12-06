package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/output"
)

// openClawModelHint is printed when OpenClaw is started with no default
// model. A fresh OpenClaw (a new sandbox, a CI machine) has none: it never
// asks the gateway which models the vault's keys can use, so the turn ends
// with "No model is configured" and nothing says the gateway is fine.
// OpenClaw runs on many providers, so the hint names none.
const openClawModelHint = "onecli: OpenClaw has no default model, so it will stop with \"No model is configured\". " +
	"Set one once: openclaw models set <provider>/<model> (for example anthropic/…, openai/…, openrouter/…). " +
	"Use a provider this vault holds a key for: onecli items"

// openClawSetupCommands are the OpenClaw subcommands that configure it or only
// print: a missing model is expected there, or is what the person is fixing.
var openClawSetupCommands = map[string]bool{
	"models": true, "config": true, "configure": true, "onboard": true,
	"doctor": true, "docs": true, "completion": true, "help": true,
}

// maybeHintOpenClawModel warns when `onecli run -- openclaw …` is about to
// start an OpenClaw that has no default model. It never writes OpenClaw's
// config: which model to use is the person's choice.
func maybeHintOpenClawModel(out *output.Printer, args []string, getenv func(string) string, home string) {
	if !openClawNeedsModelHint(args, getenv, home) {
		return
	}
	out.Stderr(openClawModelHint)
}

func openClawNeedsModelHint(args []string, getenv func(string) string, home string) bool {
	for _, a := range args {
		switch {
		case a == "--profile", strings.HasPrefix(a, "--profile="), a == "--dev", a == "--container", strings.HasPrefix(a, "--container="):
			// Another profile or a container: its config is not the one read here.
			return false
		case a == "-h", a == "--help", a == "-V", a == "--version":
			return false
		case a == "--model", strings.HasPrefix(a, "--model="):
			// The run names its own model.
			return false
		}
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		if openClawSetupCommands[a] {
			return false
		}
		break
	}

	path := getenv("OPENCLAW_CONFIG_PATH")
	if path == "" {
		dir := getenv("OPENCLAW_STATE_DIR")
		if dir == "" {
			if home == "" {
				return false
			}
			dir = filepath.Join(home, ".openclaw")
		}
		path = filepath.Join(dir, "openclaw.json")
	}
	data, err := os.ReadFile(path) //nolint:gosec // the person's own OpenClaw config
	if err != nil {
		// No config at all is a fresh install: no model. Any other error
		// (permissions, a folder) says nothing, so say nothing.
		return os.IsNotExist(err)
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
		return false
	}
	return !openClawModelSet(cfg.Agents.Defaults.Model)
}

// openClawModelSet reports whether agents.defaults.model names a model:
// either a string, or an object with a non-empty "primary".
func openClawModelSet(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s) != ""
	}
	var obj struct {
		Primary string `json:"primary"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return strings.TrimSpace(obj.Primary) != ""
	}
	return false
}
