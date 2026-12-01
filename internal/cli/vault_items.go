package cli

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/onecli/onecli-cli/v4/internal/api"
	"github.com/onecli/onecli-cli/v4/internal/output"
	"github.com/spf13/cobra"
)

var vaultItemsTable = output.Table(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Service", Key: "service"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "On", Key: "enabled"},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
).Empty("No items in this vault yet. Add a key: onecli vaults items add --help")

var vaultItemDetail = output.Detail(
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Vault", Key: "vault_id"},
	output.Column{Title: "Kind", Key: "kind"},
	output.Column{Title: "Service", Key: "service"},
	output.Column{Title: "Hosts", Key: "hosts"},
	output.Column{Title: "Sent as", Key: "sent_as"},
	output.Column{Title: "State", Key: "state"},
	output.Column{Title: "On", Key: "enabled"},
	output.Column{Title: "Plain http", Key: "allow_plain_http"},
	output.Column{Title: "Permission", Key: "permissions.item"},
	output.Column{Title: "Added by", Key: "added_by"},
	output.Column{Title: "Created", Key: "created_at", Time: true},
	output.Column{Title: "Value set", Key: "rotated_at", Time: true},
	output.Column{Title: "Last used", Key: "last_used_at", Time: true},
)

// changedItem is how an added, renamed or moved item reads.
func changedItem(verb string) output.View {
	return output.Message(func(it itemOut, st output.Style) string {
		return st.Success(verb+" "+quote(it.Name)+" ("+it.ID+") in vault "+it.VaultID) + "\n"
	})
}

func newVaultItemsCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("items", "Manage the apps and keys in a vault")
	cmd.Long = `Manage the apps and keys in a vault. A value is written once and never
shown again: no command prints it, and the API never sends it back.
Apps are connected on the vault's page, in the browser.`
	cmd.Example = `  onecli vaults items list --vault Production
  onecli vaults items add --vault Production --name Stripe \
    --host api.stripe.com < stripe.key`
	cmd.AddCommand(
		newItemsListCmd(f),
		newItemsGetCmd(f),
		newItemsAddCmd(f),
		newItemsRenameCmd(f),
		newItemsMoveCmd(f),
		newItemsDeleteCmd(f),
	)
	return cmd
}

func newItemsListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:     "list --vault <vault>",
		Aliases: []string{"ls"},
		Short:   "List the items in a vault",
		Long:    "List the apps and keys in a vault, never their values.\n" + vaultArgHelp,
		Example: `  onecli vaults items list --vault Production
  onecli vaults items list --vault vlt_123 --fields id,name,hosts`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			id, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			items, err := client.Items(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(items, toItemOut), vaultItemsTable)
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

func newItemsGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "get <item>",
		Short: "Show one item",
		Long: "Show one item: its hosts, how it is sent, and who added it. Never its\n" +
			"value: \"sent as\" shows it as dots.",
		Example: `  onecli vaults items get itm_123`,
		Args:    exactArgs("<item>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			it, err := client.Item(cmd.Context(), args[0])
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(toItemOut(it), vaultItemDetail)
		},
	}
}

