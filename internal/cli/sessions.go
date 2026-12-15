package cli

import (
	"errors"
	"net/url"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/spf13/cobra"
)

var sessionsTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Services", Key: "service_count"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Started by", Key: "started_by.by"},
	output.Column{Title: "Ends", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No agent sessions. Start one: onecli sessions create --vault <vault> --services all")

var sessionDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_name"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Runtime", Key: "runtime"},
	output.Column{Title: "Provider", Key: "provider"},
	output.Column{Title: "Started via", Key: "started_by.via"},
	output.Column{Title: "Started by", Key: "started_by.by"},
	output.Column{Title: "Its person", Key: "started_by.person"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Ends", Key: "expires_at", Time: true},
	output.Column{Title: "Ended", Key: "ended_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Footer(func(v any, st output.Style) string {
	r, _ := v.(sessionOut)
	paused := ""
	if r.Status == sessionPaused {
		paused = st.Yellow("Paused: "+pausedWords(r.StartedBy)) + "\n"
	}
	return paused + sessionServicesFooter(r, st)
})

// sessionSourceKind is the kind of an entry of a session's services that
// is a paired password manager, not a service of the vault. Its app is
// the password manager's provider.
const sessionSourceKind = "source"

// sessionServicesFooter lists what a session was given: its services,
// then, apart, the password managers it may read from.
func sessionServicesFooter(r sessionOut, st output.Style) string {
	var services, sources strings.Builder
	for _, sv := range r.Services {
		if sv.Kind != sessionSourceKind {
			services.WriteString("  " + output.Clean(sv.Name) + " " + st.Dim("("+sv.ID+", "+sv.Kind+")") + "\n")
			continue
		}
		provider := ""
		if sv.App != nil {
			provider = ", " + output.Clean(*sv.App)
		}
		sources.WriteString("  " + output.Clean(sv.Name) + " " + st.Dim("("+sv.ID+provider+")") + "\n")
	}
	out := st.Dim("It can use no service: its calls go out with no credential.") + "\n"
	if services.Len() > 0 {
		out = st.Bold("Services") + "\n" + services.String()
	}
	if sources.Len() > 0 {
		out += "\n" + st.Bold("Password managers") + "\n" + sources.String()
	}
	return out
}

// sessionPaused is the status of a session that is not over and whose
// token does not work now: what started it cannot use the vault now. The
// others are live, expired and ended.
const sessionPaused = "paused"

// pausedWords says to a person why a session is paused. The session's own
// answer gives every starter one reason, so an agent cannot learn what
// started it: the reason is read here from the starter, in the dashboard's
// words. A machine that is paused pauses its sessions. Else the person
// behind the session (its starter, or its device's person) can no longer
// use the vault.
func pausedWords(by *sessionStarterOut) string {
	if by != nil && by.Identity != nil && by.Identity.Paused {
		return output.Clean(by.Identity.Name) + " is paused. It works again when it is turned on."
	}
	who := "the person who started it"
	if by != nil && by.Person != nil && *by.Person != "" {
		who = output.Clean(*by.Person)
	}
	return who + " can no longer use this vault. It works again when they can."
}

// sessionStatuses are the values of `sessions list --status`.
var sessionStatuses = []string{"live", "ended", "all"}

func newSessionsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("sessions", "Manage agent sessions")
	cmd.Long = `Start, see, change and end agent sessions. An agent session is a token
for chosen services of one vault, with an end date. Its agent holds only
the token.

A session lives until its end date, or until someone ends it. An ended
session never comes back: start a new one. While it lives you can rename
it, move its end date, and add or remove services. Its agent cannot ask
for more: it tells its person.

A session is started by an identity (a device signed in with 'onecli
login', or the machine an auth key is of) or by a person's API
key. An auth key sees, changes and ends the sessions its machine started,
and no others.`
	cmd.Example = `  onecli sessions create --vault Production --services github,Stripe --for 7d
  onecli sessions list --vault Production
  onecli sessions services add <session> github
  onecli sessions end <session>`
	cmd.AddCommand(
		newSessionsListCmd(f),
		newSessionsGetCmd(f),
		newSessionsCreateCmd(f),
		newSessionsRenameCmd(f),
		newSessionsExtendCmd(f),
		newSessionServicesCmd(f),
		newSessionsEndCmd(f),
	)
	return cmd
}

