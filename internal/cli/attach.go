package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// attachOptions are `onecli attach [agent]`: the OneCLI skill into each
// agent's skills folder, and for Claude Code the proxy settings into the
// env block of its settings.json. They apply from the agent's next start.
type attachOptions struct {
	f *Factory

	Agent  string
	DryRun bool
}

func newAttachCmd(f *Factory) *cobra.Command {
	o := &attachOptions{f: f}
	cmd := &cobra.Command{
		Use:   "attach [<agent>]",
		Short: "Add the OneCLI skill and proxy settings to an agent",
		Long: `Write the OneCLI skill into an agent's skills folder, and for Claude Code
the proxy settings into its settings.json, so the agent uses the gateway
from its next start. With no agent named, every one found in your home
folder: claude, cursor, codex, hermes, jcode, opencode, openclaw.

'onecli disconnect' undoes it.`,
		Example: `  onecli attach
  onecli attach claude
  onecli attach codex --dry-run`,
		Args:      optionalArg("agent"),
		ValidArgs: []string{"claude", "cursor", "codex", "hermes", "jcode", "opencode", "openclaw"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.Agent = args[0]
			}
			return o.run(cmd.Context())
		},
	}
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show what would be written, without writing it")
	return cmd
}

var attachView = output.Message(func(r attachResult, st output.Style) string {
	var b strings.Builder
	for _, a := range r.Attached {
		b.WriteString(st.Success("Attached "+a.Agent) + "\n")
		b.WriteString("  " + st.Dim("skill   ") + " " + a.Skill + "\n")
		if a.Settings != "" {
			b.WriteString("  " + st.Dim("settings") + " " + a.Settings + "\n")
		}
		if a.Note != "" {
			b.WriteString("  " + st.Dim(a.Note) + "\n")
		}
	}
	b.WriteString("\n" + r.Next + "\n")
	return b.String()
})

type attachedAgent struct {
	Agent    string `json:"agent"`
	Skill    string `json:"skill"`
	Settings string `json:"settings,omitempty"`
	Note     string `json:"note,omitempty"`
}

type attachResult struct {
	Attached []attachedAgent `json:"attached"`
	Next     string          `json:"next"`
}

// attachSkillName is the folder of the skill attach writes.
const attachSkillName = "onecli"

// attachSkill wraps the agent page in the front matter agents load skills by.
func attachSkill(page string) string {
	return "---\nname: onecli\ndescription: >-\n  OneCLI: call APIs through the OneCLI gateway with no key of your own.\n" +
		"  Load when an API call needs a credential, a call is refused or held,\n  or you need to know what you can use.\n---\n\n" + page
}

// attachTargets returns the agents to attach to.
func attachTargets(home, name string) ([]agentSpec, error) {
	if name != "" {
		spec, ok := agentSkillDir(name)
		if !ok {
			return nil, validationErr("unknown agent: use claude, cursor, codex, hermes, jcode, opencode or openclaw")
		}
		return []agentSpec{spec}, nil
	}
	var found []agentSpec
	for _, a := range supportedAgents {
		if st, err := os.Stat(filepath.Join(home, a.spec.baseDir)); err == nil && st.IsDir() {
			found = append(found, a.spec)
		}
	}
	if len(found) == 0 {
		return nil, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "no agent config found in your home folder", action: "name one: 'onecli attach claude'"}
	}
	return found, nil
}