// addItemOptions are `vaults items add`.
type addItemOptions struct {
	f *Factory

	Vault        string
	Name         string
	Host         string
	Path         string
	Header       string
	Param        string
	PathTemplate string
	Provider     string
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

func newItemsAddCmd(f *Factory) *cobra.Command {
	o := &addItemOptions{f: f}
	cmd := &cobra.Command{
		Use:   "add --vault <vault> (--host <host> --name <name> | --provider <provider>)",
		Short: "Add a key to a vault",
		Long: `Add a key to a vault. The gateway adds it to the calls agents make to its
host, so no agent ever holds it.

The value is never taken on the command line, where ps and your shell
history would show it. It is read from standard input, or asked for
without echo in a terminal. It is sent once and never shown again.

  An API key:   --host (the host it is for) and --name
  An LLM key:   --provider anthropic or openai (--name is optional)

An API key is sent as "Authorization: Bearer <key>" unless you say:
  --header X-Api-Key        in this header, as it is
  --param key               as this URL parameter
  --path-template /bot{value}  in the URL path, where {value} is

Apps (GitHub, Gmail...) are connected on the vault's page, in the browser.`,
		Example: `  # Asks for the value without echo
  onecli vaults items add --vault Production --name Stripe --host api.stripe.com

  # Reads the value from a file, or from a password manager
  onecli vaults items add --vault Production --name Stripe \
    --host api.stripe.com < stripe.key
  op read op://dev/stripe/key | onecli vaults items add --vault Production \
    --name Stripe --host api.stripe.com

  # A key sent in its own header, or as a URL parameter
  onecli vaults items add --vault Production --name Resend \
    --host api.resend.com --header X-Api-Key < resend.key
  onecli vaults items add --vault Production --name Maps \
    --host maps.googleapis.com --param key < maps.key

  # An Anthropic key for coding agents
  onecli vaults items add --vault Production --provider anthropic < claude.key`,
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
	addDryRunFlag(cmd, &o.DryRun)
	_ = cmd.RegisterFlagCompletionFunc("provider", cobra.FixedCompletions(llmProviders, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// newItem builds the request from the flags, with the value still unread.
func (o *addItemOptions) newItem() (api.NewItem, error) {
	if o.Provider != "" {
		if !contains(llmProviders, o.Provider) {
			return api.NewItem{}, validationErr("invalid provider: use " + strings.Join(llmProviders, " or "))
		}
		if o.Name != "" {
			if err := checkVaultName(o.Name); err != nil {
				return api.NewItem{}, err
			}
		}
		return api.NewItem{Kind: "llm_key", Name: o.Name, Provider: o.Provider}, nil
	}
	if o.Name == "" {
		return api.NewItem{}, validationErr("an API key needs --name")
	}
	if err := checkVaultName(o.Name); err != nil {
		return api.NewItem{}, err
	}
	if strings.TrimSpace(o.Host) == "" || strings.ContainsAny(o.Host, " /\t") || len(o.Host) > 1000 {
		return api.NewItem{}, validationErr("invalid host: give a host name like api.example.com, without a scheme or a path")
	}
	if len(o.Path) > 1000 || strings.ContainsAny(o.Path, " \t") {
		return api.NewItem{}, validationErr("invalid path: give a path like /v1/*")
	}
	sentAs, err := o.injection()
	if err != nil {
		return api.NewItem{}, err
	}
	return api.NewItem{Kind: "api_key", Name: o.Name, HostPattern: o.Host, PathPattern: o.Path, Injection: sentAs}, nil
}

// injection is how an API key is sent, checked as the dashboard checks it.
func (o *addItemOptions) injection() (*api.Injection, error) {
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

func (o *addItemOptions) run(cmd *cobra.Command) error {
	f := o.f
	if err := refuseEmpty(cmd, "name", "host", "path", "header", "param", "path-template", "provider"); err != nil {
		return err
	}
	in, err := o.newItem()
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
	path := "/v2/vaults/" + vaultID + "/items"
	if o.DryRun {
		// The value is not even read: a dry run never holds it.
		in.Value = api.Hidden
		return f.Printer().DryRun("Would add the key, with the value read from standard input or a prompt",
			map[string]any{"method": "POST", "path": path, "body": in})
	}
	// From a terminal the value is asked for without echo; otherwise it is
	// all of standard input.
	value, err := f.Streams.ReadSecret("Value (input is hidden): ")
	if err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(value) == "":
		return validationErr("no value: give it on standard input, or type it at the prompt")
	case len(value) > maxValueBytes:
		return validationErr(fmt.Sprintf("the value is longer than %d bytes", maxValueBytes))
	}
	in.Value = value
	it, err := client.AddItem(cmd.Context(), vaultID, in)
	if err != nil {
		return ownerFail(err)
	}
	return f.Printer().Print(toItemOut(it), changedItem("Added"))
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func newItemsRenameCmd(f *Factory) *cobra.Command {
	var name string
	var dryRun bool
	cmd := &cobra.Command{
		Use:     "rename <item> --name <name>",
		Short:   "Rename an item",
		Example: `  onecli vaults items rename itm_123 --name "Stripe live"`,
		Args:    exactArgs("<item>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkID(args[0]); err != nil {
				return err
			}
			if err := checkVaultName(name); err != nil {
				return err
			}
			return changeItem(cmd, f, args[0], api.ItemChange{Name: name}, dryRun, "Renamed")
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "The item's new `name`")
	_ = cmd.MarkFlagRequired("name")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newItemsMoveCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "move <item> --vault <vault>",
		Short: "Move a key to another vault",
		Long: "Move a key to another vault: the agents of that vault can use it, and the\n" +
			"agents of the old one cannot. Apps cannot move.\n" + vaultArgHelp,
		Example: `  onecli vaults items move itm_123 --vault Production`,
		Args:    exactArgs("<item>"),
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
			return changeItem(cmd, f, args[0], api.ItemChange{VaultID: vaultID}, dryRun, "Moved")
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` to move the key to")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// changeItem sends one change to an item and prints the item after it.
func changeItem(cmd *cobra.Command, f *Factory, id string, change api.ItemChange, dryRun bool, verb string) error {
	client, err := f.ownerClient()
	if err != nil {
		return err
	}
	if dryRun {
		return f.Printer().DryRun("Would change the item", map[string]any{
			"method": "PATCH", "path": "/v2/items/" + id, "body": change})
	}
	it, err := client.ChangeItem(cmd.Context(), id, change)
	if err != nil {
		return ownerFail(err)
	}
	return f.Printer().Print(toItemOut(it), changedItem(verb))
}

func newItemsDeleteCmd(f *Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete <item>",
		Short: "Delete an item",
		Long: `Delete an item: agents can no longer use it. It can be restored from the
vault's page for 30 days, then it is gone for good.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli vaults items delete itm_123
  onecli vaults items delete itm_123 --yes`,
		Args: exactArgs("<item>"),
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
				return f.Printer().DryRun("Would delete the item", map[string]any{"method": "DELETE", "path": "/v2/items/" + id})
			}
			question := "Delete item " + id + "? Agents can no longer use it."
			if f.canPrompt() && !yes {
				if it, err := client.Item(cmd.Context(), id); err == nil {
					question = "Delete " + quote(it.Name) + " (" + id + ")? Agents can no longer use it."
				}
			}
			if err := f.confirm(yes, question); err != nil {
				return err
			}
			if err := client.DeleteItem(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Deleted item"))
		},
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
