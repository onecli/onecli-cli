package cli

import "testing"

func TestDetectKind(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"nothing says", map[string]string{"PATH": "/usr/bin", "HOME": "/home/a"}, ""},
		{"claude code", map[string]string{"CLAUDECODE": "1"}, "claude"},
		{"an empty sign is no sign", map[string]string{"CLAUDECODE": ""}, ""},
		{"codex", map[string]string{"CODEX_THREAD_ID": "019a-thread", "CODEX_CI": "1"}, "codex"},
		{"codex in its macOS sandbox", map[string]string{"CODEX_SANDBOX": "seatbelt"}, "codex"},
		{"cursor", map[string]string{"CURSOR_AGENT": "1"}, "cursor"},
		{"opencode", map[string]string{"OPENCODE": "1"}, "opencode"},
		{"jcode", map[string]string{"JCODE_SESSION_ID": "session_a_1"}, "jcode"},
		{"openclaw", map[string]string{"OPENCLAW_SHELL": "exec"}, "openclaw"},
		{"hermes", map[string]string{"HERMES_AGENT": "true", "AI_AGENT": "hermes-agent"}, "hermes"},
		// CURSOR_TRACE_ID is in every Cursor terminal, a person's or another agent's.
		{"a cursor terminal alone is no agent", map[string]string{"CURSOR_TRACE_ID": "abc"}, ""},
		{"codex in a cursor terminal", map[string]string{"CURSOR_TRACE_ID": "abc", "CODEX_THREAD_ID": "t"}, "codex"},
		// Settings people export are not signs.
		{"a codex home alone is not codex", map[string]string{"CODEX_HOME": "/home/a/.codex"}, ""},
		{"a hermes setting alone is not hermes", map[string]string{"HERMES_AGENT_TIMEOUT": "60"}, ""},
		{"a jcode setting alone is not jcode", map[string]string{"JCODE_HOME": "/home/a/.jcode"}, ""},
		{"an openclaw setting alone is not openclaw", map[string]string{"OPENCLAW_STATE_DIR": "/home/a/.openclaw"}, ""},
		// An agent started by OpenClaw or Hermes keeps their sign: it is still itself.
		{"codex started by openclaw", map[string]string{"OPENCLAW_SHELL": "acp-client", "CODEX_THREAD_ID": "t"}, "codex"},
		{"claude started by hermes", map[string]string{"HERMES_AGENT": "true", "CLAUDECODE": "1"}, "claude"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			getenv := func(name string) string { return c.env[name] }
			if got := detectKind(getenv); got != c.want {
				t.Fatalf("detectKind(%v) = %q, want %q", c.env, got, c.want)
			}
		})
	}
}

func TestDetectRuntimeNamesTheSystem(t *testing.T) {
	for goos, want := range map[string]string{"darwin": "macos", "windows": "windows"} {
		f := &Factory{GOOS: goos}
		if got := f.detectRuntime(); got != want {
			t.Errorf("%s: got %q, want %q", goos, got, want)
		}
	}
}
