package cli

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// identitiesLong says what an identity is, where a person meets the word.
const identitiesLong = `Manage the identities of a vault. An identity is what starts agent
sessions: a CI job, a server, a computer. It holds auth keys (oc_auth_...),
and an auth key does one thing: start agent sessions on the vaults its
identity reaches, and change and end the sessions it started. It manages
nothing.

There are two kinds:

  vault      made here, for one vault: 'onecli identities create'
  computer   a person's computer, made by 'onecli login' on it. It reaches
             the vaults its person can use. It is listed here, and paused
             or removed here, never made here.

An <identity> is its id. ` + vaultArgHelp

// firstAuthKeyName names the auth key an identity is made with, as the
// dashboard names it.
const firstAuthKeyName = "First key"

// The limits the API sets, checked here so a bad value is never sent.
const (
	maxDescription     = 200
	minAuthKeyDays     = 1
	maxAuthKeyDays     = 365
	defaultAuthKeyDays = 90
)

var identitiesTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Person", Key: "owner"},
	output.Column{Title: "Paused", Key: "paused"},
	output.Column{Title: "Auth keys", Key: "auth_key_count"},
	output.Column{Title: "Live sessions", Key: "live_session_count"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No identities. Make one for a vault: onecli identities create --vault <vault> --name <name>")

// computersTable is identitiesTable for a list of computers, which are
// never made by a command of this group.
var computersTable = identitiesTable.Empty("No computers. 'onecli login' on a computer makes one.")

var identityDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Description", Key: "description"},
	output.Column{Title: "Vault id", Key: "vault_id"},
	output.Column{Title: "Person", Key: "owner"},
	output.Column{Title: "Paused", Key: "paused"},
	output.Column{Title: "You can change it", Key: "can_change"},
	output.Column{Title: "Auth keys", Key: "auth_key_count"},
	output.Column{Title: "Live sessions", Key: "live_session_count"},
	output.Column{Title: "Made by", Key: "created_by.person"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

var authKeysTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Ends", Key: "expires_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No auth keys. Make one: onecli identities keys create <identity> --name <name>")

// authKeyText shows a new auth key once, with how to give it to the place
// that starts the agents.
func authKeyText(k createdAuthKeyOut, st output.Style) string {
	var b strings.Builder
	b.WriteString("Its auth key " + st.Dim("("+quote(k.Name)+", "+k.ID+", ends "+k.ExpiresAt+")") + ":\n  " + st.Cyan(k.Key) + "\n")
	b.WriteString("The API that made it, the only one it is good at:\n  " + st.Cyan(output.Clean(k.API)) + "\n\n")
	b.WriteString("Where the agents start, give it to onecli without typing it on a command line:\n")
	b.WriteString("  " + st.Dim("set "+config.AuthKeyVar+" from the secret store of the CI job or the server, then:") + "\n")
	b.WriteString("  " + st.Cyan("onecli run -- <agent>") + "\n")
	b.WriteString("  " + st.Cyan("onecli login --auth-key -") + st.Dim("   (reads the key from standard input and stores it)") + "\n\n")
	b.WriteString(st.Dim("The key is shown only now. Anyone who holds it can start agent sessions as this identity until it ends or is revoked.") + "\n")
	return b.String()
}

var createdIdentityView = output.Message(func(r createdIdentityOut, st output.Style) string {
	return st.Success("Made identity "+quote(r.Name)+" ("+r.ID+")") + "\n\n" + authKeyText(r.AuthKey, st)
})

var createdAuthKeyView = output.Message(func(k createdAuthKeyOut, st output.Style) string {
	return st.Success("Made an auth key for identity "+k.IdentityID) + "\n\n" + authKeyText(k, st)
})

// changedIdentity is how a renamed, paused or turned-on identity reads.
func changedIdentity(verb string) output.View {
	return output.Message(func(i identityOut, st output.Style) string {
		return st.Success(verb+" identity "+quote(i.Name)+" ("+i.ID+")") + "\n"
	})
}

func newIdentitiesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("identities", "Manage what starts agent sessions on a vault")
	cmd.Long = identitiesLong
	cmd.Example = `  onecli identities list --vault Production
  onecli identities create --vault Production --name ci-runner
  onecli identities keys list <identity>
  onecli identities pause <identity>`
	cmd.AddCommand(
		newIdentitiesListCmd(f),
		newIdentitiesGetCmd(f),
		newIdentitiesCreateCmd(f),
		newIdentitiesUpdateCmd(f),
		newIdentitiesPauseCmd(f, true),
		newIdentitiesPauseCmd(f, false),
		newIdentitiesDeleteCmd(f),
		newIdentityKeysCmd(f),
	)
	return cmd
}

func newIdentitiesListCmd(f *Factory) *cobra.Command {
	var vault string
	var computers, mine bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List a vault's identities, or your own computers",
		Long: `List the identities of a vault: the ones made for it. With --computers,
the computers of the people who can use the vault instead: they start
agent sessions on it too. A computer belongs to its person: you see it
here, and only its person or an organization admin can pause or remove it.

With --mine, your own computers in this organization: every computer you
ran 'onecli login' on.

` + vaultArgHelp,
		Example: `  onecli identities list --vault Production
  onecli identities list --vault Production --computers
  onecli identities list --mine
  onecli identities list --vault <vault> --fields id,name,paused`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			switch {
			case mine && (vault != "" || computers):
				return validationErr("--mine lists your own computers: it takes no --vault and no --computers")
			case !mine && vault == "":
				return validationErr("name a vault with --vault, or list your own computers with --mine")
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			var identities []api.Identity
			if mine {
				identities, err = client.Computers(cmd.Context())
			} else {
				var vaultID string
				if vaultID, err = resolveVaultID(cmd.Context(), client, vault); err != nil {
					return err
				}
				kind := api.IdentityKindVault
				if computers {
					kind = api.IdentityKindComputer
				}
				identities, err = client.Identities(cmd.Context(), vaultID, kind)
			}
			if err != nil {
				return ownerFail(err)
			}
			view := identitiesTable
			if mine || computers {
				view = computersTable
			}
			return f.Printer().Print(mapRows(identities, toIdentityOut), view)
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "The `vault` whose identities to list (id, name or slug)")
	cmd.Flags().BoolVar(&computers, "computers", false, "List the computers of the people who can use the vault")
	cmd.Flags().BoolVar(&mine, "mine", false, "List your own computers")
	return cmd
}

func newIdentitiesGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "get <identity>",
		Short:   "Show one identity",
		Long:    "Show one identity: its kind, its vault or its person, whether it is paused,\nand how many auth keys and live agent sessions it has. Never a key.",
		Example: `  onecli identities get <identity>`,
		Args:    exactArgs("<identity>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			i, err := client.Identity(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toIdentityOut(i), identityDetail)
		},
	}
}

