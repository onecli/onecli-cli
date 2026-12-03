package cli

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var updateGolden = flag.Bool("update", false, "rewrite the help golden files in testdata/help")

// The help a person reads, pinned: a change to it shows in review.
func TestHelpGolden(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"connect", "--help"},
		{"run", "--help"},
		{"vaults", "--help"},
		{"vaults", "items", "add", "--help"},
		{"tokens", "create", "--help"},
		{"login", "--help"},
		{"update", "--help"},
		{"help", "output"},
		{"help", "exit-codes"},
		{"help", "environment"},
	} {
		name := strings.ReplaceAll(strings.Join(cmdWords(args), "_"), "-", "")
		if name == "" {
			name = "root"
		}
		if args[0] == "help" {
			name = "topic_" + args[1]
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t).terminal()
			h.ok(args...)
			golden := filepath.Join("testdata", "help", name+".txt")
			if *updateGolden {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, h.stdout.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/cli -run HelpGolden -update)", err)
			}
			if h.stdout.String() != string(want) {
				t.Fatalf("help changed (run with -update if on purpose):\n%s", h.stdout)
			}
		})
	}
}

// Every command a person can see explains itself: a summary, an example,
// and lines that fit a terminal.
func TestEveryCommandHasHelp(t *testing.T) {
	root := NewRootCmd(newHarness(t).factory())
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "completion" || sub.Name() == "help" {
				continue
			}
			t.Run(sub.CommandPath(), func(t *testing.T) {
				if sub.Short == "" || strings.HasSuffix(sub.Short, ".") {
					t.Errorf("short %q: want a phrase with no full stop", sub.Short)
				}
				if sub.Example == "" && !sub.HasSubCommands() {
					t.Error("no example")
				}
				// Every line of the help, flags too, but the usage line,
				// which names the command's whole form.
				lines := strings.Split(renderHelp(sub, output.Style{}), "\n")
				for i, line := range lines {
					if i > 0 && lines[i-1] == "Usage:" {
						continue
					}
					if len([]rune(line)) > helpWidth {
						t.Errorf("line over %d columns: %q", helpWidth, line)
					}
				}
			})
			walk(sub)
		}
	}
	walk(root)
}

// A person never sees help as JSON, and an agent can still read it: help
// goes to stdout as text in every mode.
func TestHelpIsTextEverywhere(t *testing.T) {
	h := newHarness(t)
	h.ok("vaults", "--help")
	if !strings.HasPrefix(h.stdout.String(), "Manage vaults") && !strings.Contains(h.stdout.String(), "Usage:") {
		t.Fatalf("help = %s", h.stdout)
	}
	h.ok("vaults")
	if !strings.Contains(h.stdout.String(), "Usage:") {
		t.Fatal("a group alone shows its help")
	}
	h.ok("help", "vaults", "items")
	if !strings.Contains(h.stdout.String(), "onecli vaults items") {
		t.Fatalf("help for a nested command = %s", h.stdout)
	}
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "help", "nope")
	if !strings.Contains(e.Action, "onecli help output") {
		t.Fatalf("action = %q", e.Action)
	}
}

func TestUsageErrors(t *testing.T) {
	h := newHarness(t)
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "vault")
	if !strings.Contains(e.Action, "did you mean 'onecli vaults'?") {
		t.Fatalf("no suggestion: %+v", e)
	}
	e = h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "lst")
	if !strings.Contains(e.Action, "onecli vaults list") {
		t.Fatalf("no suggestion: %+v", e)
	}
	e = h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "get")
	if !strings.Contains(e.Error, "missing <vault>") {
		t.Fatalf("error = %q", e.Error)
	}
	h.fails(exitcode.CodeUsage, exitcode.Error, "status", "--bogus")
	// A word that may be a secret is never repeated.
	e = h.fails(exitcode.CodeUsage, exitcode.Error, "oc_key_LIKELY_A_SECRET")
	if strings.Contains(e.Error, "LIKELY_A_SECRET") || !strings.Contains(e.Error, "(not shown)") {
		t.Fatalf("error = %q", e.Error)
	}
	// --json after a bad command line still gets a JSON error at a terminal.
	h.terminal()
	h.fails(exitcode.CodeUsage, exitcode.Error, "vaults", "get", "--json")
}