func newSessionsListCmd(f *Factory) *cobra.Command {
	var vault, status, service, identity string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List agent sessions on your vaults",
		Long: "List the agent sessions on the vaults you can use: the ones that are not\n" +
			"over, unless --status says otherwise. A sign-in that holds an auth key\n" +
			"alone lists the sessions its machine started. A status of paused is not\n" +
			"over: what started the session cannot use its vault now (its identity is\n" +
			"paused, or its person can no longer use the vault), and its token works\n" +
			"again when it can. --status ended lists the ones that are over: ended by\n" +
			"someone, or past their end date (their status reads expired).\n" +
			"They stay listed for 30 days. --service keeps the sessions that were\n" +
			"given one service, named by its id (see 'onecli vaults services list').\n" +
			"--identity keeps the sessions one identity started, a device or a\n" +
			"machine, named by its id (see 'onecli devices list', 'onecli machines list').\n" + vaultArgHelp,
		Example: `  onecli sessions list
  onecli sessions list --vault Production
  onecli sessions list --service <service-id> --status all
  onecli sessions list --identity <identity-id>
  onecli sessions list --status ended --fields id,name,ended_at`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			q := url.Values{}
			switch status {
			case "live", "ended":
				q.Set("status", status)
			case "all":
			default:
				return validationErr("invalid --status: use " + strings.Join(sessionStatuses, ", "))
			}
			if cmd.Flags().Changed("service") {
				if err := checkID(service); err != nil {
					return validationErr("invalid --service: give a service's id")
				}
				q.Set("service", service)
			}
			if cmd.Flags().Changed("identity") {
				if err := checkID(identity); err != nil {
					return validationErr("invalid --identity: give an identity's id")
				}
				q.Set("identity", identity)
			}
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			if vault != "" {
				id, err := resolveVaultID(cmd.Context(), client, vault)
				if err != nil {
					return err
				}
				q.Set("vault", id)
			}
			sessions, err := client.Sessions(cmd.Context(), q)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(sessions, toSessionOut), sessionsTable)
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "Only sessions on this `vault` (id, name or slug)")
	cmd.Flags().StringVar(&service, "service", "", "Only sessions that were given this service (its `id`)")
	cmd.Flags().StringVar(&identity, "identity", "", "Only sessions this identity started (its `id`)")
	cmd.Flags().StringVar(&status, "status", "live", "Which sessions: live (not over: live or paused), ended (over, for any reason) or all")
	_ = cmd.RegisterFlagCompletionFunc("status", cobra.FixedCompletions(sessionStatuses, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

func newSessionsGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "get <session>",
		Short:   "Show one agent session",
		Long:    "Show one agent session: its vault, its services, who started it and when\nit ends. Never its token.",
		Example: `  onecli sessions get <session>`,
		Args:    exactArgs("<session>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			s, err := client.Session(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toSessionOut(s), sessionDetail)
		},
	}
}

// createSessionOptions are `sessions create`.
type createSessionOptions struct {
	f *Factory

	Vault    string
	Services []string
	Sources  []string
	Life     lifeFlags
	Name     string
	Kind     string
	Provider string
	DryRun   bool
}

// startedSessionView shows the token once, with how to use it.
var startedSessionView = output.Message(startedSessionText)

