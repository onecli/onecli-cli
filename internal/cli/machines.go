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

// machinesLong says what a machine is, where a person meets the
// word.
const machinesLong = `Manage the machines of a vault. A machine is what starts agent
sessions for a CI job or a server, with no person at it. It belongs to
one vault, and holds auth keys (oc_auth_...). An auth key does
one thing: start agent sessions on its machine's vault, and change and end
the sessions it started. It manages nothing.

Where a person runs 'onecli login' is a device, made by that login, never
here: see 'onecli devices'.

A <machine> is its id. ` + vaultArgHelp

// firstAuthKeyName names the auth key a machine is made with, as the
// dashboard names it.
const firstAuthKeyName = "First key"

// The limits the API sets, checked here so a bad value is never sent.
const (
	maxDescription     = 200
	minAuthKeyDays     = 1
	maxAuthKeyDays     = 365
	defaultAuthKeyDays = 90
)

var machinesTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Paused", Key: "paused"},
	output.Column{Title: "Auth keys", Key: "auth_key_count"},
	output.Column{Title: "Live sessions", Key: "live_session_count"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No machines. Make one for a vault: onecli machines create --vault <vault> --name <name>")

var machineDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Description", Key: "description"},
	output.Column{Title: "Vault id", Key: "vault_id"},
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
).Empty("No auth keys. Make one: onecli machines keys create <machine> --name <name>")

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
	b.WriteString(st.Dim("The key is shown only now. Anyone who holds it can start agent sessions as this machine until it ends or is revoked.") + "\n")
	return b.String()
}

var createdMachineView = output.Message(func(r createdMachineOut, st output.Style) string {
	return st.Success("Made machine "+quote(r.Name)+" ("+r.ID+")") + "\n\n" + authKeyText(r.AuthKey, st)
})

var createdAuthKeyView = output.Message(func(k createdAuthKeyOut, st output.Style) string {
	return st.Success("Made an auth key for machine "+k.MachineID) + "\n\n" + authKeyText(k, st)
})

// changedMachine is how a renamed, paused or turned-on machine reads.
func changedMachine(verb string) output.View {
	return output.Message(func(i machineOut, st output.Style) string {
		return st.Success(verb+" machine "+quote(i.Name)+" ("+i.ID+")") + "\n"
	})
}

func newMachinesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("machines", "Manage the machines that start agent sessions on a vault")
	cmd.Long = machinesLong
	cmd.Example = `  onecli machines list --vault Production
  onecli machines create --vault Production --name ci-runner
  onecli machines keys list <machine>
  onecli machines pause <machine>`
	cmd.AddCommand(
		newMachinesListCmd(f),
		newMachinesGetCmd(f),
		newMachinesCreateCmd(f),
		newMachinesUpdateCmd(f),
		newMachinesPauseCmd(f, true),
		newMachinesPauseCmd(f, false),
		newMachinesDeleteCmd(f),
		newMachineKeysCmd(f),
	)
	return cmd
}

func newMachinesListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list --vault <vault>",
		Short: "List a vault's machines",
		Long: `List the machines of a vault: the ones made for it. A person's
devices are not listed here: see 'onecli devices list'.

` + vaultArgHelp,
		Example: `  onecli machines list --vault Production
  onecli machines list --vault <vault> --fields id,name,paused`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if vault == "" {
				return validationErr("name a vault with --vault")
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaultID, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			machines, err := client.Machines(cmd.Context(), vaultID)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(machines, toMachineOut), machinesTable)
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "The `vault` whose machines to list (id, name or slug)")
	return cmd
}

func newMachinesGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "get <machine>",
		Short:   "Show one machine",
		Long:    "Show one machine: its vault, whether it is paused, and how\nmany auth keys and live agent sessions it has. Never a key.",
		Example: `  onecli machines get <machine>`,
		Args:    exactArgs("<machine>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			i, err := client.Machine(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toMachineOut(i), machineDetail)
		},
	}
}

