package cli

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// The password managers a vault connects to: the word a person types
// (--from, --provider), and the provider the API names.
const (
	fromOnePassword     = "1password"
	fromBitwarden       = "bitwarden"
	providerOnePassword = "onepassword"
	providerBitwarden   = "bitwarden"
)

// sourceWords are the words --from and --provider take.
var sourceWords = []string{fromOnePassword, fromBitwarden}

// providerOf is the API's provider for a word a person typed, "" for none.
func providerOf(word string) string {
	switch word {
	case fromOnePassword:
		return providerOnePassword
	case fromBitwarden:
		return providerBitwarden
	}
	return ""
}

// providerName names a provider for a person.
func providerName(provider string) string {
	switch provider {
	case providerOnePassword:
		return "1Password"
	case providerBitwarden:
		return "Bitwarden"
	}
	return output.Clean(provider)
}

// The fields of a Bitwarden item a key can read.
var bitwardenFields = []string{"password", "username"}

// bitwardenItemRE is a Bitwarden item id, as the API takes it.
var bitwardenItemRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// checkOnePasswordRef checks an op:// reference as the API does:
// op://<vault>/<item>/<field> or op://<vault>/<item>/<section>/<field>.
func checkOnePasswordRef(ref string) error {
	bad := validationErr("invalid --ref: give a 1Password reference like op://<vault>/<item>/<field>")
	rest, ok := strings.CutPrefix(ref, "op://")
	if !ok || len(ref) > 1024 || strings.ContainsAny(ref, "?#") || strings.ContainsFunc(ref, unicode.IsControl) {
		return bad
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 || len(parts) > 4 {
		return bad
	}
	for _, p := range parts {
		if p == "" || len(p) > 256 {
			return bad
		}
	}
	return nil
}

// sourceFlags are --from and what goes with it: where a key reads its
// value, in place of a value read from standard input.
type sourceFlags struct {
	From  string
	Ref   string
	Item  string
	Field string
	Find  string
}

// addSourceFlags adds --from, --ref, --item, --field and --find.
func addSourceFlags(cmd *cobra.Command, s *sourceFlags) {
	fl := cmd.Flags()
	fl.StringVar(&s.From, "from", "", "Read the value from this connected password `manager`: 1password or bitwarden")
	fl.StringVar(&s.Ref, "ref", "", "With --from 1password: the `reference` op://<vault>/<item>/<field>")
	fl.StringVar(&s.Item, "item", "", "With --from bitwarden: the item's `id`")
	fl.StringVar(&s.Find, "find", "", "With --from bitwarden: find the item for this `website`, approved on your computer")
	fl.StringVar(&s.Field, "field", "", "With --from bitwarden: the `field` to read, password or username (unset: password)")
	cmd.MarkFlagsMutuallyExclusive("ref", "item", "find")
	_ = cmd.RegisterFlagCompletionFunc("from", cobra.FixedCompletions(sourceWords, cobra.ShellCompDirectiveNoFileComp))
	_ = cmd.RegisterFlagCompletionFunc("field", cobra.FixedCompletions(bitwardenFields, cobra.ShellCompDirectiveNoFileComp))
}

// set reports whether the value comes from a password manager.
func (s sourceFlags) set() bool { return s.From != "" }

// check refuses flags that do not go together, before any call.
func (s sourceFlags) check() error {
	if !s.set() {
		if s.Ref != "" || s.Item != "" || s.Find != "" || s.Field != "" {
			return validationErr("--ref, --item, --find and --field go with --from")
		}
		return nil
	}
	switch providerOf(s.From) {
	case providerOnePassword:
		if s.Item != "" || s.Find != "" || s.Field != "" {
			return validationErr("--item, --find and --field go with --from bitwarden: a 1Password item is named by --ref")
		}
		if s.Ref == "" {
			return validationErr("--from 1password needs --ref op://<vault>/<item>/<field>")
		}
		return checkOnePasswordRef(s.Ref)
	case providerBitwarden:
		if s.Ref != "" {
			return validationErr("--ref goes with --from 1password: a Bitwarden item is named by --item or --find")
		}
		if s.Field != "" && !slices.Contains(bitwardenFields, s.Field) {
			return validationErr("invalid --field: use password or username")
		}
		switch {
		case s.Item != "":
			if !bitwardenItemRE.MatchString(s.Item) {
				return validationErr("invalid --item: give the Bitwarden item's id")
			}
		case s.Find != "":
			if len(s.Find) > 253 || strings.ContainsAny(s.Find, " \t") || validate.NoControlChars(s.Find) != nil {
				return validationErr("invalid --find: give a website like github.com")
			}
		default:
			return validationErr("--from bitwarden needs --item <id> or --find <website>")
		}
		return nil
	}
	return validationErr("invalid --from: use " + strings.Join(sourceWords, " or "))
}

// field is the Bitwarden field to read.
func (s sourceFlags) field() string {
	if s.Field == "" {
		return "password"
	}
	return s.Field
}

// planned is the source as a dry run shows it: --find is not looked up.
func (s sourceFlags) planned() *api.ServiceSource {
	switch {
	case providerOf(s.From) == providerOnePassword:
		return &api.ServiceSource{Provider: providerOnePassword, Ref: s.Ref}
	case s.Item != "":
		return &api.ServiceSource{Provider: providerBitwarden, Ref: "bw://" + s.Item + "/" + s.field()}
	}
	return &api.ServiceSource{Provider: providerBitwarden, Ref: "bw://<the item found for " + output.Clean(s.Find) + ">/" + s.field()}
}

// resolve is the source to send: for --find, the item the vault's
// Bitwarden finds for the website (its person approves on their computer).
// Never a value: the answer holds names and a reference only.
func (s sourceFlags) resolve(ctx context.Context, client *api.Client, vaultID string) (*api.ServiceSource, error) {
	if s.Find == "" {
		return s.planned(), nil
	}
	sources, err := client.Sources(ctx, vaultID)
	if err != nil {
		return nil, ownerFail(err)
	}
	i := slices.IndexFunc(sources, func(src api.Source) bool { return src.Provider == providerBitwarden })
	if i < 0 {
		return nil, notConnectedErr(providerBitwarden)
	}
	entries, err := client.SourceEntries(ctx, sources[i].ID, s.Find)
	if err != nil {
		return nil, ownerFail(err)
	}
	for _, e := range entries {
		if e.Kind == "field" && e.ID == s.field() && e.Ref != nil {
			src := &api.ServiceSource{Provider: providerBitwarden, Ref: *e.Ref}
			if e.Detail != nil && *e.Detail != "" {
				src.Label = []string{*e.Detail, e.Name}
			}
			return src, nil
		}
	}
	return nil, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
		msg:    "No single login found for " + output.Clean(s.Find) + ". If several logins match it, use --item <id> instead.",
		action: "check the website, or find the item's id in Bitwarden and name it: --item <id>"}
}

