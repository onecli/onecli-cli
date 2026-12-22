package cli

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var updateGolden = flag.Bool("update", false, "rewrite the help golden files in testdata/help")

// The help a person reads, pinned: a change to it shows in review.
func TestHelpGolden(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"connect", "--help"},
		{"request", "--help"},
		{"run", "--help"},
		{"vaults", "--help"},
		{"vaults", "services", "add", "--help"},
		{"vaults", "services", "set-value", "--help"},
		{"vaults", "llm-order", "--help"},
		{"vaults", "llm-order", "set", "--help"},
		{"vaults", "sources", "--help"},
		{"vaults", "sources", "connect", "--help"},
		{"sessions", "--help"},
		{"sessions", "create", "--help"},
		{"sessions", "services", "--help"},
		{"login", "--help"},
		{"signup", "--help"},
		{"wait", "--help"},
		{"status", "--help"},
		{"logout", "--help"},
		{"whoami", "--help"},
		{"machines", "--help"},
		{"machines", "list", "--help"},
		{"machines", "create", "--help"},
		{"machines", "keys", "--help"},
		{"machines", "keys", "revoke", "--help"},
		{"devices", "--help"},
		{"devices", "sign-out", "--help"},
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
			if sub.Hidden || sub.Name() == "help" {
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
	if !strings.HasPrefix(h.stdout.String(), "Manage the vaults") || !strings.Contains(h.stdout.String(), "Usage:") {
		t.Fatalf("help = %s", h.stdout)
	}
	h.ok("vaults")
	if !strings.Contains(h.stdout.String(), "Usage:") {
		t.Fatal("a group alone shows its help")
	}
	h.ok("help", "vaults", "services")
	if !strings.Contains(h.stdout.String(), "onecli vaults services") {
		t.Fatalf("help for a nested command = %s", h.stdout)
	}
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "help", "nope")
	if !strings.Contains(e.Action, "onecli help output") {
		t.Fatalf("action = %q", e.Action)
	}
}

// An app that keeps a sign-in of its own reads 'onecli help environment'
// to learn whether this CLI knows ONECLI_CREDENTIALS_DIR, before it relies
// on it: a CLI that does not would leave the variable unread and use the
// person's own sign-in. So the page names the variable, piped as at a
// terminal, for as long as the CLI reads it.
func TestHelpEnvironmentNamesTheCredentialsFolder(t *testing.T) {
	h := newHarness(t)
	h.ok("help", "environment")
	if !strings.Contains(h.stdout.String(), config.CredentialsDirVar) {
		t.Fatalf("help environment does not name %s:\n%s", config.CredentialsDirVar, h.stdout)
	}
}

// A folder the variable names and no sign-in can be kept in is said as
// that by every command that uses a sign-in, before any call. Found later
// it would read as "not signed in", and signing in would fail there too.
// The commands that use none still answer.
func TestABadCredentialsFolderIsSaidFirst(t *testing.T) {
	sessionHome(t)
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	for _, tc := range []struct{ name, dir, want string }{
		{"a relative path", filepath.Join("some", "folder"), config.CredentialsDirVar + " must be an absolute path"},
		{"under a file", filepath.Join(file, "onecli"), file},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			t.Setenv(config.CredentialsDirVar, tc.dir)
			for _, args := range [][]string{
				{"status"}, {"exec", "--", "true"}, {"run", "--", "sh"}, {"run", "--enforce", "--", "sh"}, {"login", "--no-open"},
				{"logout"}, {"whoami"}, {"signup", "--computer", "agent"}, {"sessions", "list"}, {"vaults", "list"},
			} {
				e := h.fails(exitcode.CodeValidation, exitcode.Error, args...)
				if !strings.Contains(e.Error, tc.want) || !strings.Contains(e.Action, "set "+config.CredentialsDirVar) {
					t.Errorf("%v: error = %+v", args, e)
				}
			}
			for _, args := range [][]string{{}, {"help", "environment"}, {"version"}, {"config", "get", "api-host"}} {
				h.ok(args...)
			}
			if calls := h.api.allCalls(); len(calls) != 0 {
				t.Errorf("a refused command called the API: %+v", calls)
			}
		})
	}
}

