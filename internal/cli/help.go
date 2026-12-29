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
// says how an agent with no token gets one.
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
			{authURL, "How an agent with no token gets one"},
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
input or typed without echo, never taken as an argument. Two secrets are
printed, each once, when it is made: the token of a new agent session
('onecli sessions create'), and a new auth key ('onecli machines
create' and 'onecli machines keys create').
`,
	"exit-codes": `Exit codes and error codes

  0    success
  1    error (see the error code)
  2    not signed in or not connected (AUTH_REQUIRED), or the agent
       session is paused (SESSION_PAUSED)
  3    not found (NOT_FOUND)
  4    conflict (CONFLICT)
  5    forbidden (FORBIDDEN), or the account waits for its claim
       (CLAIM_REQUIRED)
  130  interrupted with Ctrl+C (INTERRUPTED)

'onecli exec' and 'onecli run' end with the exit code of the command
they ran.

'onecli approvals wait' ends with 0 once it printed the answer of the
call, 3 for a call this session does not have, and else with:

  10   your person denied the call (APPROVAL_DENIED)
  11   nobody answered in time (APPROVAL_EXPIRED)
  12   the call was cancelled (APPROVAL_CANCELLED)
  13   approved and sent, and no answer came back: it may have run
       (APPROVAL_UNKNOWN)
  14   the call still waits when --timeout passed (APPROVAL_PENDING)
  15   your person approved the whole command. Nothing was sent
       (APPROVAL_COMMAND_APPROVED)

Error codes, the "code" of a JSON error:

  AUTH_REQUIRED           sign in ('onecli signup --computer agent' on your
                          own computer, 'onecli login' with your person here)
                          a key that no longer works: sign in again, or put
                          a new one in the variable that held it
  SESSION_PAUSED          the agent session is paused, not over: tell your
                          person and connect nothing. It works again by itself
  NOT_FOUND               no such vault, service, session, identity or key,
                          or none this key reaches
  CONFLICT                it exists already, or the name is taken, or it
                          changed while the command ran: run it again
  CLAIM_REQUIRED          'connect' and 'run' wait for your person to claim
                          the account 'onecli signup' made: use 'onecli
                          exec', and give them the link 'onecli status' shows
  FORBIDDEN               the key cannot do this. A machine's auth key, and a
                          device key from 'onecli login --use-only', only
                          start agent sessions: managing needs 'onecli
                          login' without --use-only. A paused machine can
                          do nothing until it is turned on
  VALIDATION_ERROR        a value onecli or the server refused
  USAGE_ERROR             an unknown command or flag, or a missing argument
  CONFIRMATION_REQUIRED   it cannot be undone: run it again with --yes
  CANCELLED               a person said no at the prompt
  RATE_LIMITED            too many calls: wait, then try again
  UNAVAILABLE             the server could not answer: try again later
  INTERRUPTED             stopped with Ctrl+C
  APPROVAL_DENIED         'approvals wait': your person said no. Nothing was
                          sent. Do not send the call again on your own
  APPROVAL_EXPIRED        'approvals wait': nobody answered in 15 minutes.
                          Nothing was sent
  APPROVAL_CANCELLED      'approvals wait': the call was cancelled. Nothing
                          was sent
  APPROVAL_UNKNOWN        'approvals wait': the call was sent and no answer
                          came back. Check whether it ran before sending it
                          again
  APPROVAL_PENDING        'approvals wait': still waiting when --timeout
                          passed. Run it again: it sends nothing
  APPROVAL_COMMAND_APPROVED
                          'approvals wait': your person approved the whole
                          command. Nothing was sent. Run the same command
                          again
  ERROR                   anything else
`,
	"environment": `Environment variables

  ONECLI_API_HOST            the OneCLI API to call. Unset: api-host in the
                             config file, else the API your sign-in was made
                             at, else https://api.onecli.sh. A stored key is
                             sent only to the API of its sign-in.
                             An agent session's token goes to the API of the
                             agent.env that holds it, else where a key goes.
                             With no API named, that is https://api.onecli.sh.
                             A self-hosted session sets ONECLI_API_HOST
  ONECLI_AUTH_KEY            a machine's auth key (oc_auth_...): it starts
                             agent sessions, and manages nothing. For a CI
                             job or a server: with it set, 'onecli run' is
                             the whole job
  ONECLI_API_KEY             a person's API key (oc_key_...): it manages
  ONECLI_KEY_FD              set by onecli for itself when it takes a key out
                             of its environment. Never set it yourself
  ONECLI_AGENT_TOKEN         an agent session's token, instead of agent.env
  ONECLI_VAULT               the vault the sign-in uses (id, name or slug)
  ONECLI_RUN_SESSION         set by 'onecli run' for the agent it starts: a local
                             address its own onecli commands use. Not a token
  ONECLI_HOME                the folder for agent.env (default ~/.config/onecli)
  ONECLI_PROFILE             the shell profile that reads agent.env
  ONECLI_ENV                 dev: keep keys and settings apart (~/.onecli/*-dev)
  ONECLI_CREDENTIALS_DIR     another folder for the sign-in 'onecli login'
                             stores (default ~/.onecli/credentials), as an
                             absolute path, used for nothing else. For an
                             app that signs in apart from your own sign-in:
                             set on every command. Your default vault is not
                             used with it (see 'onecli login --help')
  ONECLI_UPDATE              auto (default), notify or off: updates on their own
  ONECLI_SKILL               auto (default) or off: the OneCLI skill, kept in
                             the skills folder of each coding agent found here
  NO_COLOR                   any value: no color
  CI                         any value: never ask, never update or write
                             the skill on its own

Settings saved with 'onecli config set' (api-host, skill, update, vault)
are read when the variable is not set.

A key in the environment (ONECLI_AUTH_KEY, ONECLI_API_KEY, or both) is the
whole sign-in of that run: nothing 'onecli login' stored is used with it,
so a job never borrows a key from a home folder. It goes to
ONECLI_API_HOST, else to api-host in the config file, else to
https://api.onecli.sh. On macOS and Linux onecli takes it out of its own
environment as it starts, so a command it runs cannot read it from
onecli. A shell above that still holds the variable can be read: set it
for the onecli command alone.

Which key a command uses, of the ones this run holds:

  starting an agent session   the auth key, else the device key, else the
  ('run', 'exec', 'sessions   API key
  create', 'connect')
  reading, and changing a     the API key, else the device key, else the
  session                     auth key, which sees its machine's vault and
                              the sessions it started
  managing                    the API key, else the device key. With an
                              auth key alone the command is refused before
                              any call

Which agent session 'status', 'services', 'check' and 'exec' use, first
match wins:

  1. ONECLI_AGENT_TOKEN    the session whose token it is
  2. ONECLI_RUN_SESSION    the session of the 'onecli run' the command is inside
  3. agent.env             the session connected here ('onecli connect')
  4. this device's         a session it starts on the vault it picks, as
     sign-in               this device, or as you with an API key alone

--vault or ONECLI_VAULT asks for the sign-in outright. 'onecli run' and
'onecli exec' never pass a key on to the command they start: not the
auth key, not the API key.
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