// notConnectedErr is a vault with no connection to the provider.
func notConnectedErr(provider string) error {
	return &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
		msg:    "this vault has no " + providerName(provider) + " connected",
		action: "connect it: onecli vaults sources connect --vault <vault> --provider " + fromWord(provider)}
}

// fromWord is the word a person types for a provider.
func fromWord(provider string) string {
	if provider == providerOnePassword {
		return fromOnePassword
	}
	return provider
}

// The issues the API names when it refuses a source or a key that reads
// from one, and the next step for each.
var sourceIssueActions = map[string]string{
	"connection_rejected": "the password manager refused the token or pairing code: check it, then connect again",
	"not_found": "the password manager has no such item or field: check the reference " +
		"(Bitwarden: also that its vault is unlocked and you approved the request; a miss is remembered about 30 s)",
	"not_header_safe": "that field holds text that cannot be sent in an HTTP header: pick another field",
	"invalid_ref":     "give a reference like op://<vault>/<item>/<field>, or bw://<item-id>/password",
	"not_connected":   "connect it first: onecli vaults sources connect --vault <vault> --provider <1password|bitwarden>",
	"source_not_connected": "connect the password manager again first: " +
		"onecli vaults sources connect --vault <vault> --provider <1password|bitwarden>",
	"source_key_not_movable": "a key that reads from a password manager stays in its vault: add it again in the other vault",
	"source_not_listable":    "password managers are no longer added to agent sessions: point a key at an item instead",
	"not_supported":          "this password manager is not searched that way",
	// Not reached from the flags: they send a value or a source, never both.
	"value_or_source": "give the value on standard input, or --from with its item, not both",
}

