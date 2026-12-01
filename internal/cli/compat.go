package cli

import (
	"errors"
	"net/http"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// The hidden commands that keep old command lines working.
//
// `manager …` and `auth …` are the names from before 3.3: the skill the
// server serves, the install script and old docs still use them. They take
// the same flags, print the same JSON (always JSON, as in 3.2), and say on
// stderr what replaced them. They go in 4.0.
//
// The 2.x commands are gone: each name answers REMOVED with where to go.

// replacedBy is the annotation that names the command replacing an alias.
const replacedBy = "replaced-by"

func addCompatCmds(f *Factory, root *cobra.Command) {
	root.AddCommand(newManagerCmd(f), newAuthCmd(f))
	for _, r := range removedCommands {
		root.AddCommand(newRemovedCmd(r.name, r.instead))
	}
	// 2.x subcommands of a group that lives on with new subcommands.
	for _, c := range root.Commands() {
		if c.Name() == "agents" {
			for _, name := range removedAgentSubcommands {
				c.AddCommand(newRemovedCmd(name, "agents are managed per vault now: see 'onecli agents --help'"))
			}
		}
	}
}

// compatGroup is a hidden group whose commands print JSON by default, as
// in 3.2, and warn that they are deprecated.
func compatGroup(f *Factory, use string, subs ...*cobra.Command) *cobra.Command {
	cmd := newGroupCmd(use, "Deprecated: the names from before 3.3", subs...)
	cmd.Hidden = true
	cmd.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if err := f.prepare(cmd, output.ModeJSON); err != nil {
			return err
		}
		if next := cmd.Annotations[replacedBy]; next != "" {
			f.Printer().Warn("'" + cmd.CommandPath() + "' is deprecated and will be removed in 4.0: use '" + next + "'")
		}
		// 3.2 refused an empty value for these, before anything else.
		return refuseEmpty(cmd, "vault", "id", "name", "provider")
	}
	return cmd
}

// compatCmd is one alias, with the command that replaced it.
func compatCmd(use, next string, run func(cmd *cobra.Command) error) *cobra.Command {
	return &cobra.Command{
		Use:         use,
		Short:       "Deprecated: use '" + next + "'",
		Annotations: map[string]string{replacedBy: next},
		Args:        exactArgs(),
		RunE:        func(cmd *cobra.Command, _ []string) error { return run(cmd) },
	}
}

func newManagerCmd(f *Factory) *cobra.Command {
	return compatGroup(f, "manager",
		compatGroup(f, "vaults", managerVaultsList(f)),
		compatGroup(f, "agents", managerAgentsList(f), managerAgentsDisconnect(f)),
		compatGroup(f, "tokens", managerTokensCreate(f), managerTokensList(f), managerTokensRevoke(f)),
	)
}

func managerVaultsList(f *Factory) *cobra.Command {
	var quiet string
	cmd := compatCmd("list", "onecli vaults list", func(cmd *cobra.Command) error {
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		vaults, err := client.Vaults(cmd.Context())
		if err != nil {
			return ownerFail(err)
		}
		return f.print(mapRows(vaults, toVaultOut), vaultsTable, quiet)
	})
	addQuietFlag(cmd, &quiet)
	return cmd
}

func managerAgentsList(f *Factory) *cobra.Command {
	var quiet, vault string
	var mine bool
	cmd := compatCmd("list", "onecli agents list", func(cmd *cobra.Command) error {
		q := map[string][]string{}
		if vault != "" {
			if err := checkID(vault); err != nil {
				return err
			}
			q["vault"] = []string{vault}
		}
		if mine {
			q["createdBy"] = []string{"me"}
		}
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		agents, err := client.Agents(cmd.Context(), q)
		if err != nil {
			return ownerFail(err)
		}
		return f.print(mapRows(agents, toAgentOut), agentsTable, quiet)
	})
	cmd.Flags().StringVar(&vault, "vault", "", "Only agents on this vault id")
	cmd.Flags().BoolVar(&mine, "mine", false, "Only agents made by your key")
	addQuietFlag(cmd, &quiet)
	return cmd
}

// managerDelete is a 3.2 delete: no question asked, as in 3.2.
func (f *Factory) managerDelete(path, id string, dryRun bool, quiet string, del func(*api.Client) error) error {
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would remove the resource", map[string]any{"method": "DELETE", "path": path})
	}
	if err := del(client); err != nil {
		return ownerFail(err)
	}
	return f.print(deletedOut{ID: id, Deleted: true}, deletedView("Deleted"), quiet)
}

func managerAgentsDisconnect(f *Factory) *cobra.Command {
	var quiet, id string
	var dryRun bool
	cmd := compatCmd("disconnect", "onecli agents disconnect <agent>", func(cmd *cobra.Command) error {
		if err := checkID(id); err != nil {
			return err
		}
		return f.managerDelete("/v2/agents/"+id, id, dryRun, quiet, func(c *api.Client) error {
			return c.DisconnectAgent(cmd.Context(), id)
		})
	})
	cmd.Flags().StringVar(&id, "id", "", "Agent id")
	_ = cmd.MarkFlagRequired("id")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without disconnecting")
	addQuietFlag(cmd, &quiet)
	return cmd
}