// checkIdentityName takes a name of an identity or an auth key: 1 to 64
// characters, as a session's.
func checkIdentityName(name string) error {
	if name == "" {
		return validationErr("--name must not be empty")
	}
	return checkSessionName(name)
}

// checkDescription takes a description of at most maxDescription
// characters, with no control character.
func checkDescription(d string) error {
	if textLength(d) > maxDescription || validate.NoControlChars(d) != nil {
		return validationErr("invalid --description: at most " + strconv.Itoa(maxDescription) + " characters, and no control character")
	}
	return nil
}

// addKeyLifeFlag adds --for, the life of a new auth key: the flag a
// session's life is given with, in whole days.
func addKeyLifeFlag(cmd *cobra.Command, life *string) {
	cmd.Flags().StringVar(life, "for", "", "The auth key ends this `long` from now, in whole days: 30d, 180d ("+
		strconv.Itoa(minAuthKeyDays)+"d to "+strconv.Itoa(maxAuthKeyDays)+"d; unset: "+strconv.Itoa(defaultAuthKeyDays)+"d)")
}

// parseKeyLife reads --for as the days an auth key lasts. Unset is the
// default. There is no "never", and nothing shorter than a day: minutes
// and hours, which a session's --for takes, are refused in words that
// say so.
func parseKeyLife(s string) (int, error) {
	if s == "" {
		return defaultAuthKeyDays, nil
	}
	limits := "from " + strconv.Itoa(minAuthKeyDays) + "d to " + strconv.Itoa(maxAuthKeyDays) + "d. An auth key always ends"
	d, err := parseLength(s, maxAuthKeyDays)
	switch {
	case err != nil:
		return 0, validationErr("invalid --for: give a number of days like 30d or 180d, " + limits)
	case !strings.HasSuffix(s, "d"):
		return 0, validationErr("invalid --for: an auth key lasts whole days, not minutes or hours. Give a number of days like 30d or 180d, " + limits)
	}
	return int(d.Hours()) / 24, nil
}