// An agent gets the variable from the app that started it, and may run
// where that folder cannot be made (a container, say). With a session's
// token in hand it uses no sign-in, so the folder stops none of its
// commands, but one that asks for the sign-in with --vault.
func TestABadCredentialsFolderDoesNotStopASession(t *testing.T) {
	sessionHome(t)
	h := newHarness(t)
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	t.Setenv(config.CredentialsDirVar, filepath.Join(file, "onecli"))
	t.Setenv(sessionenv.TokenVar, testToken)
	h.ok("status")
	h.ok("services")
	h.ok("exec", "--", "true")
	e := h.fails(exitcode.CodeValidation, exitcode.Error, "exec", "--vault", "Team", "--", "true")
	if !strings.Contains(e.Action, "set "+config.CredentialsDirVar) {
		t.Fatalf("error = %+v", e)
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
		{"login", "--timeout=" + canary},
		{"login", "--timeout", canary},
		{"vaults", "list", "--json=" + canary},
		{"sessions", "end", "ses_1", "--yes=" + canary},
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
	if e := h.fails(exitcode.CodeUsage, exitcode.Error, "login", "--timeout", "soon"); !strings.Contains(e.Error, `"soon" for "--timeout"`) {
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
	sessionHome(t)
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
	h.fails(exitcode.CodeValidation, exitcode.Error, "config", "set", "nope", "x")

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
}

// Colour only where a person reads it. (NO_COLOR and TERM=dumb are
// checked where the streams are made, in package output.)
func TestColour(t *testing.T) {
	for _, tty := range []bool{true, false} {
		sessionHome(t)
		h := newHarness(t)
		h.inTTY, h.outTTY, h.errTTY = tty, tty, tty
		h.colour = true
		h.run("status")
		if got := strings.Contains(h.stderr.String(), "\x1b["); got != tty {
			t.Fatalf("terminal %v: colour %v: %q", tty, got, h.stderr)
		}
	}
}

// cmdWords are the words of a command line before its first flag.
func cmdWords(args []string) []string {
	for i, a := range args {
		if strings.HasPrefix(a, "-") {
			return args[:i]
		}
	}
	return args
}

// No command is hidden, deprecated or has an alias, and no flag is hidden
// or deprecated: what the help lists is all there is.
func TestNoCommandOrFlagIsHiddenDeprecatedOrAliased(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden || len(c.Aliases) > 0 || c.Deprecated != "" {
			t.Errorf("%s is hidden, deprecated or has an alias", c.CommandPath())
		}
		c.Flags().VisitAll(func(fl *pflag.Flag) {
			if fl.Hidden || fl.Deprecated != "" {
				t.Errorf("%s --%s is hidden or deprecated", c.CommandPath(), fl.Name)
			}
		})
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRootCmd(newHarness(t).factory()))
}

// The sandbox command is gone, with no stub left to say so: the checks it
// ran are the live bypass suite now.
func TestSandboxCommandIsGone(t *testing.T) {
	h := newHarness(t)
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "sandbox", "audit")
	if !strings.Contains(e.Error, `unknown command "sandbox"`) {
		t.Fatalf("got %q", e.Error)
	}
}

// An unknown flag is named as it was typed, also before a "--".
func TestUnknownFlagBeforeADashDashIsNamed(t *testing.T) {
	h := newHarness(t)
	e := h.fails(exitcode.CodeUsage, exitcode.Error, "exec", "--bogus", "--", "true")
	if e.Error != "unknown flag: --bogus" {
		t.Fatalf("error = %q", e.Error)
	}
}

// shellJoinRE finds where an example's onecli command ends: a pipe, a
// redirect or a comment with a space on both sides (so not the < of
// <session>), or the gap before a description in a list of commands.
var shellJoinRE = regexp.MustCompile(`\s[|<>#]\s|\s{2,}\S`)

// continuedRE is a line that goes on in the next one.
var continuedRE = regexp.MustCompile(`\\\n\s*`)

// exampleArgs returns the arguments of one example line: what follows
// "onecli" up to a pipe or a redirect, split as a shell would, with
// quotes taken off. ok is false for a line that runs no onecli.
func exampleArgs(line string) (args []string, ok bool) {
	i := strings.Index(line, "onecli ")
	if strings.HasPrefix(strings.TrimSpace(line), "#") || i < 0 {
		return nil, strings.TrimSpace(line) == "onecli"
	}
	var word strings.Builder
	var quote rune
	inWord := false
	flush := func() {
		if inWord {
			args = append(args, word.String())
			word.Reset()
			inWord = false
		}
	}
	rest := line[i+len("onecli "):]
	if cut := shellJoinRE.FindStringIndex(rest); cut != nil {
		rest = rest[:cut[0]]
	}
	for _, r := range rest {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ':
			flush()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	flush()
	return args, true
}

// Every example in every help is a command line this build takes: the
// command exists, each flag is one of its flags with a value it can read,
// and the arguments are as many as it wants. An example that no longer
// runs teaches an agent a command that fails.
func TestEveryHelpExampleParses(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		// A line that ends in a backslash goes on in the next one.
		for n, line := range strings.Split(continuedRE.ReplaceAllString(c.Example, ""), "\n") {
			args, ok := exampleArgs(line)
			if !ok {
				continue
			}
			root := NewRootCmd(ownerHarness(t).factory())
			cmd, rest, err := root.Find(args)
			if err != nil {
				t.Errorf("%s, example %d %q: %v", c.CommandPath(), n+1, line, err)
				continue
			}
			if cmd.DisableFlagParsing {
				continue // run and exec read their own flags, up to the --
			}
			if err := cmd.ParseFlags(rest); err != nil {
				t.Errorf("%s, example %d %q: %v", c.CommandPath(), n+1, line, err)
				continue
			}
			if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
				t.Errorf("%s, example %d %q: %v", c.CommandPath(), n+1, line, err)
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRootCmd(ownerHarness(t).factory()))
}