// startedSessionText is the view's text. The token is in it once. The
// lines to paste never hold it: each reads it from the terminal, so it
// stays out of the shell's history and the process list. They name the
// API unquoted, so they are given only for an address that is plain
// enough for a shell (sessionenv.ValidAPIHost). Any other address is
// said, never put in a line to run.
func startedSessionText(s startedSessionOut, st output.Style) string {
	var b strings.Builder
	ends := "until someone ends it"
	if s.ExpiresAt != nil {
		ends = "until " + *s.ExpiresAt
	}
	b.WriteString(st.Success("Started agent session "+quote(output.Clean(s.Name))+" ("+s.ID+") on vault "+s.VaultID) +
		st.Dim(", "+sessionCanUse(s.sessionOut)+", "+ends) + "\n")
	if line := sourcesLine(sessionSources(s.Services)); line != "" {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	api := output.Clean(s.API)
	b.WriteString("Its token, shown only now:\n  " + st.Cyan(s.Token) + "\n\n")
	if sessionenv.ValidAPIHost(api) {
		apiVar := sessionenv.APIHostVar + "=" + api
		b.WriteString("In a sandbox or a server with no onecli, run this there, then paste the token:\n")
		b.WriteString("  " + st.Cyan("export "+apiVar+"; read -r "+sessionenv.TokenVar+" && export "+sessionenv.TokenVar) + "\n")
		b.WriteString("Then run this there once:\n")
		b.WriteString("  " + st.Cyan(sessionenv.SetupCommand) + "\n\n")
		b.WriteString("Where onecli is installed, connect it instead:\n")
		b.WriteString("  " + st.Cyan(apiVar+" onecli connect --token -") + st.Dim("   (reads the token from standard input)") + "\n\n")
	} else {
		b.WriteString("Where the agent runs, set " + sessionenv.TokenVar + " to it, and " +
			sessionenv.APIHostVar + " to the API that issued it: " + quote(api) + "\n\n")
	}
	b.WriteString(st.Dim("Anyone who holds the token can use the session's services until it ends.") + "\n")
	return b.String()
}

func newSessionsCreateCmd(f *Factory) *cobra.Command {
	o := &createSessionOptions{f: f}
	cmd := &cobra.Command{
		Use:   "create --services <services> [--vault <vault>]",
		Short: "Start an agent session and print its token once",
		Long: `Start an agent session for another place (a sandbox, a server, a
teammate's agent) and print its token. The token is shown this once and
never again: only its hash is kept. It is the one secret this CLI prints.

--services says what the session can use, and there is no default:
  --services all              every service the vault has now
  --services github,Stripe    these ones

A service added to the vault later is not in the session until you add it
with 'onecli sessions services add'.

The session lasts one hour unless --for or --no-expiry says otherwise.
Running the command twice starts two sessions.

The vault is the one --vault names, else ONECLI_VAULT, else the nearest
.onecli.json, else the default from 'onecli vaults use', else the only
vault the sign-in reaches. With several and none named, a person at a
terminal picks one. Anyone else gets them listed and nothing starts.
` + vaultArgHelp + "\n" + serviceArgHelp,
		Example: `  onecli sessions create --services all
  onecli sessions create --vault Production --services all
  onecli sessions create --vault Production --services github,Stripe --for 7d
  onecli sessions create --vault Production --services github \
    --sources bitwarden
  onecli sessions create --vault Production --services <service> \
    --name "Release bot" --no-expiry

  # Only the token, for a script
  onecli sessions create --vault Production --services all --fields token`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseEmpty(cmd, "vault", "services", "for", "name", "kind", "provider"); err != nil {
				return err
			}
			return o.run(cmd)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&o.Vault, "vault", "", "The `vault` the session is on (id, name or slug)")
	fl.StringSliceVar(&o.Services, "services", nil, "The `services` it can use, comma-separated, or the word all")
	_ = cmd.MarkFlagRequired("services")
	fl.StringSliceVar(&o.Sources, "sources", nil, sourcesFlagHelp)
	addLifeFlags(cmd, &o.Life, "")
	fl.StringVar(&o.Name, "name", "", "The session's `name` (unset: the server picks one)")
	fl.StringVar(&o.Kind, "kind", "", "Which `kind` of agent uses it: claude, codex, cursor, hermes, jcode, opencode, openclaw")
	fl.StringVar(&o.Provider, "provider", "", "A `label` for where it runs, such as a sandbox provider")
	addDryRunFlag(cmd, &o.DryRun)
	return cmd
}

func (o *createSessionOptions) run(cmd *cobra.Command) error {
	f, ctx := o.f, cmd.Context()
	if err := checkSessionName(o.Name); err != nil {
		return err
	}
	if err := checkLabel("kind", o.Kind); err != nil {
		return err
	}
	if err := checkLabel("provider", o.Provider); err != nil {
		return err
	}
	life, err := o.Life.read()
	if err != nil {
		return err
	}
	client, err := f.starterClient()
	if err != nil {
		return err
	}
	vault, folder, err := f.chooseVault(ctx, client, o.Vault)
	if err != nil {
		return err
	}
	f.Printer().Stderr(usingVault(vault.Name, folder))
	vaultID := vault.ID
	in := api.NewSession{VaultID: vaultID, Services: api.AllServices, Name: o.Name, Kind: o.Kind, Provider: o.Provider}
	if len(o.Services) != 1 || o.Services[0] != api.AllServices {
		if in.Services, err = resolveServiceIDs(ctx, client, vaultID, o.Services); err != nil {
			return err
		}
	}
	if in.SourceIDs, _, err = resolveSourceIDs(ctx, client, vaultID, o.Sources); err != nil {
		return err
	}
	life.apply(&in.ExpiresIn, &in.NoExpiry)
	if o.DryRun {
		return f.Printer().DryRun("Would start an agent session and print its token once",
			map[string]any{"method": "POST", "path": "/v2/agent-sessions", "body": in})
	}
	got, err := client.StartSession(ctx, in)
	if err != nil {
		return namedSessionFail(err)
	}
	if !sessionenv.ValidToken(got.Token) {
		return validationErr("the server's answer had no agent session token")
	}
	return f.Printer().Print(startedSessionOut{sessionOut: toSessionOut(got.AgentSession), Token: got.Token,
		Gateway: got.Gateway.Scheme + "://" + got.Gateway.Address, API: f.APIHost()}, startedSessionView)
}

// changedSession is how a renamed or extended session reads.
func changedSession(what func(sessionOut) string) output.View {
	return output.Message(func(r sessionOut, st output.Style) string {
		return st.Success(what(r)) + "\n"
	})
}

// changeSession sends one change to a live session and prints it after.
func changeSession(cmd *cobra.Command, f *Factory, id string, change api.SessionChange, dryRun bool, view output.View) error {
	client, err := f.readerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would change the agent session", map[string]any{
			"method": "PATCH", "path": "/v2/agent-sessions/" + id, "body": change})
	}
	s, err := client.ChangeSession(cmd.Context(), id, change)
	if err != nil {
		return liveOnly(ownerFail(err))
	}
	return f.Printer().Print(toSessionOut(s), view)
}