func (o *attachOptions) run(ctx context.Context) error {
	f := o.f
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolving home dir: %w", err)
	}
	targets, err := attachTargets(home, o.Agent)
	if err != nil {
		return err
	}
	client := f.SessionAPI()
	s, dir, err := f.heldSettings(ctx, client)
	if err != nil {
		return err
	}
	if !o.DryRun {
		// settings.json points SSL_CERT_FILE and the like at the bundle:
		// make sure it is there (a token from the environment may
		// have no agent.env folder yet).
		pem, err := f.gatewayPEM(ctx, client, dir)
		if err != nil {
			return fmt.Errorf("could not get the gateway's certificate: %w", err)
		}
		if _, err := writeCA(dir, pem); err != nil {
			return err
		}
	}
	page, err := client.Skill(ctx)
	if err != nil {
		return fmt.Errorf("could not fetch the OneCLI skill: %w", err)
	}
	skill := attachSkill(page)

	res := attachResult{Next: "the settings apply from the agent's next start"}
	for _, spec := range targets {
		a := attachedAgent{
			Agent: spec.agentName,
			Skill: filepath.Join(home, spec.baseDir, "skills", attachSkillName, "SKILL.md"),
		}
		if spec.baseDir == ".claude" {
			a.Settings = filepath.Join(home, ".claude", "settings.json")
		} else {
			a.Note = "settings come from the shell: agent.env is read by your profile"
		}
		if !o.DryRun {
			if err := os.MkdirAll(filepath.Dir(a.Skill), 0o750); err != nil {
				return fmt.Errorf("creating %s: %w", filepath.Dir(a.Skill), err)
			}
			if err := os.WriteFile(a.Skill, []byte(skill), 0o600); err != nil {
				return fmt.Errorf("writing %s: %w", a.Skill, err)
			}
			if a.Settings != "" {
				if err := setSettingsEnv(a.Settings, s.Pairs()); err != nil {
					return fmt.Errorf("writing %s: %w", a.Settings, err)
				}
			}
		}
		res.Attached = append(res.Attached, a)
	}
	if o.DryRun {
		return f.Printer().DryRun("Would write the OneCLI skill and settings into these agents' config", res)
	}
	return f.Printer().Print(res, attachView)
}

// readSettings reads a JSON settings file, or an empty one when missing.
func readSettings(path string) (map[string]any, error) {
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return settings, nil
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, errors.New("the file is not plain JSON; it was left as it is")
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	// In place, private first: the file may be a link into a person's
	// dotfiles folder, and the link stays (see writePrivateInPlace).
	return writePrivateInPlace(path, append(data, '\n'))
}

// setSettingsEnv puts pairs into the "env" object of a settings file,
// keeping every other key.
func setSettingsEnv(path string, pairs [][2]string) error {
	settings, err := readSettings(path)
	if err != nil {
		return err
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	for _, kv := range pairs {
		env[kv[0]] = kv[1]
	}
	settings["env"] = env
	return writeSettings(path, settings)
}

// unsetSettingsEnv removes from the "env" object each key that still holds
// the value attach wrote. A value someone changed since is left. Reports
// whether the file changed.
func unsetSettingsEnv(path string, pairs [][2]string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	env, _ := settings["env"].(map[string]any)
	changed := false
	for _, kv := range pairs {
		if v, ok := env[kv[0]].(string); ok && v == kv[1] {
			delete(env, kv[0])
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if len(env) == 0 {
		delete(settings, "env")
	}
	return true, writeSettings(path, settings)
}

// detachAll undoes attach for every known agent: the settings that still
// hold this agent's values, and the skill file. Returns what changed.
func detachAll(home string, pairs [][2]string) []string {
	var changed []string
	for _, a := range supportedAgents {
		skill := filepath.Join(home, a.spec.baseDir, "skills", attachSkillName, "SKILL.md")
		if data, err := os.ReadFile(skill); err == nil && strings.HasPrefix(string(data), "---\nname: onecli\n") {
			if os.Remove(skill) == nil {
				_ = os.Remove(filepath.Dir(skill))
				changed = append(changed, skill)
			}
		}
	}
	if len(pairs) > 0 {
		settings := filepath.Join(home, ".claude", "settings.json")
		if ok, err := unsetSettingsEnv(settings, pairs); err == nil && ok {
			changed = append(changed, settings)
		}
	}
	return append(changed, undoRunConfig(home)...)
}
