package cli

import (
	"strings"
	"unicode/utf8"

	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// docsURL is the CLI's page in the OneCLI docs.
const docsURL = "https://onecli.sh/docs/cli/onecli-cli"

// agentsURL is the index an agent reads first, and authURL the page that
// says how an agent with no credential gets one.
const (
	agentsURL = "https://onecli.sh/llms.txt"
	authURL   = "https://onecli.sh/auth.md"
)

// renderHelp is a command's help: what it does, how to call it, examples,
// flags, and where to read more. It is short on purpose: each command owns
// its own help, so an agent reads only what it needs.
func renderHelp(cmd *cobra.Command, st output.Style) string {
	var b strings.Builder
	desc := cmd.Long
	if desc == "" {
		desc = cmd.Short
	}
	if desc != "" {
		b.WriteString(strings.TrimSpace(desc) + "\n\n")
	}

	group := cmd.HasAvailableSubCommands()
	b.WriteString(st.Bold("Usage:") + "\n")
	if group {
		b.WriteString("  " + cmd.CommandPath() + " <command> [flags]\n")
	} else {
		b.WriteString("  " + cmd.UseLine() + "\n")
	}

	if group {
		writeCommands(&b, cmd, st)
	}
	if cmd.HasExample() {
		b.WriteString("\n" + st.Bold("Examples:") + "\n" + strings.TrimRight(cmd.Example, "\n") + "\n")
	}
	if flags := cmd.LocalFlags(); flags.HasAvailableFlags() {
		b.WriteString("\n" + st.Bold("Flags:") + "\n" + flagUsages(flags))
	}
	if flags := cmd.InheritedFlags(); flags.HasAvailableFlags() {
		b.WriteString("\n" + st.Bold("Global flags:") + "\n" + flagUsages(flags))
	}

	b.WriteString("\n" + st.Bold("Learn more:") + "\n")
	switch {
	case !cmd.HasParent():
		writeAligned(&b, [][2]string{
			{"onecli <command> --help", "Flags and examples for one command"},
			{"onecli help output", "How answers are printed: text, JSON, --fields"},
			{"onecli help exit-codes", "What each exit code and error code means"},
			{"onecli help environment", "The environment variables onecli reads"},
			{agentsURL, "Where an agent starts reading about OneCLI"},
			{authURL, "How an agent with no credential gets one"},
		}, st)
		b.WriteString("  " + docsURL + "\n")
	case group:
		writeAligned(&b, [][2]string{
			{cmd.CommandPath() + " <command> --help", "Flags and examples for one command"},
		}, st)
	default:
		b.WriteString("  " + docsURL + "\n")
	}
	return b.String()
}

// writeCommands lists a command's subcommands, under their groups if any.
func writeCommands(b *strings.Builder, cmd *cobra.Command, st output.Style) {
	type section struct {
		title string
		rows  [][2]string
	}
	var sections []section
	if groups := cmd.Groups(); len(groups) > 0 {
		for _, g := range groups {
			sections = append(sections, section{title: g.Title})
		}
		for _, c := range cmd.Commands() {
			if !c.IsAvailableCommand() && c.Name() != "help" {
				continue
			}
			for i, g := range groups {
				if c.GroupID == g.ID {
					sections[i].rows = append(sections[i].rows, [2]string{c.Name(), c.Short})
				}
			}
		}
	} else {
		s := section{title: "Commands:"}
		for _, c := range cmd.Commands() {
			if c.IsAvailableCommand() {
				s.rows = append(s.rows, [2]string{c.Name(), c.Short})
			}
		}
		sections = append(sections, s)
	}
	width := 0
	for _, s := range sections {
		for _, r := range s.rows {
			width = max(width, utf8.RuneCountInString(r[0]))
		}
	}
	for _, s := range sections {
		if len(s.rows) == 0 {
			continue
		}
		b.WriteString("\n" + st.Bold(s.title) + "\n")
		for _, r := range s.rows {
			b.WriteString("  " + st.Cyan(padRight(r[0], width)) + "  " + r[1] + "\n")
		}
	}
}

// writeAligned writes "command  what it does" lines.
func writeAligned(b *strings.Builder, rows [][2]string, st output.Style) {
	width := 0
	for _, r := range rows {
		width = max(width, utf8.RuneCountInString(r[0]))
	}
	for _, r := range rows {
		b.WriteString("  " + st.Cyan(padRight(r[0], width)) + "  " + r[1] + "\n")
	}
}

// helpWidth is the width help is wrapped to: it fits any terminal.
const helpWidth = 80

func flagUsages(flags *pflag.FlagSet) string {
	return strings.TrimRight(flags.FlagUsagesWrapped(helpWidth), " \n") + "\n"
}

func padRight(s string, width int) string {
	if n := utf8.RuneCountInString(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// helpTopics are `onecli help <topic>` pages that are not commands.
var helpTopics = map[string]string{
	"output": `How onecli prints answers

In a terminal, answers are tables and short lines for people, in color
unless NO_COLOR is set or TERM=dumb.

Anywhere else (a pipe, a file, an agent's shell) the answer is compact
JSON on stdout: one object, or one list. A list is always a bare JSON
array, the same with or without --fields.

  --json          JSON in a terminal too (indented there)
  --json=false    text even when piped (tab-separated, no header)
  --fields a,b    only these keys of the answer, or of each item of a
                  list (implies --json)

stdout holds only the answer. Progress, warnings and errors go to stderr.
When stderr is not a terminal, an error is one JSON object:

  {"error":"you are not signed in","code":"AUTH_REQUIRED","action":"onecli login"}

"code" never changes for a kind of error (see 'onecli help exit-codes'),
and "action" is the next thing to run or do.

Questions are asked only when a person is at the terminal: never in CI,
never under an agent, never with --json. A command that cannot be undone
then needs --yes. Every command that changes something takes --dry-run,
which shows what it would send and changes nothing.

Secret values are never printed. A key's value is read from standard
input or typed without echo, never taken as an argument. The only
credential onecli prints is a new one-use connect token, once, when
'onecli tokens create' makes it.
`,
	"exit-codes": `Exit codes and error codes

  0    success
  1    error (see the error code)
  2    not signed in or not connected (AUTH_REQUIRED)
  3    not found (NOT_FOUND)
  4    conflict (CONFLICT)
  5    forbidden (FORBIDDEN)
  130  interrupted with Ctrl+C (INTERRUPTED)

'onecli exec' and 'onecli run' end with the exit code of the command
they ran.

Error codes, the "code" of a JSON error:

  AUTH_REQUIRED           sign in ('onecli login') or connect ('onecli connect')
  NOT_FOUND               no such vault, item, agent, token or key
  CONFLICT                it exists already, or the name is taken
  FORBIDDEN               the key cannot do this
  VALIDATION_ERROR        a value onecli or the server refused
  USAGE_ERROR             an unknown command or flag, or a missing argument
  CONFIRMATION_REQUIRED   it cannot be undone: run it again with --yes
  CANCELLED               a person said no at the prompt
  REMOVED                 this command is gone; the action names its replacement
  GONE                    the server no longer has this
  RATE_LIMITED            too many calls: wait, then try again
  UNAVAILABLE             the server could not answer: try again later
  EXPIRED                 a sign-up or sign-in ran out of time
  ACCESS_DENIED           your person did not approve the sign-up
  INTERRUPTED             stopped with Ctrl+C
  ERROR                   anything else
`,
	"environment": `Environment variables

  ONECLI_API_HOST            the OneCLI API to call (default https://api.onecli.sh)
  ONECLI_API_KEY             an API key to use instead of the stored one
  ONECLI_AGENT_CREDENTIAL    this agent's own credential, instead of agent.env
  ONECLI_VAULT               the vault your sign-in uses (id, name or slug)
  ONECLI_HOME                the folder for agent.env (default ~/.config/onecli)
  ONECLI_PROFILE             the shell profile that reads agent.env
  ONECLI_AGENT               the agent 'onecli run' starts as (before 3.0)
  ONECLI_ENV                 dev: keep the key and settings apart (~/.onecli/*-dev)
  ONECLI_UPDATE              auto (default), notify or off: updates on their own
  NO_COLOR                   any value: no color
  CI                         any value: never ask, never update on its own

Settings saved with 'onecli config set' (api-host, agent, update, vault)
are read when the variable is not set.
`,
}

// newHelpCmd is `onecli help [command | topic]`.
func newHelpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "help [command | topic]",
		Short: "Help for a command, or a topic: output, exit-codes, environment",
		Example: `  onecli help vaults
  onecli help output
  onecli help exit-codes`,
		ValidArgsFunction: func(c *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			var names []string
			for _, sub := range c.Root().Commands() {
				if sub.IsAvailableCommand() && strings.HasPrefix(sub.Name(), toComplete) {
					names = append(names, sub.Name())
				}
			}
			for t := range helpTopics {
				if strings.HasPrefix(t, toComplete) {
					names = append(names, t)
				}
			}
			return names, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 1 {
				if topic, ok := helpTopics[args[0]]; ok {
					_, err := c.OutOrStdout().Write([]byte(topic))
					return err
				}
			}
			target, rest, err := c.Root().Find(args)
			if err != nil || target == nil || len(rest) > 0 {
				return &cliError{code: exitcode.CodeUsage, exit: exitcode.Error,
					msg:    "no help for \"" + strings.Join(args, " ") + "\"",
					action: "see 'onecli --help' for commands, and 'onecli help output|exit-codes|environment'"}
			}
			target.InitDefaultHelpFlag()
			return target.Help()
		},
	}
}
