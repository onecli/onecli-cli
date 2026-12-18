package cli

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

var vaultServicesTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "App", Key: "app"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "From", Key: "source.provider"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "On", Key: "enabled"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No services in this vault yet. Add a key: onecli vaults services add --help")

var vaultServiceDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "App", Key: "app"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "Sent as", Key: "sent_as"},
	output.Column{Title: "From", Key: "source.provider"},
	output.Column{Title: "Item", Key: "source.label"},
	output.Column{Title: "Reference", Key: "source.ref"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "On", Key: "enabled"},
	output.Column{Title: "Plain http", Key: "allow_plain_http"},
	output.Column{Title: "Permission", Key: "permissions.service"},
	output.Column{Title: "Added by", Key: "added_by"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Value set", Key: "rotated_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

// changedService is how an added, renamed or moved service reads.
func changedService(verb string) output.View {
	return output.Message(func(it serviceOut, st output.Style) string {
		return st.Success(verb+" "+quote(it.Name)+" ("+it.ID+") in vault "+it.VaultID) + "\n"
	})
}

func newVaultServicesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("services", "Manage the services in a vault")
	cmd.Long = `Manage the services in a vault: its apps and keys. A value is written once
and never shown again: no command prints it, and the API never sends it
back.
Apps are connected on the vault's page, in the browser.`
	cmd.Example = `  onecli vaults services list --vault Production
  onecli vaults services add --vault Production --name Stripe \
    --host api.stripe.com < stripe.key`
	cmd.AddCommand(
		newServicesListCmd(f),
		newServicesGetCmd(f),
		newServicesAddCmd(f),
		newServicesSetValueCmd(f),
		newServicesRenameCmd(f),
		newServicesMoveCmd(f),
		newServicesDeleteCmd(f),
	)
	return cmd
}

func newServicesListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list --vault <vault>",
		Short: "List the services in a vault",
		Long:  "List the apps and keys in a vault, never their values.\n" + vaultArgHelp,
		Example: `  onecli vaults services list --vault Production
  onecli vaults services list --vault <vault> --fields id,name,hosts`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			id, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			services, err := client.Services(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(services, toServiceOut), vaultServicesTable)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` to list")
	return cmd
}

// addVaultFlag adds the required --vault flag.
func addVaultFlag(cmd *cobra.Command, vault *string, usage string) {
	cmd.Flags().StringVar(vault, "vault", "", usage+" (id, name or slug)")
	_ = cmd.MarkFlagRequired("vault")
}

func newServicesGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <service>",
		Short: "Show one service",
		Long: "Show one service: its hosts, how it is sent, and who added it. Never its\n" +
			"value: \"sent as\" shows it as dots.",
		Example: `  onecli vaults services get <service>`,
		Args:    exactArgs("<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			it, err := client.Service(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toServiceOut(it), vaultServiceDetail)
		},
	}
}

// addServiceOptions are `vaults services add`.
type addServiceOptions struct {
	f *Factory

	Vault        string
	Name         string
	Host         string
	Path         string
	Header       string
	Param        string
	PathTemplate string
	Provider     string
	Source       sourceFlags
	DryRun       bool
}

// llmProviders are the providers an LLM key can be for.
var llmProviders = []string{"anthropic", "openai"}

// maxValueBytes is the longest value the API takes.
const maxValueBytes = 10000

// How an API key is sent when no flag says otherwise, as in the dashboard.
const (
	bearerHeader = "Authorization"
	bearerFormat = "Bearer {value}"
	valueMark    = "{value}"
)

// headerNameRE is a header name: an HTTP token.
var headerNameRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")

func newServicesAddCmd(f *Factory) *cobra.Command {
	o := &addServiceOptions{f: f}
	cmd := &cobra.Command{
		Use:   "add --vault <vault> (--host <host> --name <name> | --provider <provider>)",
		Short: "Add a key to a vault",
		Long: `Add a key to a vault. The gateway adds it to the calls agents make to its
host, so no agent ever holds it. An agent session that is already
running does not get it: its agent asks for it, or you add it with
'onecli sessions services add'.

The value is never taken on the command line, where ps and your shell
history would show it. It is read from standard input, or asked for
without echo in a terminal. It is sent once and never shown again.

  An API key:   --host (the host it is for) and --name
  An LLM key:   --provider anthropic or openai (--name is optional)