// makeAuthKey makes an auth key for the identity and returns it as it is
// printed, once. A key of the wrong shape is never printed as one.
func (f *Factory) makeAuthKey(ctx context.Context, client *api.Client, identityID string, in api.NewAuthKey) (createdAuthKeyOut, error) {
	k, err := client.CreateAuthKey(ctx, identityID, in)
	if err != nil {
		return createdAuthKeyOut{}, ownerFail(err)
	}
	if validate.AuthKey(k.Key) != nil {
		return createdAuthKeyOut{}, validationErr("the server's answer had no auth key")
	}
	return createdAuthKeyOut{authKeyOut: toAuthKeyOut(k.AuthKey), IdentityID: identityID, Key: k.Key, API: f.APIHost()}, nil
}

func newIdentitiesCreateCmd(f *Factory) *cobra.Command {
	var vault, name, description, life string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "create --vault <vault> --name <name>",
		Short: "Make an identity for a vault, with its first auth key",
		Long: `Make an identity for a vault and its first auth key, named "` + firstAuthKeyName + `". The
auth key is printed once, here, and never again: give it to the place that
starts the agents (a CI secret, a server's secret store), never a chat, a
file in a repository or a command line. That place sets ` + config.AuthKeyVar + `
from its secret store, then runs:

  onecli run -- <agent>

The key always ends: after --for, in whole days (` + strconv.Itoa(defaultAuthKeyDays) + `d unless said).
Before it does, make the next with 'onecli identities keys create',
switch, and revoke the old one: an identity can hold several keys at
once.

You need to manage the vault. A computer is never made here: 'onecli login'
makes it, on that computer.

` + vaultArgHelp,
		Example: `  onecli identities create --vault Production --name ci-runner
  onecli identities create --vault Production --name nightly \
    --description "Runs the nightly agents" --for 30d
  onecli identities create --vault Production --name ci-runner --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkIdentityName(name); err != nil {
				return err
			}
			if err := checkDescription(description); err != nil {
				return err
			}
			days, err := parseKeyLife(life)
			if err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			vaultID, err := resolveVaultID(ctx, client, vault)
			if err != nil {
				return err
			}
			in := api.NewIdentity{Name: name, Description: description}
			key := api.NewAuthKey{Name: firstAuthKeyName, ExpiresInDays: days}
			if dryRun {
				return f.Printer().DryRun("Would make the identity and its first auth key, and print the key once", map[string]any{
					"requests": []map[string]any{
						{"method": "POST", "path": "/v2/vaults/" + vaultID + "/identities", "body": in},
						{"method": "POST", "path": "/v2/identities/<identity>/auth-keys", "body": key},
					}})
			}
			made, err := client.CreateIdentity(ctx, vaultID, in)
			if err != nil {
				return nameFail(err, identityNameTaken)
			}
			k, err := f.makeAuthKey(ctx, client, made.ID, key)
			if err != nil {
				// The identity exists, with no key: say so, and how to
				// make its key, so nobody makes the identity twice.
				ce, ok := errors.AsType[*cliError](err)
				if !ok {
					ce = &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error()}
				}
				ce.msg = "identity " + quote(made.Name) + " (" + made.ID + ") was made, and its first auth key was not: " + ce.msg
				// The call may have made the key and lost the answer.
				ce.action = "list its keys ('onecli identities keys list " + made.ID + "'), revoke one named " + strconv.Quote(firstAuthKeyName) +
					" that you do not hold ('onecli identities keys revoke'), then make one: onecli identities keys create " + made.ID +
					" --name " + strconv.Quote(firstAuthKeyName)
				return ce
			}
			return f.Printer().Print(createdIdentityOut{identityOut: toIdentityOut(made), AuthKey: k}, createdIdentityView)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` the identity starts agent sessions on")
	cmd.Flags().StringVar(&name, "name", "", "A `name` for the identity, like ci-runner")
	_ = cmd.MarkFlagRequired("name")
	cmd.Flags().StringVar(&description, "description", "", "What the identity is for, in a few `words`")
	addKeyLifeFlag(cmd, &life)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// The next step when a name a person chose is taken, by what was named.
const (
	// identityNameTaken: an identity's name is one among its owner's live
	// identities, the vault's or the person's.
	identityNameTaken = "pick another name: another live identity of its vault, or of its person, has this one"
	// authKeyNameTaken: an auth key's name is one among its identity's.
	authKeyNameTaken = "pick another name: another live auth key of this identity has this one"
)

// nameFail is ownerFail for a name a person chose: a taken one says what
// to do about it (action).
func nameFail(err error, action string) error {
	fail := ownerFail(err)
	if ce, ok := errors.AsType[*cliError](fail); ok && nameTaken(err) {
		ce.action = action
	}
	return fail
}

func newIdentitiesUpdateCmd(f *Factory) *cobra.Command {
	var name, description string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "update <identity>",
		Short: "Rename an identity, or change its description",
		Long: `Change an identity's name, its description, or both. Its auth keys and
its agent sessions are not touched. --description "" clears the
description.`,
		Example: `  onecli identities update <identity> --name ci-runner-2
  onecli identities update <identity> --description "Runs the nightly agents"`,
		Args: exactArgs("<identity>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			var change api.IdentityChange
			if cmd.Flags().Changed("name") {
				if err := checkIdentityName(name); err != nil {
					return err
				}
				change.Name = &name
			}
			if cmd.Flags().Changed("description") {
				if err := checkDescription(description); err != nil {
					return err
				}
				change.Description = &description
			}
			if change == (api.IdentityChange{}) {
				return validationErr("nothing to change: give --name, --description, or both")
			}
			return changeIdentity(cmd, f, args[0], change, dryRun, changedIdentity("Changed"))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "A new `name` for the identity")
	cmd.Flags().StringVar(&description, "description", "", "What the identity is for, in a few `words`")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// newIdentitiesPauseCmd is `identities pause` (pause true) or `identities
// resume`: one change, said two ways.
func newIdentitiesPauseCmd(f *Factory, pause bool) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "resume <identity>",
		Short: "Turn a paused identity on again",
		Long: `Turn a paused identity on again. Its auth keys work again, and so do its
agent sessions that have not run out: with the same tokens, with nothing
to start again.`,
		Example: `  onecli identities resume <identity>`,
		Args:    exactArgs("<identity>"),
	}
	verb := "Turned on"
	if pause {
		cmd.Use, cmd.Short, verb = "pause <identity>", "Pause an identity and its agent sessions", "Paused"
		cmd.Long = `Pause an identity, at once: its auth keys start nothing, and its agent
sessions reach no service. Nothing is lost: 'onecli identities resume'
brings the same keys and the same sessions back. Use it for a runner that
misbehaves, or a laptop that is lost for now.`
		cmd.Example = `  onecli identities pause <identity>`
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return changeIdentity(cmd, f, args[0], api.IdentityChange{Paused: &pause}, dryRun, changedIdentity(verb))
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// changeIdentity sends one change to an identity and prints it after.
func changeIdentity(cmd *cobra.Command, f *Factory, id string, change api.IdentityChange, dryRun bool, view output.View) error {
	if err := checkID(id); err != nil {
		return err
	}
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would change the identity", map[string]any{
			"method": "PATCH", "path": "/v2/identities/" + id, "body": change})
	}
	i, err := client.ChangeIdentity(cmd.Context(), id, change)
	if err != nil {
		return nameFail(err, identityNameTaken)
	}
	return f.Printer().Print(toIdentityOut(i), view)
}

func newIdentitiesDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <identity>",
		Short: "Delete an identity, its auth keys and its agent sessions",
		Long: `Delete an identity for good: its auth keys are revoked and its agent
sessions end, at once. This cannot be undone. To stop it for now, use
'onecli identities pause'.

A computer that is deleted is signed out: its next 'onecli login' makes a
new identity.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli identities delete <identity>
  onecli identities delete <identity> --yes`,
		Args: exactArgs("<identity>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would delete the identity, revoke its auth keys and end its agent sessions",
					map[string]any{"method": "DELETE", "path": "/v2/identities/" + id})
			}
			if err := f.confirmNamed(yes, "Delete", "identity", id, "Its auth keys are revoked and its agent sessions end.", func() (string, error) {
				i, err := client.Identity(cmd.Context(), id)
				return i.Name, err
			}); err != nil {
				return err
			}
			if err := client.DeleteIdentity(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Deleted identity"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newIdentityKeysCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("keys", "Manage an identity's auth keys")
	cmd.Long = `Manage the auth keys of an identity. An auth key is what the identity
proves itself with. It is shown once, when it is made, and never again.
It always ends, and an identity can hold several at once, so one is
replaced with no downtime: make the next, switch, revoke the old one.

A computer's auth key is made by 'onecli login' on that computer, never
here. It is listed here, and revoked here.`
	cmd.Example = `  onecli identities keys list <identity>
  onecli identities keys create <identity> --name 2027-q1
  onecli identities keys revoke <identity> <key>`
	cmd.AddCommand(newIdentityKeysListCmd(f), newIdentityKeysCreateCmd(f), newIdentityKeysRevokeCmd(f))
	return cmd
}

func newIdentityKeysListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list <identity>",
		Short: "List an identity's auth keys",
		Long:  "List an identity's auth keys, never the keys themselves. One that ran out\nstays listed. One that was revoked does not.",
		Example: `  onecli identities keys list <identity>
  onecli identities keys list <identity> --fields id,name,expires_at`,
		Args: exactArgs("<identity>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			keys, err := client.AuthKeys(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(keys, toAuthKeyOut), authKeysTable)
		},
	}
}

func newIdentityKeysCreateCmd(f *Factory) *cobra.Command {
	var name, life string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "create <identity> --name <name>",
		Short: "Make an auth key for a vault's identity",
		Long: `Make one more auth key for a vault's identity. It is printed once, here,
and never again: give it to the place that starts the agents, never a
chat, a file in a repository or a command line. The keys the identity
already has keep working.

The key always ends: after --for, in whole days (` + strconv.Itoa(defaultAuthKeyDays) + `d unless said).

The call is never sent twice: its answer holds the key. If it fails
half way, list the keys and revoke one you do not hold.`,
		Example: `  onecli identities keys create <identity> --name 2027-q1
  onecli identities keys create <identity> --name short --for 7d`,
		Args: exactArgs("<identity>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			if err := checkIdentityName(name); err != nil {
				return err
			}
			days, err := parseKeyLife(life)
			if err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			in := api.NewAuthKey{Name: name, ExpiresInDays: days}
			if dryRun {
				return f.Printer().DryRun("Would make an auth key and print it once", map[string]any{
					"method": "POST", "path": "/v2/identities/" + id + "/auth-keys", "body": in})
			}
			k, err := f.makeAuthKey(cmd.Context(), client, id, in)
			if err != nil {
				return nameFail(err, authKeyNameTaken)
			}
			return f.Printer().Print(k, createdAuthKeyView)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "A `name` for the auth key, like 2027-q1")
	_ = cmd.MarkFlagRequired("name")
	addKeyLifeFlag(cmd, &life)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newIdentityKeysRevokeCmd(f *Factory) *cobra.Command {
	var yes, dryRun, endSessions bool
	cmd := &cobra.Command{
		Use:   "revoke <identity> <key>",
		Short: "Revoke an auth key",
		Long: `Revoke an auth key for good: it starts nothing from now on. The agent
sessions it started go on: they belong to the identity. For a key that
leaked, add --end-sessions to end the sessions it started too.

A <key> is its id (see 'onecli identities keys list'), never the key.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli identities keys revoke <identity> <key>
  onecli identities keys revoke <identity> <key> --end-sessions --yes`,
		Args: exactArgs("<identity>", "<key>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, keyID := args[0], args[1]
			for _, arg := range args {
				if err := checkID(arg); err != nil {
					return err
				}
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			outcome := "It starts nothing from now on. The agent sessions it started go on."
			if endSessions {
				outcome = "It starts nothing from now on, and the agent sessions it started end."
			}
			if dryRun {
				return f.Printer().DryRun("Would revoke the auth key", map[string]any{"method": "DELETE",
					"path": api.RevokeAuthKeyPath(id, keyID, endSessions)})
			}
			if err := f.confirmNamed(yes, "Revoke", "auth key", keyID, outcome, func() (string, error) {
				keys, err := client.AuthKeys(cmd.Context(), id)
				if err != nil {
					return "", err
				}
				for _, k := range keys {
					if k.ID == keyID {
						return k.Name, nil
					}
				}
				return "", errors.New("the identity has no auth key with this id")
			}); err != nil {
				return err
			}
			if err := client.RevokeAuthKey(cmd.Context(), id, keyID, endSessions); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: keyID, Deleted: true}, deletedView("Revoked auth key"))
		},
	}
	cmd.Flags().BoolVar(&endSessions, "end-sessions", false, "Also end the agent sessions started with this key")
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