func managerTokensCreate(f *Factory) *cobra.Command {
	o := &tokenOptions{}
	var quiet string
	cmd := compatCmd("create", "onecli tokens create", func(cmd *cobra.Command) error {
		res, err := f.createToken(cmd.Context(), o, false)
		if err != nil || res == nil {
			return err
		}
		return f.print(*res, createdTokenView, quiet)
	})
	addTokenFlags(cmd, o, "Vault id")
	addQuietFlag(cmd, &quiet)
	return cmd
}

func managerTokensList(f *Factory) *cobra.Command {
	var quiet, vault string
	cmd := compatCmd("list", "onecli tokens list", func(cmd *cobra.Command) error {
		if err := checkID(vault); err != nil {
			return err
		}
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		tokens, err := client.ConnectTokens(cmd.Context(), vault)
		if err != nil {
			return ownerFail(err)
		}
		return f.print(mapRows(tokens, toTokenOut), tokensTable, quiet)
	})
	cmd.Flags().StringVar(&vault, "vault", "", "Vault id")
	_ = cmd.MarkFlagRequired("vault")
	addQuietFlag(cmd, &quiet)
	return cmd
}

func managerTokensRevoke(f *Factory) *cobra.Command {
	var quiet, vault, id string
	var dryRun bool
	cmd := compatCmd("revoke", "onecli tokens revoke <token> --vault <vault>", func(cmd *cobra.Command) error {
		if err := checkIDs(vault, id); err != nil {
			return err
		}
		path := "/v2/vaults/" + vault + "/connect-tokens/" + id
		return f.managerDelete(path, id, dryRun, quiet, func(c *api.Client) error {
			return c.RevokeConnectToken(cmd.Context(), vault, id)
		})
	})
	cmd.Flags().StringVar(&vault, "vault", "", "Vault id")
	_ = cmd.MarkFlagRequired("vault")
	cmd.Flags().StringVar(&id, "id", "", "Token id")
	_ = cmd.MarkFlagRequired("id")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview without revoking")
	addQuietFlag(cmd, &quiet)
	return cmd
}

func newAuthCmd(f *Factory) *cobra.Command {
	update := newRemovedCmd("update", "change your name in the dashboard, in Settings")
	return compatGroup(f, "auth",
		authLogin(f), authLogout(f), authStatus(f), authAPIKey(f), authRegenerate(f), update)
}

func authLogin(f *Factory) *cobra.Command {
	o := &loginOptions{f: f}
	var browser bool
	cmd := compatCmd("login", "onecli login", func(cmd *cobra.Command) error {
		if browser {
			if o.APIKey != "" {
				return validationErr("use --browser or --api-key, not both")
			}
			if o.Timeout <= 0 {
				return validationErr("--timeout must be positive")
			}
			return o.run(cmd.Context())
		}
		if o.NoOpen {
			return validationErr("--no-open needs --browser")
		}
		if !cmd.Flags().Changed("api-key") {
			// 3.2 read the key from standard input when none was given:
			// one line, so nothing after it is taken from a pipe.
			key, err := f.readKey()
			if err != nil {
				return err
			}
			o.APIKey = key
		}
		if o.APIKey == "" {
			return validationErr("no API key provided")
		}
		if validate.APIKey(o.APIKey) != nil {
			return validationErr("invalid API key: a OneCLI key starts with oc_")
		}
		res, err := storeVerifiedKey(cmd.Context(), f.APIHost(), o.APIKey, "")
		if err != nil {
			return err
		}
		return f.Printer().Print(res, loginView)
	})
	fl := cmd.Flags()
	fl.StringVar(&o.APIKey, "api-key", "", "API key to store (oc_...)")
	fl.BoolVar(&browser, "browser", false, "Sign in in a browser")
	fl.BoolVar(&o.NoOpen, "no-open", false, "With --browser: print the link only")
	fl.DurationVar(&o.Timeout, "timeout", loginTimeout, "With --browser: how long to wait")
	return cmd
}

func authLogout(f *Factory) *cobra.Command {
	return compatCmd("logout", "onecli logout", func(*cobra.Command) error {
		return f.logout()
	})
}

// authStatusResult is the 3.2 `auth status` answer. Scripts read its email.
type authStatusResult struct {
	Authenticated bool   `json:"authenticated"`
	Email         string `json:"email,omitempty"`
	Name          string `json:"name,omitempty"`
}