// A flag parser repeats a bad value and a bad flag as typed: a value that
// may be a secret never reaches the error, but the flag's name does.
func TestFlagErrorsHideValues(t *testing.T) {
	cases := [][]string{
		{"tokens", "create", "--vault", "v", "--expires-in", canary},
		{"tokens", "create", "--vault", "v", "--expires-in=" + canary},
		{"connect", "--timeout", canary},
		{"vaults", "list", "--json=" + canary},
		{"agents", "list", "--mine=" + canary},
		{"vaults", "list", "-" + canary},
		{"vaults", "list", "---" + canary},
	}
	for _, args := range cases {
		h := newHarness(t)
		e := h.fails(exitcode.CodeUsage, exitcode.Error, args...)
		h.mustNotContain(canary)
		if !strings.Contains(e.Error, "(not shown)") {
			t.Errorf("%v: error = %q", args, e.Error)
		}
	}
	h := newHarness(t)
	if e := h.fails(exitcode.CodeUsage, exitcode.Error, "tokens", "create", "--vault", "v", "--expires-in", "soon"); !strings.Contains(e.Error, `"soon" for "--expires-in"`) {
		t.Errorf("a plain value and the flag's name should stay: %q", e.Error)
	}
}

func TestVersion(t *testing.T) {
	h := newHarness(t)
	h.ok("version")
	if got := h.object(); got["version"] != "3.4.0-test" || got["os"] == "" {
		t.Fatalf("version = %v", got)
	}
	h.terminal().ok("version")
	if !strings.HasPrefix(h.stdout.String(), "onecli 3.4.0-test (") {
		t.Fatalf("text = %q", h.stdout)
	}
	// scripts/start.sh reads the version from this line.
	h.ok("--version")
	if h.stdout.String() != "onecli 3.4.0-test\n" {
		t.Fatalf("--version = %q", h.stdout)
	}
	if n := len(h.api.allCalls()); n != 0 {
		t.Fatalf("version made %d calls", n)
	}
}

func TestConfig(t *testing.T) {
	agentEnv(t)
	h := newHarness(t)
	h.ok("config", "set", "api-host", "https://onecli.example.com")
	if got := h.object(); got["key"] != "api-host" || got["value"] != "https://onecli.example.com" {
		t.Fatalf("set = %v", got)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".onecli", "config.json"))
	if err != nil || !strings.Contains(string(data), "onecli.example.com") {
		t.Fatalf("config.json = %s, %v", data, err)
	}
	h.terminal().ok("config", "get", "api-host")
	if h.stdout.String() != "https://onecli.example.com\n" {
		t.Fatalf("get = %q", h.stdout)
	}
	h.inTTY, h.outTTY, h.errTTY = false, false, false
	if e := h.fails(exitcode.CodeValidation, exitcode.Error, "config", "get", "nope"); !strings.Contains(e.Error, `"nope"`) {
		t.Fatalf("a plain unknown key is named: %q", e.Error)
	}
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "api-host", "not a url")
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "agent", "../x")

	// A secret typed in the wrong place is never repeated.
	const canary = "sk_live_CANARY_7c1e"
	for _, args := range [][]string{
		{"config", "get", canary},
		{"config", "set", canary, "x"},
		{"config", "set", "api-host", "https://h/?key=" + canary + "%zz"},
		{"config", "set", "api-host", canary + "://h"},
	} {
		h.fails(exitcode.CodeValidation, exitcode.Error, args...)
		if strings.Contains(h.stderr.String(), canary) {
			t.Fatalf("an error repeated the secret: %s", h.stderr)
		}
	}
	// Still taken, for setups from before 3.0.
	h.ok("config", "set", "project", "default")
}

func TestResolveAgent(t *testing.T) {
	agentEnv(t)
	t.Setenv("ONECLI_AGENT", "")
	if got, err := resolveAgent(""); err != nil || got != "" {
		t.Fatalf("unset: %q, %v", got, err)
	}
	h := newHarness(t)
	h.ok("config", "set", "agent", "pinned-agent")
	if got, _ := resolveAgent(""); got != "pinned-agent" {
		t.Fatalf("config: %q", got)
	}
	t.Setenv("ONECLI_AGENT", "env-agent")
	if got, _ := resolveAgent(""); got != "env-agent" {
		t.Fatalf("env: %q", got)
	}
	if got, _ := resolveAgent("flag-agent"); got != "flag-agent" {
		t.Fatalf("flag: %q", got)
	}
	for _, bad := range []string{"../etc/passwd", "agent?foo=bar", "agent%2e", "agent\x00"} {
		if _, err := resolveAgent(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	t.Setenv("ONECLI_AGENT", "bad agent")
	if _, err := resolveAgent(""); err == nil {
		t.Error("a bad ONECLI_AGENT taken")
	}
}

// Colour only where a person reads it. (NO_COLOR and TERM=dumb are
// checked where the streams are made, in package output.)
func TestColour(t *testing.T) {
	for _, tty := range []bool{true, false} {
		agentEnv(t)
		h := newHarness(t)
		h.inTTY, h.outTTY, h.errTTY = tty, tty, tty
		h.colour = true
		h.run("status")
		if got := strings.Contains(h.stderr.String(), "\x1b["); got != tty {
			t.Fatalf("terminal %v: colour %v: %q", tty, got, h.stderr)
		}
	}
}