An API key is sent as "Authorization: Bearer <key>" unless you say:
  --header X-Api-Key        in this header, as it is
  --param key               as this URL parameter
  --path-template /bot{value}  in the URL path, where {value} is

Or the key reads its value from a password manager connected to the vault
('onecli vaults sources'): the key holds a reference, and the gateway
reads the value from the password manager when a call needs it:
  --from 1password --ref op://<vault>/<item>/<field>
  --from bitwarden --item <id> [--field password|username]
  --from bitwarden --find <website>   asks Bitwarden on your computer
This needs a person who manages the vault.

Apps (GitHub, Gmail...) are connected on the vault's page, in the browser.`,
		Example: `  # Asks for the value without echo
  onecli vaults services add --vault Production --name Stripe \
    --host api.stripe.com

  # Reads the value from a file
  onecli vaults services add --vault Production --name Stripe \
    --host api.stripe.com < stripe.key

  # Reads the value from a connected password manager, at each call
  onecli vaults services add --vault Production --name Stripe \
    --host api.stripe.com --from 1password --ref op://dev/stripe/key
  onecli vaults services add --vault Production --name GitHub \
    --host api.github.com --from bitwarden --find github.com

  # A key sent in its own header, or as a URL parameter
  onecli vaults services add --vault Production --name Resend \
    --host api.resend.com --header X-Api-Key < resend.key
  onecli vaults services add --vault Production --name Maps \
    --host maps.googleapis.com --param key < maps.key

  # An Anthropic key for coding agents
  onecli vaults services add --vault Production --provider anthropic \
    < claude.key`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return o.run(cmd) },
	}
	fl := cmd.Flags()
	addVaultFlag(cmd, &o.Vault, "The `vault` to add the key to")
	fl.StringVar(&o.Name, "name", "", "The key's `name`")
	fl.StringVar(&o.Host, "host", "", "The `host` the key is for, for example api.stripe.com (an API key)")
	fl.StringVar(&o.Path, "path", "", "Only calls under this `path`, for example /v1/* (an API key)")
	fl.StringVar(&o.Header, "header", "", "Send the key in this `header`, as it is, not as a bearer token")
	fl.StringVar(&o.Param, "param", "", "Send the key as this URL `parameter`")
	fl.StringVar(&o.PathTemplate, "path-template", "", "Send the key in the URL `path`, where {value} is: /bot{value}")
	fl.StringVar(&o.Provider, "provider", "", "The LLM `provider`: anthropic or openai (an LLM key)")
	cmd.MarkFlagsMutuallyExclusive("host", "provider")
	cmd.MarkFlagsOneRequired("host", "provider")
	cmd.MarkFlagsMutuallyExclusive("header", "param", "path-template", "provider")
	cmd.MarkFlagsMutuallyExclusive("path", "path-template", "provider")
	addSourceFlags(cmd, &o.Source)
	addDryRunFlag(cmd, &o.DryRun)
	_ = cmd.RegisterFlagCompletionFunc("provider", cobra.FixedCompletions(llmProviders, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// newService builds the request from the flags, with the value still unread.
func (o *addServiceOptions) newService() (api.NewService, error) {
	if o.Provider != "" {
		if !slices.Contains(llmProviders, o.Provider) {
			return api.NewService{}, validationErr("invalid provider: use " + strings.Join(llmProviders, " or "))
		}
		if o.Name != "" {
			if err := checkName(o.Name); err != nil {
				return api.NewService{}, err
			}
		}
		return api.NewService{Kind: "llm_key", Name: o.Name, Provider: o.Provider}, nil
	}
	if o.Name == "" {
		return api.NewService{}, validationErr("an API key needs --name")
	}
	if err := checkName(o.Name); err != nil {
		return api.NewService{}, err
	}
	if strings.TrimSpace(o.Host) == "" || strings.ContainsAny(o.Host, " /\t") || len(o.Host) > 1000 {
		return api.NewService{}, validationErr("invalid host: give a host name like api.example.com, without a scheme or a path")
	}
	if len(o.Path) > 1000 || strings.ContainsAny(o.Path, " \t") {
		return api.NewService{}, validationErr("invalid path: give a path like /v1/*")
	}
	sentAs, err := o.injection()
	if err != nil {
		return api.NewService{}, err
	}
	return api.NewService{Kind: "api_key", Name: o.Name, HostPattern: o.Host, PathPattern: o.Path, Injection: sentAs}, nil
}

// injection is how an API key is sent, checked as the dashboard checks it.
func (o *addServiceOptions) injection() (*api.Injection, error) {
	switch {
	case o.Header != "":
		if !headerNameRE.MatchString(o.Header) {
			return nil, validationErr("invalid header: a header name has letters, numbers and dashes, and no spaces")
		}
		return &api.Injection{HeaderName: o.Header}, nil
	case o.Param != "":
		if strings.ContainsAny(o.Param, " \t\r\n=&#") {
			return nil, validationErr("invalid parameter: a parameter name has no spaces, =, & or #")
		}
		return &api.Injection{ParamName: o.Param}, nil
	case o.PathTemplate != "":
		t := o.PathTemplate
		if !strings.HasPrefix(t, "/") || strings.ContainsAny(t, " \t\r\n") || strings.Count(t, valueMark) != 1 || len(t) > 1000 {
			return nil, validationErr("invalid path template: a path that starts with / and holds " + valueMark + " once, like /bot" + valueMark)
		}
		return &api.Injection{PathTemplate: t}, nil
	default:
		return &api.Injection{HeaderName: bearerHeader, ValueFormat: bearerFormat}, nil
	}
}

func (o *addServiceOptions) run(cmd *cobra.Command) error {
	f := o.f
	if err := refuseEmpty(cmd, "name", "host", "path", "header", "param", "path-template", "provider",
		"from", "ref", "item", "find", "field"); err != nil {
		return err
	}
	if err := o.Source.check(); err != nil {
		return err
	}
	in, err := o.newService()
	if err != nil {
		return err
	}
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	vaultID, err := resolveVaultID(cmd.Context(), client, o.Vault)
	if err != nil {
		return err
	}
	path := "/v2/vaults/" + vaultID + "/services"
	if o.Source.set() {
		if o.DryRun {
			in.Source = o.Source.planned()
			return f.Printer().DryRun("Would add the key, reading its value from "+providerName(in.Source.Provider),
				map[string]any{"method": "POST", "path": path, "body": in})
		}
		if in.Source, err = o.Source.resolve(cmd.Context(), client, vaultID); err != nil {
			return err
		}
		it, err := client.AddService(cmd.Context(), vaultID, in)
		if err != nil {
			return ownerFail(err)
		}
		return f.Printer().Print(toServiceOut(it), changedService("Added"))
	}
	if o.DryRun {
		// The value is not even read: a dry run never holds it.
		in.Value = api.Hidden
		return f.Printer().DryRun("Would add the key, with the value read from standard input or a prompt",
			map[string]any{"method": "POST", "path": path, "body": in})
	}
	if in.Value, err = readValue(f); err != nil {
		return err
	}
	it, err := client.AddService(cmd.Context(), vaultID, in)
	if err != nil {
		return ownerFail(hideSent(err, in.Value))
	}
	return f.Printer().Print(toServiceOut(it), changedService("Added"))
}

func newServicesRenameCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "rename <service> --name <name>",
		Short:   "Rename a service",
		Example: `  onecli vaults services rename <service> --name "Stripe live"`,
		Args:    exactArgs("<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			if err := checkName(name); err != nil {
				return err
			}
			return changeService(cmd, f, args[0], api.ServiceChange{Name: name}, dryRun, "Renamed")
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The service's new `name`")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newServicesMoveCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "move <service> --vault <vault>",
		Short: "Move a key to another vault",
		Long: "Move a key to another vault. It leaves every agent session of the old\n" +
			"vault, and a session of the new one gets it only when a person adds it.\n" +
			"Apps cannot move.\n" + vaultArgHelp,
		Example: `  onecli vaults services move <service> --vault Production`,
		Args:    exactArgs("<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaultID, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			return changeService(cmd, f, args[0], api.ServiceChange{VaultID: vaultID}, dryRun, "Moved")
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` to move the key to")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// changeService sends one change to a service and prints it after.
func changeService(cmd *cobra.Command, f *Factory, id string, change api.ServiceChange, dryRun bool, verb string) error {
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would change the service", map[string]any{
			"method": "PATCH", "path": "/v2/services/" + id, "body": change})
	}
	it, err := client.ChangeService(cmd.Context(), id, change)
	if err != nil {
		return ownerFail(err)
	}
	return f.Printer().Print(toServiceOut(it), changedService(verb))
}

func newServicesDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <service>",
		Short: "Delete a service",
		Long: `Delete a service: it leaves every agent session at once. It can be
restored from the vault's page for 30 days, and is then back in them.
After that it is gone for good.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli vaults services delete <service>
  onecli vaults services delete <service> --yes`,
		Args: exactArgs("<service>"),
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
				return f.Printer().DryRun("Would delete the service", map[string]any{"method": "DELETE", "path": "/v2/services/" + id})
			}
			if err := f.confirmNamed(yes, "Delete", "service", id, "It leaves every agent session at once.", func() (string, error) {
				it, err := client.Service(cmd.Context(), id)
				return it.Name, err
			}); err != nil {
				return err
			}
			if err := client.DeleteService(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Deleted service"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// readValue reads a key's value: asked for without echo from a terminal,
// otherwise all of standard input. Never shown.
func readValue(f *Factory) (string, error) {
	value, err := readSecretInput(f, "Value (input is hidden): ")
	if err != nil {
		return "", err
	}
	switch {
	case strings.TrimSpace(value) == "":
		return "", validationErr("no value: give it on standard input, or type it at the prompt")
	case len(value) > maxValueBytes:
		return "", validationErr(fmt.Sprintf("the value is longer than %d bytes", maxValueBytes))
	}
	return value, nil
}

func newServicesSetValueCmd(f *Factory) *cobra.Command {
	var src sourceFlags
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "set-value <service>",
		Short: "Give a key a new value",
		Long: `Give a key a new value: a new version of it, used from the next call on.

The value is read from standard input, or asked for without echo in a
terminal. Or the key reads it from a password manager connected to its
vault, with the same flags as 'onecli vaults services add':
  --from 1password --ref op://<vault>/<item>/<field>
  --from bitwarden --item <id> [--field password|username]
  --from bitwarden --find <website>
A key that read from a password manager goes back to a value of its own
when you give it one.`,
		Example: `  onecli vaults services set-value <service> < new.key
  onecli vaults services set-value <service> --from 1password \
    --ref op://dev/stripe/key
  onecli vaults services set-value <service> --from bitwarden \
    --item <item-id> --field username`,
		Args: exactArgs("<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			if err := checkID(id); err != nil {
				return err
			}
			if err := refuseEmpty(cmd, "from", "ref", "item", "find", "field"); err != nil {
				return err
			}
			if err := src.check(); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			var in api.ServiceValue
			path := "/v2/services/" + id + "/value"
			if dryRun {
				if src.set() {
					in.Source = src.planned()
				} else {
					// The value is not even read: a dry run never holds it.
					in.Value = api.Hidden
				}
				return f.Printer().DryRun("Would give the key a new value", map[string]any{"method": "PUT", "path": path, "body": in})
			}
			if src.set() {
				sv, err := client.Service(cmd.Context(), id)
				if err != nil {
					return ownerFail(err)
				}
				if in.Source, err = src.resolve(cmd.Context(), client, sv.VaultID); err != nil {
					return err
				}
			} else if in.Value, err = readValue(f); err != nil {
				return err
			}
			it, err := client.SetServiceValue(cmd.Context(), id, in)
			if err != nil {
				return ownerFail(hideSent(err, in.Value))
			}
			return f.Printer().Print(toServiceOut(it), changedService("Set a new value for"))
		},
	}
	addSourceFlags(cmd, &src)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// readSecretInput reads a secret: all of standard input, or asked for
// without echo when a person watches the terminal. A terminal no one
// answers (--json, CI, an agent) is refused, not waited on.
func readSecretInput(f *Factory, prompt string) (string, error) {
	if f.Streams.StdinIsTerminal() && !f.canPrompt() {
		return "", validationErr("no one can be asked here: give the secret on standard input, for example < file")
	}
	return f.Streams.ReadSecret(prompt)
}

// hideSent hides a secret the command sent from a server's refusal that
// echoes it, whatever its shape.
func hideSent(err error, secret string) error {
	if e, ok := errors.AsType[*api.APIError](err); ok && strings.TrimSpace(secret) != "" {
		e.Message = strings.ReplaceAll(e.Message, secret, api.Hidden)
		if t := strings.TrimSpace(secret); t != secret {
			e.Message = strings.ReplaceAll(e.Message, t, api.Hidden)
		}
	}
	return err
}