// liveOnly adds the next step to the refusal of a change to a session
// that is no longer live.
func liveOnly(err error) error {
	if ce, ok := errors.AsType[*cliError](err); ok && ce.code == exitcode.CodeConflict && ce.action == "" {
		ce.action = "an ended session never comes back: start a new one with 'onecli sessions create'"
	}
	return err
}

func newSessionsRenameCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "rename <session> --name <name>",
		Short:   "Rename an agent session",
		Example: `  onecli sessions rename <session> --name "Release bot"`,
		Args:    exactArgs("<session>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			if name == "" {
				return validationErr("--name must not be empty")
			}
			if err := checkSessionName(name); err != nil {
				return err
			}
			return changeSession(cmd, f, args[0], api.SessionChange{Name: name}, dryRun,
				changedSession(func(r sessionOut) string { return "Renamed agent session " + r.ID + " to " + quote(r.Name) }))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The session's new `name` (1 to 64 characters)")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newSessionsExtendCmd(f *Factory) *cobra.Command {
	var life lifeFlags
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "extend <session> (--for <long> | --no-expiry)",
		Short: "Move an agent session's end date",
		Long: `Move a live agent session's end date: --for counts from now, so it can
shorten a session as well as lengthen it. An ended or expired session
cannot be extended: start a new one.`,
		Example: `  onecli sessions extend <session> --for 7d
  onecli sessions extend <session> --no-expiry`,
		Args: exactArgs("<session>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			l, err := life.read()
			if err != nil {
				return err
			}
			var change api.SessionChange
			l.apply(&change.ExpiresIn, &change.NoExpiry)
			return changeSession(cmd, f, args[0], change, dryRun, changedSession(func(r sessionOut) string {
				if r.ExpiresAt == nil {
					return "Agent session " + r.ID + " now lasts until someone ends it"
				}
				return "Agent session " + r.ID + " now ends " + *r.ExpiresAt
			}))
		},
	}
	cmd.Flags().StringVar(&life.For, "for", "", "The session ends this `long` from now: 30m, 12h, 7d (5 minutes to 90 days)")
	cmd.Flags().BoolVar(&life.NoExpiry, "no-expiry", false, "The session lasts until someone ends it")
	cmd.MarkFlagsMutuallyExclusive("for", "no-expiry")
	cmd.MarkFlagsOneRequired("for", "no-expiry")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// sessionServiceChange is the answer to sessions services add and remove.
