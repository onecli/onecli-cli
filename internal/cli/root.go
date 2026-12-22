package cli

import (
	"context"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"

	"github.com/onecli/onecli-cli/v3/internal/clientid"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// Command groups, in the order root help lists them.
const (
	// groupAgent: what an agent runs, with the agent session it holds.
	groupAgent = "agent"
	// groupSignIn: signing a device or machine in.
	groupSignIn = "signin"
	// groupStart: starting agents and their agent sessions.
	groupStart = "start"
	// groupManage: what a person does to their account, with a device key or an API key.
	groupManage = "manage"
	// groupOther: what manages this CLI, not OneCLI.
	groupOther = "other"
)

// Main runs the CLI with args (os.Args[1:]) and returns the exit code.
func Main(version string, args []string) int {
	clientid.SetVersion(version)

	// Before anything reads them: the keys leave this process's
	// first environment, which other processes can read.
	keepKeyOutOfProcessEnv()

	// Hidden helper mode: the loopback forwarders `onecli run` forks run
	// this binary again (run_forwarder.go). Handled before the command
	// tree, so they never show in help or completion.
	if flag, pid, ok := parseForwarderArgs(args); ok {
		runForwarder(version, flag, pid)
		return 0
	}
	// Hidden too: the background update check (see startUpdateCheck), the
	// background skill sync (see syncSkill) and the background refresh of
	// the gateway's certificates (see startCARefresh).
	if len(args) == 1 && args[0] == updateCheckArg {
		runUpdateCheck(version)
		return 0
	}
	if len(args) == 2 && args[0] == skillSyncArg {
		runSkillSync(version, args[1])
		return 0
	}
	if len(args) == 2 && args[0] == caRefreshArg {
		runCARefresh(args[1])
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		// After the first Ctrl+C, a second one ends the CLI at once.
		<-ctx.Done()
		stop()
	}()
	return Run(ctx, NewFactory(version), args)
}

// Run executes one command line with f and returns the exit code.
func Run(ctx context.Context, f *Factory, args []string) int {
	f.args = args
	root := NewRootCmd(f)
	root.SetArgs(args)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil && f.helpErr != nil {
		err = f.helpErr
	}
	if err != nil && cmd != nil && !f.outputSet {
		// The command failed before its hooks ran (a bad argument): its
		// --json still says how the error is written.
		_ = f.applyOutputFlags(cmd, output.ModeAuto)
	}
	code := f.report(ctx, err)
	if code == exitcode.Success {
		f.noticeUpdate()
	}
	f.syncSkill(cmd, code == exitcode.Success)
	return code
}

// NewRootCmd builds the whole command tree.
func NewRootCmd(f *Factory) *cobra.Command {
	// Help lists commands in the order they are added: the order an agent
	// uses them in, not the alphabet.
	cobra.EnableCommandSorting = false
	root := &cobra.Command{
		Use:   "onecli",
		Short: "Give AI agents your apps and keys without handing them the secrets",
		Long: "OneCLI gives AI agents your apps and keys without handing them the secrets.\n" +
			"Agents call APIs through the OneCLI gateway, which adds the credential\non the way out.",
		Version:       f.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          noSuchCommand,
		RunE:          showHelp,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return f.prepare(cmd, output.ModeAuto)
		},
	}
	root.SetIn(f.Streams.In)
	root.SetOut(f.Streams.Out)
	root.SetErr(f.Streams.Err)
	root.SetVersionTemplate("onecli {{.Version}}\n")
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageErr(cmd, hideArgs(err.Error(), f.args))
	})
	root.PersistentFlags().BoolP("help", "h", false, "Show help for a command")
	root.PersistentFlags().Bool("json", false, "Print JSON (the default when the output is not a terminal)")
	root.PersistentFlags().String("fields", "", "Print only these JSON `keys`, comma-separated (implies --json)")
	root.Flags().BoolP("version", "v", false, "Show the version")

	root.AddGroup(
		&cobra.Group{ID: groupAgent, Title: "Agent commands (run them where the agent runs):"},
		&cobra.Group{ID: groupSignIn, Title: "Sign in (once per device or machine):"},
		&cobra.Group{ID: groupStart, Title: "Start agents (a signed-in device, or ONECLI_AUTH_KEY):"},
		&cobra.Group{ID: groupManage, Title: "Manage OneCLI (a person, signed in with onecli login):"},
		&cobra.Group{ID: groupOther, Title: "Other commands:"},
	)
	inGroup(groupAgent, root,
		newRequestCmd(f), newConnectCmd(f), newStatusCmd(f), newServicesCmd(f), newCheckCmd(f),
		newExecCmd(f), newDisconnectCmd(f),
	)
	inGroup(groupSignIn, root, newLoginCmd(f), newSignupCmd(f), newWaitCmd(f), newLogoutCmd(f), newWhoamiCmd(f))
	inGroup(groupStart, root, newRunCmd(f), newSessionsCmd(f))
	inGroup(groupManage, root,
		newVaultsCmd(f), newMachinesCmd(f), newDevicesCmd(f), newKeysCmd(f),
	)
	inGroup(groupOther, root, newConfigCmd(f), newVersionCmd(f), newUpdateCmd(f))

	// No `onecli completion`: it only set up Tab for a person's shell, and
	// every command in the list is one more line an agent reads. Cobra adds
	// the command by itself unless told not to.
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetHelpCommand(newHelpCmd())
	root.SetHelpCommandGroupID(groupOther)
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		// "onecli identities --help" finds the root with an unknown word:
		// say so, never print the root's help as if the word were known.
		if cmd.HasAvailableSubCommands() {
			if err := noSuchCommand(cmd, cmd.Flags().Args()); err != nil {
				f.helpErr = err
				return
			}
		}
		_, _ = cmd.OutOrStdout().Write([]byte(renderHelp(cmd, f.Streams.OutStyle())))
	})
	return root
}