// sourceIssueAction is the next step for a refusal about a source, "" for
// another refusal. The API names these issues on a 409 or a 422 only: an
// issue of the same name on another answer (a 404) keeps its own step.
func sourceIssueAction(e *api.APIError) string {
	if e.StatusCode != http.StatusConflict && e.StatusCode != http.StatusUnprocessableEntity {
		return ""
	}
	for _, issue := range e.Issues {
		if a, ok := sourceIssueActions[issue]; ok {
			return a
		}
	}
	return ""
}

// sourceOut is a password manager connected to a vault.
type sourceOut struct {
	ID              string  `json:"id"`
	VaultID         string  `json:"vault_id"`
	Provider        string  `json:"provider"`
	Name            *string `json:"name"`
	Status          string  `json:"status"`
	Browse          bool    `json:"browse"`
	Search          bool    `json:"search"`
	UsedBy          int     `json:"used_by"`
	LastConnectedAt *string `json:"last_connected_at"`
	CreatedAt       string  `json:"created_at"`
}

func toSourceOut(vaultID string) func(api.Source) sourceOut {
	return func(s api.Source) sourceOut {
		return sourceOut{ID: s.ID, VaultID: vaultID, Provider: s.Provider, Name: s.Name, Status: s.Status,
			Browse: s.Capabilities.Browse, Search: s.Capabilities.Search, UsedBy: s.UsedBy,
			LastConnectedAt: s.LastConnectedAt, CreatedAt: s.CreatedAt}
	}
}

// connectedSourceOut is a source just connected.
type connectedSourceOut struct {
	sourceOut
	// Replaced says the vault's earlier connection to it was replaced.
	Replaced bool `json:"replaced"`
}

var sourcesTable = output.Table(
	output.Column{Title: "Provider", Key: "provider"},
	output.Column{Title: "Name", Key: "name"},
	output.Column{Title: "Id", Key: "id"},
	output.Column{Title: "Status", Key: "status"},
	output.Column{Title: "Keys", Key: "used_by"},
	output.Column{Title: "Last connected", Key: "last_connected_at", Time: true},
).Empty("No password manager connected to this vault. Connect one: onecli vaults sources connect --help")

var connectedSourceView = output.Message(func(s connectedSourceOut, st output.Style) string {
	verb := "Connected "
	if s.Replaced {
		verb = "Replaced the connection to "
	}
	return st.Success(verb+providerName(s.Provider)+" ("+s.ID+") on vault "+s.VaultID) + "\n" +
		st.Dim("Everyone who manages this vault can use anything this account can read.") + "\n"
})

func newVaultSourcesCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("sources", "Manage the password managers a vault reads keys from")
	cmd.Long = `Manage the password managers connected to a vault: 1Password and Bitwarden.
A key of the vault reads its value from an item of one ('onecli vaults
services add --from'): the key holds a reference, and the gateway reads
the value from the password manager when a call needs it.`
	cmd.Example = `  onecli vaults sources list --vault Production
  onecli vaults sources connect --vault Production --provider 1password \
    < token.txt
  onecli vaults sources disconnect <source>`
	cmd.AddCommand(newSourcesListCmd(f), newSourcesConnectCmd(f), newSourcesDisconnectCmd(f))
	return cmd
}

func newSourcesListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list --vault <vault>",
		Short: "List the password managers connected to a vault",
		Long:  "List the password managers connected to a vault, and how many keys read\nfrom each.\n" + vaultArgHelp,
		Example: `  onecli vaults sources list --vault Production
  onecli vaults sources list --vault <vault> --fields id,provider`,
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
			sources, err := client.Sources(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(sources, toSourceOut(id)), sourcesTable)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` to list")
	return cmd
}

func newSourcesConnectCmd(f *Factory) *cobra.Command {
	var vault, provider string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "connect --vault <vault> --provider <provider>",
		Short: "Connect a password manager to a vault",
		Long: `Connect 1Password or Bitwarden to a vault, or replace the vault's
connection to it. Keys of the vault can then read their values from it.

The secret is never taken on the command line, where ps and your shell
history would show it. It is read from standard input, or asked for
without echo in a terminal:

  1password   a service account token
  bitwarden   the pairing code of 'aac listen --psk' on your computer

Everyone who manages this vault can use anything this account can read.
Give it access only to what agents need.

