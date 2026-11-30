package main

import "testing"

func TestDetectKind(t *testing.T) {
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"nothing says", []string{"PATH=/usr/bin", "HOME=/home/a"}, ""},
		{"claude code", []string{"PATH=/usr/bin", "CLAUDECODE=1"}, "claude"},
		{"an empty sign is no sign", []string{"CLAUDECODE="}, ""},
		{"cursor", []string{"CURSOR_AGENT=1"}, "cursor"},
		{"opencode", []string{"OPENCODE=1"}, "opencode"},
		{"codex", []string{"CODEX_SANDBOX=seatbelt"}, "codex"},
		{"a codex home alone is not codex", []string{"CODEX_HOME=/home/a/.codex"}, ""},
		{"a prefix sign", []string{"HERMES_SESSION=abc"}, "hermes"},
		{"claude wins over a codex left in the environment", []string{"CODEX_SANDBOX=1", "CLAUDECODE=1"}, "claude"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := detectKind(c.env); got != c.want {
				t.Fatalf("detectKind(%v) = %q, want %q", c.env, got, c.want)
			}
		})
	}
}

func TestDetectRuntimeNamesTheSystem(t *testing.T) {
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "darwin"
	if got := detectRuntime(); got != "macos" {
		t.Fatalf("darwin: got %q, want macos", got)
	}
	goos = "windows"
	if got := detectRuntime(); got != "windows" {
		t.Fatalf("windows: got %q, want windows", got)
	}
}
