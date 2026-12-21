package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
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
	// Rest is set while the gateway skips the key, null otherwise.
	Rest *llmRestOut `json:"rest"`
}

// llmRestOut is a key's rest: until when (ISO 8601) and why, a code or
// null when the gateway did not say.
type llmRestOut struct {
	Until  string  `json:"until"`
	Reason *string `json:"reason"`
}

// toLlmOrderOut is an order with each key's rest, by service ID: none when
// rests is nil.
func toLlmOrderOut(o api.LlmKeyOrder, rests map[string]api.LlmKeyRest) llmOrderOut {
	out := llmOrderOut{Provider: o.Provider, Custom: o.Custom, Services: make([]llmOrderServiceOut, len(o.Services))}
	for i, s := range o.Services {
		out.Services[i] = llmOrderServiceOut{ID: s.ID, Name: s.Name, Plan: s.Plan, Shared: s.Shared, Enabled: s.Enabled}
		if r, ok := rests[s.ID]; ok {
			out.Services[i].Rest = &llmRestOut{Until: r.Until, Reason: r.Reason}
		}
	}
	return out
}

// readRests starts reading which of a vault's LLM keys rest, to show beside
// its order. The function it returns waits for the answer: each rest by
// service ID, or false when they could not be read.
func readRests(ctx context.Context, client *api.Client, vaultID string) func() (map[string]api.LlmKeyRest, bool) {
	var rests []api.LlmKeyRest
	var err error
	var wg sync.WaitGroup
	wg.Go(func() { rests, err = client.LlmKeyRests(ctx, vaultID) })
	return func() (map[string]api.LlmKeyRest, bool) {
		wg.Wait()
		if err != nil {
			return nil, false
		}
		byID := make(map[string]api.LlmKeyRest, len(rests))
		for _, r := range rests {
			byID[r.ServiceID] = r
		}
		return byID, true
	}
}

// warnNoRests says the order is shown without its rests.
func warnNoRests(f *Factory) {
	f.Printer().Warn("could not read which keys are resting: the order is shown without them")
}

// restReasonWords is a rest's reason code as a person reads it.
var restReasonWords = map[string]string{
	"plan_limit_reached": "usage limit reached",
	"rate_limited":       "rate limited",
	"key_refused":        "refused: sign in again or replace it",
	"no_credit":          "out of credit",
}

// restNote is how a rest reads at a terminal: "resting until 15:40 (usage
// limit reached)", in local time, with the day when it is not today.
func restNote(r llmRestOut, now time.Time) string {
	note := "resting"
	if t, err := time.Parse(time.RFC3339, r.Until); err == nil {
		t, now = t.Local(), now.Local()
		if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
			note += " until " + t.Format("15:04")
		} else {
			note += " until " + t.Format("Mon 2 Jan 15:04")
		}
	}
	if r.Reason != nil {
		if w, ok := restReasonWords[*r.Reason]; ok {
			note += " (" + w + ")"
		}
	}
	return note
}

// llmOrderText is how one provider's order reads at a terminal.
func llmOrderText(o llmOrderOut, st output.Style) string {
	return llmOrderTextAt(o, st, time.Now())
}

