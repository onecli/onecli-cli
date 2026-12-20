package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// llmOrderProviders are the providers whose keys a vault puts in order.
var llmOrderProviders = []string{"anthropic"}

// llmOrderOut is one provider's key order as a command prints it.
type llmOrderOut struct {
	Provider string               `json:"provider"`
	Custom   bool                 `json:"custom"`
	Services []llmOrderServiceOut `json:"services"`
}

// llmOrderServiceOut is one key at its place in the order.
type llmOrderServiceOut struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Plan    string `json:"plan"`
	Shared  bool   `json:"shared"`
	Enabled bool   `json:"enabled"`
}

func toLlmOrderOut(o api.LlmKeyOrder) llmOrderOut {
	out := llmOrderOut{Provider: o.Provider, Custom: o.Custom, Services: make([]llmOrderServiceOut, len(o.Services))}
	for i, s := range o.Services {
		out.Services[i] = llmOrderServiceOut(s)
	}
	return out
}

// llmOrderText is how one provider's order reads at a terminal.
func llmOrderText(o llmOrderOut, st output.Style) string {
	var b strings.Builder
	which := "default order"
	if o.Custom {
		which = "custom order"
	}
	b.WriteString(st.Bold(providerTitle(o.Provider)) + " " + st.Dim("("+which+")") + "\n")
	if len(o.Services) == 0 {
		b.WriteString("  No keys of this provider in the vault.\n")
		return b.String()
	}
	for i, s := range o.Services {
		plan := "API key"
		if s.Plan == "subscription" {
			plan = "Subscription"
		}
		var notes []string
		if s.Shared {
			notes = append(notes, "shared")
		}
		if !s.Enabled {
			notes = append(notes, "off")
		}
		line := fmt.Sprintf("  %d. %s  %s  %s", i+1, output.Clean(s.Name), plan, st.Dim(output.Clean(s.ID)))
		if len(notes) > 0 {
			line += "  " + st.Yellow(strings.Join(notes, ", "))
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// providerTitle is a provider's name as a person reads it.
func providerTitle(p string) string {
	if p == "anthropic" {
		return "Anthropic"
	}
	return output.Clean(p)
}

var llmOrderListView = output.Message(func(list []llmOrderOut, st output.Style) string {
	parts := make([]string, len(list))
	for i, o := range list {
		parts[i] = llmOrderText(o, st)
	}
	return strings.Join(parts, "\n")
})

var llmOrderView = output.Message(llmOrderText)

func newVaultLlmOrderCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("llm-order", "Choose which LLM key the gateway tries first")
	cmd.Long = `Choose the order the gateway tries a vault's LLM keys in. A call that
names no key gets the first key in the order that is not resting. When a
key is out of quota, refused or out of credit, the gateway moves the same
model call to the next key whose permission is allow.

The default order is subscriptions first, then API keys, the vault's own
key before a shared one. Only Anthropic keys take part.`
	cmd.Example = `  onecli vaults llm-order list --vault Production
  onecli vaults llm-order set --vault Production "Claude Max" "Claude API"
  onecli vaults llm-order reset --vault Production`
	cmd.AddCommand(
		newLlmOrderListCmd(f),
		newLlmOrderSetCmd(f),
		newLlmOrderResetCmd(f),
	)
	return cmd
}

// addProviderFlag adds --provider, anthropic unless set.
func addProviderFlag(cmd *cobra.Command, provider *string) {
	cmd.Flags().StringVar(provider, "provider", "anthropic", "The LLM `provider` whose keys to order")
	_ = cmd.RegisterFlagCompletionFunc("provider", cobra.FixedCompletions(llmOrderProviders, cobra.ShellCompDirectiveNoFileComp))
}

// checkOrderProvider refuses a provider whose keys take no order.
func checkOrderProvider(p string) error {
	if !slices.Contains(llmOrderProviders, p) {
		return validationErr("invalid provider: use " + strings.Join(llmOrderProviders, " or "))
	}
	return nil
}

func newLlmOrderListCmd(f *Factory) *cobra.Command {
	var vault string
	cmd := &cobra.Command{
		Use:   "list --vault <vault>",
		Short: "Show the order of a vault's LLM keys",
		Long: "Show the order the gateway tries a vault's LLM keys in, for each\n" +
			"provider, and whether it is the default order or a custom one.\n" + vaultArgHelp,
		Example: `  onecli vaults llm-order list --vault Production`,
		Args:    exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			id, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			orders, err := client.LlmKeyOrders(cmd.Context(), id)
			if err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(mapRows(orders, toLlmOrderOut), llmOrderListView)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` whose keys to show")
	return cmd
}

func newLlmOrderSetCmd(f *Factory) *cobra.Command {
	var vault, provider string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "set --vault <vault> <service>...",
		Short: "Set the order of a vault's LLM keys",
		Long: `Set the order the gateway tries a vault's LLM keys in: the first one
named is tried first. Name every key of the provider in the vault, each
once, including shared ones. 'onecli vaults llm-order list' shows them.
` + serviceArgHelp,
		Example: `  onecli vaults llm-order set --vault Production "Claude Max" "Claude API"
  onecli vaults llm-order set --vault Production <service> <service> --dry-run`,
		Args: func(cmd *cobra.Command, got []string) error {
			if len(got) == 0 {
				return usageErr(cmd, "missing <service>: "+cmd.UseLine())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOrderProvider(provider); err != nil {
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
			ids, err := resolveServiceIDs(cmd.Context(), client, vaultID, args)
			if err != nil {
				return err
			}
			if len(ids) != len(args) {
				return validationErr("a key is named twice: name each key once")
			}
			if dryRun {
				return f.Printer().DryRun("Would set the order of the vault's "+providerTitle(provider)+" keys",
					llmOrderCall{Method: "PUT", Path: llmOrderPath(vaultID, provider), Body: &api.LlmKeyOrderInput{ServiceIDs: ids}})
			}
			order, err := client.SetLlmKeyOrder(cmd.Context(), vaultID, provider, ids)
			if err != nil {
				return orderFail(err)
			}
			return f.Printer().Print(toLlmOrderOut(order), llmOrderView)
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` whose keys to order")
	addProviderFlag(cmd, &provider)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// orderFail is a refused order: a conflict means the vault's keys are not
// the ones named, so the next step is to read them again.
func orderFail(err error) error {
	err = ownerFail(err)
	if ce, ok := errors.AsType[*cliError](err); ok && ce.exit == exitcode.Conflict {
		ce.action = "the vault's keys changed: see them with 'onecli vaults llm-order list --vault <vault>', then set the order again with every key"
	}
	return err
}

func newLlmOrderResetCmd(f *Factory) *cobra.Command {
	var vault, provider string
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "reset --vault <vault>",
		Short: "Put a vault's LLM keys back in the default order",
		Long: `Put a vault's LLM keys back in the default order: subscriptions first,
then API keys, the vault's own key before a shared one.

It asks first. Where no one can be asked, it needs --yes.`,
		Example: `  onecli vaults llm-order reset --vault Production
  onecli vaults llm-order reset --vault Production --yes`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOrderProvider(provider); err != nil {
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
			if dryRun {
				return f.Printer().DryRun("Would put the vault's "+providerTitle(provider)+" keys back in the default order",
					llmOrderCall{Method: "DELETE", Path: llmOrderPath(vaultID, provider)})
			}
			if err := f.confirm(yes, "Put the "+providerTitle(provider)+" keys of vault "+vaultID+
				" back in the default order? The custom order is lost."); err != nil {
				return err
			}
			if err := client.ResetLlmKeyOrder(cmd.Context(), vaultID, provider); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(llmOrderResetOut{Provider: provider, Reset: true},
				output.Message(func(r llmOrderResetOut, st output.Style) string {
					return st.Success(providerTitle(r.Provider)+" keys are back in the default order") + "\n"
				}))
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` whose order to reset")
	addProviderFlag(cmd, &provider)
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// llmOrderCall is the call a dry run would make.
type llmOrderCall struct {
	Method string                `json:"method"`
	Path   string                `json:"path"`
	Body   *api.LlmKeyOrderInput `json:"body,omitempty"`
}

// llmOrderPath is the route of one provider's order in a vault.
func llmOrderPath(vaultID, provider string) string {
	return "/v2/vaults/" + vaultID + "/llm-key-order/" + provider
}

// llmOrderResetOut is what reset prints.
type llmOrderResetOut struct {
	Provider string `json:"provider"`
	Reset    bool   `json:"reset"`
}