func authStatus(f *Factory) *cobra.Command {
	return compatCmd("status", "onecli whoami", func(cmd *cobra.Command) error {
		// As in 3.2, with no key the server decides.
		me, err := api.New(f.APIHost(), f.PersonKey()).WhoAmI(cmd.Context())
		if err != nil {
			return ownerFail(err)
		}
		res := authStatusResult{Authenticated: true, Email: me.User.Email}
		if me.User.Name != nil {
			res.Name = *me.User.Name
		}
		return f.Printer().Print(res, output.Message(func(r authStatusResult, st output.Style) string {
			return st.Success("Signed in as "+r.Email) + "\n"
		}))
	})
}

// authKeysResult is the 3.2 `auth api-key` answer: never a key's value.
type authKeysResult struct {
	Keys    []api.Key `json:"keys"`
	MakeKey string    `json:"makeKey"`
}

func authAPIKey(f *Factory) *cobra.Command {
	return compatCmd("api-key", "onecli keys list", func(cmd *cobra.Command) error {
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		// /v2/keys only: the route servers before 3.0 had sent the key
		// itself back, and this CLI never prints a stored credential.
		keys, err := client.Keys(cmd.Context())
		if err != nil {
			return ownerFail(err)
		}
		return f.Printer().Print(authKeysResult{
			Keys:    keys,
			MakeKey: "A key's value is shown once, when it is made. To use a new key: " + makeKeyAction + ". To cut off a key: onecli keys revoke <id>.",
		}, output.Message(func(r authKeysResult, _ output.Style) string {
			return plural(len(r.Keys), "key") + ": see them with 'onecli keys list'\n"
		}))
	})
}

type revokedResult struct {
	Revoked string `json:"revoked"`
}

func authRegenerate(f *Factory) *cobra.Command {
	var revoke string
	var dryRun bool
	cmd := compatCmd("regenerate-api-key", "onecli keys revoke <key>", func(cmd *cobra.Command) error {
		if revoke == "" {
			// 3.2 on a 3.0 server: a key cannot make a key.
			return &cliError{code: exitcode.CodeForbidden, exit: exitcode.Forbidden,
				msg:    "this server makes a key only for a signed-in person, never for a key, so the CLI cannot make one",
				action: makeKeyAction + ". To cut off a key: onecli keys revoke <id>"}
		}
		if err := checkID(revoke); err != nil {
			return err
		}
		if dryRun {
			return f.Printer().DryRun("Would revoke key "+revoke, map[string]string{"revoke": revoke})
		}
		client, err := f.ownerClient()
		if err != nil {
			return err
		}
		if err := client.RevokeKey(cmd.Context(), revoke); err != nil {
			if api.IsStatus(err, http.StatusNotFound) {
				if _, listErr := client.Keys(cmd.Context()); errors.Is(listErr, api.ErrKeysUnsupported) {
					return ownerFail(listErr)
				}
			}
			return ownerFail(err)
		}
		return f.Printer().Print(revokedResult{Revoked: revoke}, output.Message(func(r revokedResult, st output.Style) string {
			return st.Success("Revoked key "+r.Revoked) + "\n"
		}))
	})
	cmd.Flags().StringVar(&revoke, "revoke", "", "Revoke this key id")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Validate the request without executing it")
	return cmd
}

// removedCommand is a 2.x command and where its work is done now.
type removedCommand struct{ name, instead string }

var removedCommands = []removedCommand{
	{"secrets", "keys live in vaults now: 'onecli vaults items --help'"},
	{"apps", "apps are connected on the vault's page in the dashboard; see them with 'onecli vaults items list --vault <vault>'"},
	{"projects", "projects are vaults now: 'onecli vaults --help'"},
	{"org", "see 'onecli vaults --help', and the dashboard for organization settings"},
	{"policy", "what agents may do is set per item, on the vault's page in the dashboard"},
	{"rules", "what agents may do is set per item, on the vault's page in the dashboard"},
	{"counts", "'onecli vaults list' shows each vault's items and agents"},
	{"migrate", "move to OneCLI Cloud from the dashboard"},
}

// removedAgentSubcommands are the 2.x `agents` subcommands with no 3.3 twin.
var removedAgentSubcommands = []string{
	"get-default", "set-default", "create", "delete", "regenerate-token", "secrets",
	"set-secrets", "set-secret-mode", "granular-access", "connections", "grants", "credentials",
}

// newRemovedCmd is a hidden command that only says where its work went.
// It takes any arguments and flags, so an old script gets this answer and
// not a usage error.
func newRemovedCmd(name, instead string) *cobra.Command {
	return &cobra.Command{
		Use:                name,
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return &cliError{code: exitcode.CodeRemoved, exit: exitcode.Error,
				msg:    "'" + cmd.CommandPath() + "' was removed in OneCLI CLI 3.3",
				action: instead + ". For a OneCLI 2.x server, install CLI 3.2: curl -fsSL https://onecli.sh/cli/install | ONECLI_VERSION=3.2.0 sh"}
		},
	}
}
