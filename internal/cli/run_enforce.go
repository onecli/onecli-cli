package cli

// Enforce mode (`onecli run --enforce`): make gateway governance
// unbypassable for agents whose runtime has an OS-level sandbox with a
// custom-proxy setting. The env-var proxy (HTTPS_PROXY) is cooperative:
// an agent can unset it or pass --noproxy and dial hosts directly. In
// enforce mode the agent's own sandbox (Seatbelt on macOS, bubblewrap on
// Linux) becomes the enforcement layer: sandboxed Bash egress has exactly
// one network path, a loopback forwarder that injects the gateway
// credentials (see run_forwarder.go). Direct dials fail at the OS.
//
// This file is the NATIVE enforce path, used for agents whose runtime has
// an OS-level sandbox with a custom-proxy setting (currently Claude Code).
// Its sandbox honors --settings for the
// sandbox.* keys, denies writes to every settings.json scope from inside
// the sandbox, and (with allowUnsandboxedCommands=false) ignores the
// dangerouslyDisableSandbox escape hatch: the exact three properties
// enforcement needs.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/onecli/onecli-cli/v3/internal/sandbox"
)

// enforceSupportedAgents names the agent frameworks enforce mode knows how
// to configure, keyed by agentSpec.agentName.
var enforceSupportedAgents = map[string]bool{
	"Claude Code": true,
}

// claudeSandboxSettings is what is injected via --settings.
type claudeSandboxSettings struct {
	Sandbox     claudeSandbox     `json:"sandbox"`
	Permissions claudePermissions `json:"permissions"`
}

// claudePermissions are the rules for Claude Code's own tools, which run
// outside its sandbox. Claude Code adds the same paths to what its sandbox
// refuses Bash. A deny wins over every allow, and over
// --dangerously-skip-permissions.
type claudePermissions struct {
	Deny []string `json:"deny"`
}

type claudeSandbox struct {
	Enabled bool `json:"enabled"`
	// FailIfUnavailable: missing sandbox deps abort startup instead of
	// silently degrading to unsandboxed (= ungoverned) execution.
	FailIfUnavailable bool `json:"failIfUnavailable"`
	// AllowUnsandboxedCommands=false disables the dangerouslyDisableSandbox
	// retry path: the documented escape hatch agents reach for when a
	// command fails inside the sandbox.
	AllowUnsandboxedCommands bool                 `json:"allowUnsandboxedCommands"`
	Network                  claudeSandboxNetwork `json:"network"`
	Filesystem               claudeSandboxFiles   `json:"filesystem"`
}

type claudeSandboxFiles struct {
	// Disabled is written as false: a person can turn the file half of the
	// sandbox off in their own settings, and Bash could then read their
	// keys whatever the rules say.
	Disabled bool `json:"disabled"`
}

type claudeSandboxNetwork struct {
	// HTTPProxyPort points sandboxed egress at the loopback auth
	// forwarder. The sandbox allows only this path out.
	HTTPProxyPort uint16 `json:"httpProxyPort"`
	// SOCKSProxyPort is the same port. Left out, Claude Code opens a SOCKS
	// proxy of its own next to ours, a way out that skips the gateway. The
	// forwarder speaks no SOCKS, so such a connection is refused.
	SOCKSProxyPort uint16 `json:"socksProxyPort"`
	// AllowedDomains is deliberately wide open: WHICH hosts an agent may
	// reach (and which need human approval) is the gateway's policy
	// decision, where rules live and activity is logged. The sandbox's
	// only job in enforce mode is making the proxy unbypassable.
	AllowedDomains []string `json:"allowedDomains"`
}

// claudeRunsOutside are the files of a .claude folder that can hold a
// command Claude Code runs outside its sandbox, and that it reads again
// while it runs. An agent that wrote itself one would be out in its next
// call. Claude Code keeps Bash from writing them, but not its file tools.
var claudeRunsOutside = []string{
	"settings*.json", "hooks/**", "skills/**", "commands/**", "agents/**", "dev-mods/**",
}

// claudeDenyRules keeps Claude Code's file tools from reading the person's
// keys, and from writing what it runs outside the sandbox.
func claudeDenyRules() ([]string, error) {
	var deny []string
	for _, folder := range sandbox.HiddenFolders() {
		deny = append(deny, "Read(~/"+folder+"/**)")
	}
	configs := []string{"/**/.claude"}
	// Claude Code keeps the person's own here instead, when it is set.
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		dir, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("resolving CLAUDE_CONFIG_DIR: %w", err)
		}
		configs = append(configs, dir)
	}
	for _, config := range configs {
		for _, files := range claudeRunsOutside {
			// A rule writes an absolute path with one more slash.
			deny = append(deny, "Edit(/"+config+"/"+files+")")
		}
	}
	return deny, nil
}

// writeEnforceSettings renders the sandbox settings file for Claude Code
// and returns its path. A fresh file per run (the forwarder port is
// per-run), under ~/.onecli so the sandbox's own settings-write denial
// protects it alongside Claude's settings scopes.
func writeEnforceSettings(forwarderPort uint16) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving home dir: %w", err)
	}
	dir := filepath.Join(home, ".onecli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating settings dir: %w", err)
	}

	deny, err := claudeDenyRules()
	if err != nil {
		return "", err
	}
	settings := claudeSandboxSettings{
		Sandbox: claudeSandbox{
			Enabled:                  true,
			FailIfUnavailable:        true,
			AllowUnsandboxedCommands: false,
			Network: claudeSandboxNetwork{
				HTTPProxyPort:  forwarderPort,
				SOCKSProxyPort: forwarderPort,
				AllowedDomains: []string{"*"},
			},
			Filesystem: claudeSandboxFiles{Disabled: false},
		},
		Permissions: claudePermissions{Deny: deny},
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encoding sandbox settings: %w", err)
	}

	path := filepath.Join(dir, "enforce-sandbox-settings.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("writing sandbox settings: %w", err)
	}
	return path, nil
}

// enforceAgentArgs returns the agent's argv with the sandbox settings
// added. Claude Code merges --settings at startup with higher precedence
// than project settings.
//
// The flag goes after the person's own flags, since the last --settings is
// the one Claude Code reads. It goes before a "--", since what follows one
// is the prompt: a --settings there is ignored, and nothing is sandboxed.
func enforceAgentArgs(args []string, settingsPath string) []string {
	at := slices.Index(args, "--")
	if at < 0 {
		at = len(args)
	}
	return slices.Concat(args[:at], []string{"--settings", settingsPath}, args[at:])
}