type sessionServiceChange struct {
	SessionID string `json:"session_id"`
	ServiceID string `json:"service_id"`
	// Source says the id is a paired password manager's, not a service's.
	Source  bool `json:"source"`
	Added   bool `json:"added"`
	Removed bool `json:"removed"`
}

// newSessionServicesCmd is `sessions services`, shaped like `vaults services`.
func newSessionServicesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("services", "Add services to an agent session, or take them away")
	cmd.Long = `Add a service of its vault to a live agent session, or take one away. The
change holds from the session's next call on. 'onecli sessions get' shows
what a session can use now.`
	cmd.Example = `  onecli sessions services add <session> github
  onecli sessions services remove <session> github`
	cmd.AddCommand(newSessionsServiceCmd(f, true), newSessionsServiceCmd(f, false))
	return cmd
}

// newSessionsServiceCmd is `sessions services add` (add) or
// `sessions services remove`.
func newSessionsServiceCmd(f *Factory, add bool) *cobra.Command {
	var dryRun bool
	use, short, method := "remove", "Take a service away from an agent session", "DELETE"
	long := "Take a service away from a live agent session: its next call for that\nservice goes out with no credential. A session may be left with none.\n"
	if add {
		use, short, method = "add", "Let an agent session use one more service", "PUT"
		long = "Let a live agent session use one more service of its vault, from its next\ncall on. Adding one it already has changes nothing.\n"
	}
	cmd := &cobra.Command{
		Use:   use + " <session> <service>",
		Short: short,
		Long: long + serviceArgHelp + "\n\nA paired password manager is given and taken away the same way: name it by\n" +
			"its id, its name or its provider (see 'onecli vaults get <vault>'). A word that\n" +
			"names both a service and a password manager is refused: use the id.",
		Example: "  onecli sessions services " + use + " <session> github\n" +
			"  onecli sessions services " + use + " <session> bitwarden\n" +
			"  onecli sessions services " + use + " <session> <service> --dry-run",
		Args: exactArgs("<session>", "<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			s, err := client.Session(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			sv, err := resolveServiceOrSource(cmd.Context(), client, s.VaultID, args[1], add)
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would change what the agent session can use", map[string]any{
					"method": method, "path": "/v2/agent-sessions/" + id + "/services/" + sv.ID})
			}
			if add {
				err = client.AddSessionService(cmd.Context(), id, sv.ID)
			} else {
				err = client.RemoveSessionService(cmd.Context(), id, sv.ID)
			}
			if err != nil {
				return liveOnly(ownerFail(err))
			}
			res := sessionServiceChange{SessionID: id, ServiceID: sv.ID, Source: sv.Source, Added: add, Removed: !add}
			return f.Printer().Print(res, output.Message(func(r sessionServiceChange, st output.Style) string {
				what := quote(output.Clean(sv.Name)) + " (" + r.ServiceID + ")"
				switch {
				case r.Source && r.Added:
					return st.Success("Agent session "+r.SessionID+" can now read from the password manager "+what) + "\n"
				case r.Source:
					return st.Success("Agent session "+r.SessionID+" can no longer read from the password manager "+what) + "\n"
				case r.Added:
					return st.Success("Agent session "+r.SessionID+" can now use "+what) + "\n"
				}
				return st.Success("Agent session "+r.SessionID+" can no longer use "+what) + "\n"
			}))
		},
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// endedOut is the answer to `sessions end`.
type endedOut struct {
	ID    string `json:"id"`
	Ended bool   `json:"ended"`
}

func newSessionsEndCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "end <session>",
		Short: "End an agent session",
		Long: `End an agent session: its token stops working at once, for good. An ended
session never comes back: start a new one with the same choices. To end
the session you run on, use 'onecli disconnect'.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli sessions end <session>
  onecli sessions end <session> --yes`,
		Args: exactArgs("<session>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would end the agent session", map[string]any{"method": "DELETE", "path": "/v2/agent-sessions/" + id})
			}
			if err := f.confirmNamed(yes, "End", "agent session", id, "Its token stops working at once, for good.", func() (string, error) {
				s, err := client.Session(cmd.Context(), id)
				return s.Name, err
			}); err != nil {
				return err
			}
			if err := client.EndSession(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(endedOut{ID: id, Ended: true}, output.Message(func(e endedOut, st output.Style) string {
				return st.Success("Ended agent session "+e.ID) + "\n"
			}))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