// inGroup adds cmds to parent under one help group.
func inGroup(group string, parent *cobra.Command, cmds ...*cobra.Command) {
	for _, c := range cmds {
		c.GroupID = group
		parent.AddCommand(c)
	}
}

// prepare runs before every command: it reads the output flags, with
// defaultMode when --json is not given, and checks the flags cobra checks
// later, so a missing one is a USAGE_ERROR like any other bad command line.
func (f *Factory) prepare(cmd *cobra.Command, defaultMode output.Mode) error {
	if err := f.applyOutputFlags(cmd, defaultMode); err != nil {
		return err
	}
	if err := cmd.ValidateRequiredFlags(); err != nil {
		return usageErr(cmd, err.Error())
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		return usageErr(cmd, err.Error())
	}
	if err := f.checkCredentialsDir(cmd); err != nil {
		return err
	}
	f.remindOfSignup(cmd)
	f.startUpdateCheck(cmd)
	f.startCARefresh(cmd)
	return nil
}

// checkCredentialsDir refuses a command whose ONECLI_CREDENTIALS_DIR names
// no folder it can use. Found later, that folder reads as one with no
// sign-in in it, and the next step would be to sign in, which cannot store
// a key there either. The commands that use no sign-in go on: help among
// them, which explains the variable, and an agent's own with the session it
// holds. The agent gets the variable from the app that started it, and may
// run where the folder cannot be made.
func (f *Factory) checkCredentialsDir(cmd *cobra.Command) error {
	if !config.CredentialsDirNamed() {
		return nil
	}
	switch topCommand(cmd).GroupID {
	case "", groupOther: // "" is onecli alone, and a shell's completion request
		return nil
	case groupAgent:
		vault, _ := cmd.Flags().GetString("vault") // "" for a command with no such flag
		if way, err := f.sessionWayFor(vault); err == nil && way != waySignIn {
			return nil
		}
	}
	if _, err := config.CredentialsDir(); err != nil {
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error, cause: err, msg: err.Error(),
			action: "set " + config.CredentialsDirVar + " to the absolute path of a folder you can write to, or unset it to use your own sign-in"}
	}
	return nil
}