// llmOrderTextAt is llmOrderText with the time now, for the rests.
func llmOrderTextAt(o llmOrderOut, st output.Style, now time.Time) string {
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
		if s.Rest != nil {
			notes = append(notes, restNote(*s.Rest, now))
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
key before a shared one. Only Anthropic keys take part.

A key the gateway moved past rests for a while: 'list' shows until when
and why, and 'wake' puts it back in the order before then.`
	cmd.Example = `  onecli vaults llm-order list --vault Production
  onecli vaults llm-order set --vault Production "Claude Max" "Claude API"
  onecli vaults llm-order wake --vault Production "Claude Max"
  onecli vaults llm-order reset --vault Production`
	cmd.AddCommand(
		newLlmOrderListCmd(f),
		newLlmOrderSetCmd(f),
		newLlmOrderResetCmd(f),
		newLlmOrderWakeCmd(f),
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
			"provider, and whether it is the default order or a custom one. A key\n" +
			"that is resting shows until when, in local time, and why: the\n" +
			"gateway skips it until then. In JSON each key has 'rest', with\n" +
			"'until' and 'reason', or null.\n" + vaultArgHelp,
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
			// The rests are read alongside the order: without them the
			// order still prints, with a warning.
			rests := readRests(cmd.Context(), client, id)
			orders, err := client.LlmKeyOrders(cmd.Context(), id)
			byID, restsRead := rests()
			if err != nil {
				return ownerFail(err)
			}
			if !restsRead {
				warnNoRests(f)
			}
			list := make([]llmOrderOut, len(orders))
			for i, o := range orders {
				list[i] = toLlmOrderOut(o, byID)
			}
			return f.Printer().Print(list, llmOrderListView)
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
It prints the new order as 'list' does, resting keys included.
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
			rests := readRests(cmd.Context(), client, vaultID)
			order, err := client.SetLlmKeyOrder(cmd.Context(), vaultID, provider, ids)
			byID, restsRead := rests()
			if err != nil {
				return orderFail(err)
			}
			if !restsRead {
				warnNoRests(f)
			}
			return f.Printer().Print(toLlmOrderOut(order, byID), llmOrderView)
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

func newLlmOrderWakeCmd(f *Factory) *cobra.Command {
	var vault string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "wake --vault <vault> <key>",
		Short: "Put a resting LLM key back in the order now",
		Long: `Put a resting LLM key back in the order: the gateway tries it again on
the next call instead of waiting for its rest to end. A key that is not
resting is fine. A shared key's rest is the organization's: waking it
here wakes it in every vault.

<key> is the id or the exact name of a key in the vault's order, as
'onecli vaults llm-order list' shows it.`,
		Example: `  onecli vaults llm-order wake --vault Production "Claude Max"
  onecli vaults llm-order wake --vault Production svc_123 --dry-run`,
		Args: func(cmd *cobra.Command, got []string) error {
			if len(got) != 1 {
				return usageErr(cmd, "give one <key>: "+cmd.UseLine())
			}
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := strings.TrimSpace(args[0])
			if ref == "" || textLength(ref) > 255 || validate.NoControlChars(ref) != nil {
				return validationErr("invalid key: give its id or its exact name")
			}
			client, err := f.ownerClient()
			if err != nil {
				return err
			}
			vaultID, err := resolveVaultID(cmd.Context(), client, vault)
			if err != nil {
				return err
			}
			orders, err := client.LlmKeyOrders(cmd.Context(), vaultID)
			if err != nil {
				return ownerFail(err)
			}
			key, err := pickOrderKey(orders, ref)
			if err != nil {
				return err
			}
			if dryRun {
				return f.Printer().DryRun("Would wake "+output.Clean(key.Name),
					llmOrderCall{Method: "DELETE", Path: "/v2/vaults/" + vaultID + "/llm-key-rests/" + key.ID})
			}
			if err := client.WakeLlmKey(cmd.Context(), vaultID, key.ID); err != nil {
				return ownerFail(err)
			}
			return f.Printer().Print(llmWakeOut{ID: key.ID, Name: key.Name, Woken: true},
				output.Message(func(r llmWakeOut, st output.Style) string {
					return st.Success("Woke "+output.Clean(r.Name)+". It is back in the order for the next call.") + "\n"
				}))
		},
	}
	addVaultFlag(cmd, &vault, "The `vault` whose key to wake")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// pickOrderKey is the one key among the vault's orders that ref names: its
// id, else its exact name. What was typed is not repeated in an error.
func pickOrderKey(orders []api.LlmKeyOrder, ref string) (api.LlmKeyOrderService, error) {
	var byName []api.LlmKeyOrderService
	for _, o := range orders {
		for _, s := range o.Services {
			if s.ID == ref {
				return s, nil
			}
			if s.Name == ref {
				byName = append(byName, s)
			}
		}
	}
	switch len(byName) {
	case 1:
		return byName[0], nil
	case 0:
		return api.LlmKeyOrderService{}, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg:    "no LLM key in the vault's order has that id or name",
			action: "see the keys with 'onecli vaults llm-order list --vault <vault>'"}
	default:
		return api.LlmKeyOrderService{}, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg:    "more than one LLM key in the vault's order has that name",
			action: "give the key's id: 'onecli vaults llm-order list --vault <vault>' shows it"}
	}
}

// llmWakeOut is what wake prints.
type llmWakeOut struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Woken bool   `json:"woken"`
}