// checkMachineName takes a name of a machine or an auth key: 1 to 64
// characters, as a session's.
func checkMachineName(name string) error {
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

// makeAuthKey makes an auth key for the machine and returns it as it is
// printed, once. A key of the wrong shape is never printed as one.
func (f *Factory) makeAuthKey(ctx context.Context, client *api.Client, machineID string, in api.NewAuthKey) (createdAuthKeyOut, error) {
	k, err := client.CreateAuthKey(ctx, machineID, in)
	if err != nil {
		return createdAuthKeyOut{}, ownerFail(err)
	}
	if validate.AuthKey(k.Key) != nil {
		return createdAuthKeyOut{}, validationErr("the server's answer had no auth key")
	}
	return createdAuthKeyOut{authKeyOut: toAuthKeyOut(k.AuthKey), MachineID: machineID, Key: k.Key, API: f.APIHost()}, nil
}

func newMachinesCreateCmd(f *Factory) *cobra.Command {
	var vault, name, description, life string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "create --vault <vault> --name <name>",
		Short: "Make a machine for a vault, with its first auth key",
		Long: `Make a machine for a vault and its first auth key, named
"` + firstAuthKeyName + `". The auth key is printed once, here, and never again:
give it to the place that starts the agents (a CI secret, a server's
secret store), never a chat, a file in a repository or a command line.
That place sets ` + config.AuthKeyVar + ` from its secret store, then runs:

  onecli run -- <agent>

The key always ends: after --for, in whole days (` + strconv.Itoa(defaultAuthKeyDays) + `d unless said).
Before it does, make the next with 'onecli machines keys create',
switch, and revoke the old one: a machine can hold several keys at
once.

You need to manage the vault.

` + vaultArgHelp,
		Example: `  onecli machines create --vault Production --name ci-runner
  onecli machines create --vault Production --name nightly \
    --description "Runs the nightly agents" --for 30d
  onecli machines create --vault Production --name ci-runner --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkMachineName(name); err != nil {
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
			in := api.NewMachine{Name: name, Description: description}
			key := api.NewAuthKey{Name: firstAuthKeyName, ExpiresInDays: days}
			if dryRun {
				return f.Printer().DryRun("Would make the machine and its first auth key, and print the key once", map[string]any{
					"requests": []map[string]any{
						{"method": "POST", "path": "/v2/vaults/" + vaultID + "/machines", "body": in},
						{"method": "POST", "path": "/v2/machines/<machine>/auth-keys", "body": key},
					}})
			}
			made, err := client.CreateMachine(ctx, vaultID, in)
			if err != nil {
				return nameFail(err, machineNameTaken)
			}
			k, err := f.makeAuthKey(ctx, client, made.ID, key)
			if err != nil {
				// The machine exists, with no key: say so, and how to
				// make its key, so nobody makes the machine twice.
				ce, ok := errors.AsType[*cliError](err)
				if !ok {
					ce = &cliError{code: exitcode.CodeError, exit: exitcode.Error, msg: err.Error()}
				}
				ce.msg = "machine " + quote(made.Name) + " (" + made.ID + ") was made, and its first auth key was not: " + ce.msg
				// The call may have made the key and lost the answer.
				ce.action = "list its keys ('onecli machines keys list " + made.ID + "'), revoke one named " + strconv.Quote(firstAuthKeyName) +
					" that you do not hold ('onecli machines keys revoke'), then make one: onecli machines keys create " + made.ID +
					" --name " + strconv.Quote(firstAuthKeyName)
				return ce
			}
			// The server answered before the key was made: that key is now
			// the machine's one live key.
			made.AuthKeyCount++
			return f.Printer().Print(createdMachineOut{machineOut: toMachineOut(made), AuthKey: k}, createdMachineView)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` the machine starts agent sessions on")
	cmd.Flags().StringVar(&name, "name", "", "A `name` for the machine, like ci-runner")
	_ = cmd.MarkFlagRequired("name")
	cmd.Flags().StringVar(&description, "description", "", "What the machine is for, in a few `words`")
	addKeyLifeFlag(cmd, &life)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// The next step when a name a person chose is taken, by what was named.
const (
	// machineNameTaken: a machine's name is one among its vault's live
	// machines.
	machineNameTaken = "pick another name: another live machine of its vault has this one"
	// authKeyNameTaken: an auth key's name is one among its machine's.
	authKeyNameTaken = "pick another name: another live auth key of this machine has this one"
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

func newMachinesUpdateCmd(f *Factory) *cobra.Command {
	var name, description string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "update <machine>",
		Short: "Rename a machine, or change its description",
		Long: `Change a machine's name, its description, or both. Its auth keys and
its agent sessions are not touched. --description "" clears the
description.`,
		Example: `  onecli machines update <machine> --name ci-runner-2
  onecli machines update <machine> --description "Runs the nightly agents"`,
		Args: exactArgs("<machine>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			var change api.MachineChange
			if cmd.Flags().Changed("name") {
				if err := checkMachineName(name); err != nil {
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
			if change == (api.MachineChange{}) {
				return validationErr("nothing to change: give --name, --description, or both")
			}
			return changeMachine(cmd, f, args[0], change, dryRun, changedMachine("Changed"))
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "A new `name` for the machine")
	cmd.Flags().StringVar(&description, "description", "", "What the machine is for, in a few `words`")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// newMachinesPauseCmd is `machines pause` (pause true) or `machines
// resume`: one change, said two ways.
func newMachinesPauseCmd(f *Factory, pause bool) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "resume <machine>",
		Short: "Turn a paused machine on again",
		Long: `Turn a paused machine on again. Its auth keys work again, and so do its
agent sessions that have not run out: with the same tokens, with nothing
to start again.`,
		Example: `  onecli machines resume <machine>`,
		Args:    exactArgs("<machine>"),
	}
	verb := "Turned on"
	if pause {
		cmd.Use, cmd.Short, verb = "pause <machine>", "Pause a machine and its agent sessions", "Paused"
		cmd.Long = `Pause a machine, at once: its auth keys start nothing, and its agent
sessions reach no service. Nothing is lost: 'onecli machines resume'
brings the same keys and the same sessions back. Use it for a runner that
misbehaves.`
		cmd.Example = `  onecli machines pause <machine>`
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return changeMachine(cmd, f, args[0], api.MachineChange{Paused: &pause}, dryRun, changedMachine(verb))
	}
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// changeMachine sends one change to a machine and prints it after.
func changeMachine(cmd *cobra.Command, f *Factory, id string, change api.MachineChange, dryRun bool, view output.View) error {
	if err := checkID(id); err != nil {
		return err
	}
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would change the machine", map[string]any{
			"method": "PATCH", "path": "/v2/machines/" + id, "body": change})
	}
	i, err := client.ChangeMachine(cmd.Context(), id, change)
	if err != nil {
		return nameFail(err, machineNameTaken)
	}
	return f.Printer().Print(toMachineOut(i), view)
}

func newMachinesDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <machine>",
		Short: "Delete a machine, its auth keys and its agent sessions",
		Long: `Delete a machine for good: its auth keys are revoked and its agent
sessions end, at once. This cannot be undone. To stop it for now, use
'onecli machines pause'.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli machines delete <machine>
  onecli machines delete <machine> --yes`,
		Args: exactArgs("<machine>"),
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
				return f.Printer().DryRun("Would delete the machine, revoke its auth keys and end its agent sessions",
					map[string]any{"method": "DELETE", "path": "/v2/machines/" + id})
			}
			if err := f.confirmNamed(yes, "Delete", "machine", id, "Its auth keys are revoked and its agent sessions end.", func() (string, error) {
				i, err := client.Machine(cmd.Context(), id)
				return i.Name, err
			}); err != nil {
				return err
			}
			if err := client.DeleteMachine(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Deleted machine"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newMachineKeysCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("keys", "Manage a machine's auth keys")
	cmd.Long = `Manage the auth keys of a machine. An auth key is what the
machine proves itself with. It is shown once, when it is made,
and never again. It always ends, and a machine can hold several
at once, so one is replaced with no downtime: make the next, switch,
revoke the old one.`
	cmd.Example = `  onecli machines keys list <machine>
  onecli machines keys create <machine> --name 2027-q1
  onecli machines keys revoke <machine> <key>`
	cmd.AddCommand(newMachineKeysListCmd(f), newMachineKeysCreateCmd(f), newMachineKeysRevokeCmd(f))
	return cmd
}

func newMachineKeysListCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "list <machine>",
		Short: "List a machine's auth keys",
		Long:  "List a machine's auth keys, never the keys themselves. One that ran out\nstays listed. One that was revoked does not.",
		Example: `  onecli machines keys list <machine>
  onecli machines keys list <machine> --fields id,name,expires_at`,
		Args: exactArgs("<machine>"),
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

func newMachineKeysCreateCmd(f *Factory) *cobra.Command {
	var name, life string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "create <machine> --name <name>",
		Short: "Make an auth key for a machine",
		Long: `Make one more auth key for a machine. It is printed once, here,
and never again: give it to the place that starts the agents, never a
chat, a file in a repository or a command line. The keys the machine
already has keep working.

The key always ends: after --for, in whole days (` + strconv.Itoa(defaultAuthKeyDays) + `d unless said).

The call is never sent twice: its answer holds the key. If it fails
half way, list the keys and revoke one you do not hold.`,
		Example: `  onecli machines keys create <machine> --name 2027-q1
  onecli machines keys create <machine> --name short --for 7d`,
		Args: exactArgs("<machine>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			if err := checkMachineName(name); err != nil {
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
					"method": "POST", "path": "/v2/machines/" + id + "/auth-keys", "body": in})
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

func newMachineKeysRevokeCmd(f *Factory) *cobra.Command {
	var yes, dryRun, endSessions bool
	cmd := &cobra.Command{
		Use:   "revoke <machine> <key>",
		Short: "Revoke an auth key",
		Long: `Revoke an auth key for good: it starts nothing from now on. The agent
sessions it started go on: they belong to the machine. For a key that
leaked, add --end-sessions to end the sessions it started too.

A <key> is its id (see 'onecli machines keys list'), never the key.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli machines keys revoke <machine> <key>
  onecli machines keys revoke <machine> <key> --end-sessions --yes`,
		Args: exactArgs("<machine>", "<key>"),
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
				return "", errors.New("the machine has no auth key with this id")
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
