package cli

import (
	"os"
	"strings"
)

// agentKindSigns are the variables each agent documents for the commands it
// runs, in the order they are checked. Generic ones are left out on
// purpose: Cursor's CURSOR_TRACE_ID is in every Cursor terminal, a person's
// too, and HERMES_* or OPENCLAW_* also name settings people export.
// OpenClaw and Hermes start other agents, which keep their variable, so
// they come last: the agent that runs the command wins.
var agentKindSigns = []struct {
	kind  string
	signs []string
}{
	{"claude", []string{"CLAUDECODE"}},
	{"codex", []string{"CODEX_THREAD_ID", "CODEX_CI", "CODEX_SANDBOX"}},
	{"cursor", []string{"CURSOR_AGENT"}},
	{"opencode", []string{"OPENCODE"}},
	{"jcode", []string{"JCODE_SESSION_ID"}},
	{"openclaw", []string{"OPENCLAW_SHELL"}},
	{"hermes", []string{"HERMES_AGENT"}},
}

// detectKind guesses which agent runs this command from its environment.
// "" when nothing says: the server then keeps the kind unknown. A label
// only, it never decides access.
func detectKind(getenv func(string) string) string {
	for _, k := range agentKindSigns {
		for _, sign := range k.signs {
			if getenv(sign) != "" {
				return k.kind
			}
		}
	}
	return ""
}

// agentKind is the kind given with --kind, else the one guessed from the
// environment.
func (f *Factory) agentKind(flag string) string {
	if flag != "" {
		return flag
	}
	return detectKind(f.Getenv)
}

// detectRuntime says what this runs on: macos on a Mac, windows on
// Windows, docker inside a container, else linux.
func (f *Factory) detectRuntime() string {
	switch f.GOOS {
	case "darwin":
		return "macos"
	case "windows":
		return "windows"
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker"
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		s := string(data)
		if strings.Contains(s, "docker") || strings.Contains(s, "containerd") || strings.Contains(s, "kubepods") {
			return "docker"
		}
	}
	return "linux"
}