// applyOutputFlags reads --json and --fields into how answers are written.
func (f *Factory) applyOutputFlags(cmd *cobra.Command, defaultMode output.Mode) error {
	mode := defaultMode
	if fl := cmd.Flags().Lookup("json"); fl != nil && fl.Changed {
		mode = output.ModeText
		if fl.Value.String() == "true" {
			mode = output.ModeJSON
		}
	}
	var fields []string
	if fl := cmd.Flags().Lookup("fields"); fl != nil && fl.Changed {
		if fields = output.ParseFields(fl.Value.String()); len(fields) == 0 {
			return usageErr(cmd, "--fields needs at least one key, for example --fields id,name")
		}
	}
	f.setPrinter(mode, fields)
	f.outputSet = true
	return nil
}

// showHelp is the run of a command that only groups others.
func showHelp(cmd *cobra.Command, _ []string) error { return cmd.Help() }

// noSuchCommand refuses an argument to a command that only groups others,
// suggesting the command meant.
func noSuchCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := "unknown command " + shownWord(args[0]) + " for \"" + cmd.CommandPath() + "\""
	action := "see '" + cmd.CommandPath() + " --help'"
	if cmd.SuggestionsMinimumDistance <= 0 {
		cmd.SuggestionsMinimumDistance = 2
	}
	if s := cmd.SuggestionsFor(args[0]); len(s) > 0 {
		action = "did you mean '" + cmd.CommandPath() + " " + s[0] + "'? " + action
	}
	return &cliError{code: exitcode.CodeUsage, exit: exitcode.Error, msg: msg, action: action}
}

// newGroupCmd is a command that only groups others: alone, it shows its
// help; with an unknown word, it says so.
func newGroupCmd(use, short string, subs ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{Use: use, Short: short, Args: noSuchCommand, RunE: showHelp}
	c.AddCommand(subs...)
	return c
}

// exactArgs returns an Args check that wants exactly the named positional
// arguments, and says which is missing.
func exactArgs(names ...string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, got []string) error {
		switch {
		case len(got) < len(names):
			return usageErr(cmd, "missing "+strings.Join(names[len(got):], " ")+": "+cmd.UseLine())
		case len(got) > len(names):
			return usageErr(cmd, "unexpected argument "+shownWord(got[len(names)])+": "+cmd.UseLine())
		}
		return nil
	}
}

// optionalArg returns an Args check that takes at most one argument.
func optionalArg(name string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, got []string) error {
		if len(got) > 1 {
			return usageErr(cmd, "unexpected argument "+shownWord(got[1])+": only one "+name+" is taken")
		}
		return nil
	}
}

// plainWordRE is a word an error may repeat: short and plain, like a
// command or a name. Tokens and keys are longer, or mixed case.
var plainWordRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,23}$`)

// shownWord quotes an argument for an error, unless it might be a secret
// pasted in the wrong place: errors reach logs and agent transcripts.
func shownWord(arg string) string {
	if plainWordRE.MatchString(arg) {
		return `"` + arg + `"`
	}
	return "(not shown)"
}

// flagNameRE is a flag as typed: --name or -n.
var flagNameRE = regexp.MustCompile(`^--?[a-z][a-z0-9-]*$`)

// quotedRE is a quoted word in a flag parser's error.
var quotedRE = regexp.MustCompile(`"[^"]*"`)

// hideArgs takes out of a flag parser's error any value that may be a
// secret: the parser repeats a bad value (`invalid argument "..." for
// "--timeout"`) and a bad flag as it was typed. Flag names and plain words
// stay, so the error still says what was wrong.
func hideArgs(msg string, args []string) string {
	msg = quotedRE.ReplaceAllStringFunc(msg, func(q string) string {
		word := q[1 : len(q)-1]
		if plainWordRE.MatchString(word) || flagNameRE.MatchString(word) {
			return q
		}
		return "(not shown)"
	})
	for _, arg := range args {
		if len(arg) < 2 || arg == "--" || plainWordRE.MatchString(arg) || flagNameRE.MatchString(arg) {
			continue
		}
		if name, _, ok := strings.Cut(arg, "="); ok && flagNameRE.MatchString(name) {
			// --flag=value: the name may stay, the value may not.
			msg = strings.ReplaceAll(msg, arg, name+"=(not shown)")
			continue
		}
		msg = strings.ReplaceAll(msg, arg, "(not shown)")
	}
	return msg
}