` + vaultArgHelp,
		Example: `  # Asks for the token without echo
  onecli vaults sources connect --vault Production --provider 1password

  # Reads it from a file
  onecli vaults sources connect --vault Production --provider 1password \
    < token.txt
  onecli vaults sources connect --vault Production --provider bitwarden \
    < pairing-code.txt`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			p := providerOf(provider)
			if p == "" {
				return validationErr("invalid --provider: use " + strings.Join(sourceWords, " or "))
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaultID, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			in := api.NewSource{Provider: p}
			path := "/v2/vaults/" + vaultID + "/sources"
			if dryRun {
				// The secret is not even read: a dry run never holds it.
				if p == providerOnePassword {
					in.ServiceAccountToken = api.Hidden
				} else {
					in.PairingCode = api.Hidden
				}
				return f.Printer().DryRun("Would connect "+providerName(p)+", with the secret read from standard input or a prompt",
					map[string]any{"method": "POST", "path": path, "body": in})
			}
			prompt := "Service account token (input is hidden): "
			if p == providerBitwarden {
				prompt = "Pairing code (input is hidden): "
			}
			secret, err := readSecretInput(f, prompt)
			if err != nil {
				return err
			}
			secret = strings.TrimSpace(secret)
			switch {
			case secret == "":
				return validationErr("no secret: give it on standard input, or type it at the prompt")
			case len(secret) > maxValueBytes || strings.ContainsFunc(secret, unicode.IsControl):
				return validationErr("the secret does not look like a token or a pairing code")
			}
			if p == providerOnePassword {
				in.ServiceAccountToken = secret
			} else {
				in.PairingCode = secret
			}
			before, err := client.Sources(cmd.Context(), vaultID)
			if err != nil {
				return ownerFail(err)
			}
			replaced := slices.ContainsFunc(before, func(s api.Source) bool { return s.Provider == p })
			src, err := client.ConnectSource(cmd.Context(), vaultID, in)
			if err != nil {
				return ownerFail(hideSent(err, secret))
			}
			return f.Printer().Print(connectedSourceOut{sourceOut: toSourceOut(vaultID)(src), Replaced: replaced}, connectedSourceView)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` to connect it to")
	cmd.Flags().StringVar(&provider, "provider", "", "The password `manager`: 1password or bitwarden")
	_ = cmd.MarkFlagRequired("provider")
	_ = cmd.RegisterFlagCompletionFunc("provider", cobra.FixedCompletions(sourceWords, cobra.ShellCompDirectiveNoFileComp))
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newSourcesDisconnectCmd(f *Factory) *cobra.Command {
	var vault string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "disconnect <source>",
		Short: "Disconnect a password manager from a vault",
		Long: `Disconnect a password manager from its vault. Every key that reads from it
stops working until it is connected again.

A <source> is its id, or its provider (1password, bitwarden) with --vault.
It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli vaults sources disconnect <source>
  onecli vaults sources disconnect bitwarden --vault Production --yes`,
		Args: exactArgs("<source>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			id := args[0]
			p := providerOf(id)
			switch {
			case p != "" && vault == "":
				return validationErr("a provider names a source with --vault: give --vault <vault>, or the source's id")
			case p != "":
				vaultID, err := resolveVaultID(cmd.Context(), client, vault)
				if err != nil {
					return err
				}
				sources, err := client.Sources(cmd.Context(), vaultID)
				if err != nil {
					return ownerFail(err)
				}
				i := slices.IndexFunc(sources, func(s api.Source) bool { return s.Provider == p })
				if i < 0 {
					return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
						msg:    "this vault has no " + providerName(p) + " connected",
						action: "see its password managers: onecli vaults sources list --vault <vault>"}
				}
				id = sources[i].ID
			case vault != "":
				return validationErr("--vault goes with a provider: a source's id names it alone")
			default:
				if err := checkID(id); err != nil {
					return err
				}
			}
			if dryRun {
				return f.Printer().DryRun("Would disconnect the password manager", map[string]any{"method": "DELETE", "path": "/v2/sources/" + id})
			}
			if err := f.confirm(yes, "Disconnect password manager "+id+"? Every key that reads from it stops working."); err != nil {
				return err
			}
			if err := client.DisconnectSource(cmd.Context(), id); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(deletedOut{ID: id, Deleted: true}, deletedView("Disconnected password manager"))
		},
	}
	cmd.Flags().StringVar(&vault, "vault", "", "With a provider: the `vault` it is connected to (id, name or slug)")
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}
