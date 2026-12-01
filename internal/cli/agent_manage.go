package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/validate"
	"github.com/spf13/cobra"
)

// disconnectOptions are `onecli disconnect`: remove this agent, then
// delete agent.env. An agent's own credential cannot remove an agent: that
// call takes a person's key (DELETE /v2/agents/{id}). With no key,
// agent.env is still deleted, and the answer says the agent was not removed.
type disconnectOptions struct {
	f *Factory

	KeepRemote bool
	DryRun     bool
	Quiet      string
}

func newDisconnectCmd(f *Factory) *cobra.Command {
	o := &disconnectOptions{f: f}
	cmd := &cobra.Command{
		Use:   "disconnect",
		Short: "Disconnect this agent",
		Long: `Disconnect this agent: remove it on the server, undo 'onecli attach', and
delete agent.env and the profile line that reads it.

Removing the agent on the server takes a person's key (onecli login). With
none, everything here is still deleted and the answer says the agent was
not removed: a person disconnects it on the vault's Agents tab.

To disconnect another agent, as its owner: onecli agents disconnect <agent>.`,
		Example: `  onecli disconnect
  onecli disconnect --local-only
  onecli disconnect --dry-run`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error { return o.run(cmd.Context()) },
	}
	cmd.Flags().BoolVar(&o.KeepRemote, "local-only", false, "Only delete agent.env and the profile line; do not ask the server to remove the agent")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show what would be removed, without doing it")
	addQuietFlag(cmd, &o.Quiet)
	return cmd
}

var disconnectView = output.Message(func(r disconnectResult, st output.Style) string {
	var b strings.Builder
	switch {
	case r.RemoteRemoved:
		b.WriteString(st.Success("Disconnected agent "+r.AgentID) + "\n")
	case r.AgentID != "":
		b.WriteString(st.Warning("Agent "+r.AgentID+" was not removed on the server: "+r.RemoteReason) + "\n")
	default:
		b.WriteString(st.Warning("No agent was removed on the server: "+r.RemoteReason) + "\n")
	}
	if r.AgentEnvDeleted {
		b.WriteString(st.Success("Deleted agent.env") + "\n")
	}
	if r.ProfileUpdated {
		b.WriteString(st.Success("Removed the line that reads it from your shell profile") + "\n")
	}
	for _, d := range r.Detached {
		b.WriteString(st.Success("Undid attach in "+d) + "\n")
	}
	if r.Next != "" {
		b.WriteString("\n" + r.Next + "\n")
	}
	return b.String()
})

type disconnectResult struct {
	AgentID         string   `json:"agent_id"`
	RemoteRemoved   bool     `json:"remote_removed"`
	RemoteReason    string   `json:"remote_reason,omitempty"`
	AgentEnvDeleted bool     `json:"agent_env_deleted"`
	ProfileUpdated  bool     `json:"profile_updated"`
	Detached        []string `json:"detached,omitempty"`
	Next            string   `json:"next,omitempty"`
}

const disconnectByPerson = "a person disconnects this agent on the vault's Agents tab, or run 'onecli login' and then 'onecli disconnect' again"

func (o *disconnectOptions) run(ctx context.Context) error {
	f := o.f
	dir, err := agentenv.Dir()
	if err != nil {
		return err
	}
	envPath := filepath.Join(dir, agentenv.FileName)
	vals, readErr := agentenv.Read(envPath)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", envPath, readErr)
	}
	cred, _ := agentenv.Credential(dir)
	if readErr != nil && cred == "" {
		return notConnected("nothing to disconnect: no agent.env and no ONECLI_AGENT_CREDENTIAL")
	}
	client := f.AgentAPI()

	agentID := vals["ONECLI_AGENT_ID"]
	if agentID == "" && cred != "" && !o.KeepRemote {
		if self, err := client.Me(ctx, cred); err == nil {
			agentID = self.ID
		}
	}
	if agentID != "" {
		if err := validate.ResourceID(agentID); err != nil {
			return fmt.Errorf("agent.env holds an agent id that is not safe to use: %w", err)
		}
	}
	key := ""
	if !o.KeepRemote {
		key = f.PersonKey()
	}

	if o.DryRun {
		payload := map[string]any{"agent_env": envPath, "agent_id": agentID}
		if !o.KeepRemote && agentID != "" && key != "" {
			payload["request"] = map[string]any{"method": "DELETE", "path": "/v2/agents/" + agentID}
		}
		return f.Printer().DryRun("Would remove this agent and delete agent.env", payload)
	}

	res := disconnectResult{AgentID: agentID}
	// A person's key when one is stored; else the agent's own credential.
	// Today the server takes only a person's key for this call, so the
	// agent's credential is refused, and agent.env is deleted all the same.
	bearer, byAgent := key, false
	if bearer == "" {
		bearer, byAgent = cred, true
	}
	switch {
	case o.KeepRemote:
		res.RemoteReason = "--local-only"
	case agentID == "":
		res.RemoteReason = "the agent's id is not known: agent.env has none and the server did not say"
	case bearer == "":
		res.RemoteReason = "no credential to ask the server with"
		res.Next = disconnectByPerson
	default:
		err := client.DeleteAgent(ctx, bearer, agentID)
		var e *agentapi.Error
		switch {
		case err == nil:
			res.RemoteRemoved = true
		case errors.As(err, &e) && e.StatusCode == http.StatusNotFound:
			// Gone already: nothing is left to remove.
			res.RemoteRemoved = true
			res.RemoteReason = "the agent was gone already"
		case byAgent && errors.As(err, &e) && (e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden):
			res.RemoteReason = "the server did not let this agent remove itself: " + e.Message
			res.Next = disconnectByPerson
		default:
			// Keep agent.env: the agent still exists, and its file is how
			// a retry finds it.
			return agentFail(err)
		}
	}

	// Undo attach first, while agent.env still names the values it wrote.
	if home, err := os.UserHomeDir(); err == nil {
		pairs := make([][2]string, 0, len(vals))
		for k, v := range vals {
			pairs = append(pairs, [2]string{k, v})
		}
		res.Detached = detachAll(home, pairs)
	}
	if err := os.Remove(envPath); err == nil {
		res.AgentEnvDeleted = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("deleting %s: %w", envPath, err)
	}
	if profile, err := agentenv.ProfilePath(); err == nil {
		if changed, err := agentenv.RemoveProfileLine(profile, envPath); err == nil {
			res.ProfileUpdated = changed
		}
	}
	if res.Next == "" && f.Getenv(agentenv.CredentialVar) != "" {
		res.Next = "ONECLI_AGENT_CREDENTIAL is still set in this shell: unset it, or open a new shell"
	}
	return f.print(res, disconnectView, o.Quiet)
}

func newRequestCmd(f *Factory) *cobra.Command {
	var quiet string
	cmd := &cobra.Command{
		Use:   "request <service>",
		Short: "Ask your person for an item this agent lacks",
		Long: `Make the link your person opens to add an item this agent lacks: an app
to connect (github, gmail) or a key for a host (api.example.com). It sends
nothing and changes nothing. Never ask your person for the key itself.`,
		Example: `  onecli request github
  onecli request api.example.com --fields url`,
		Args: exactArgs("<service>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runRequest(cmd.Context(), f, args[0], quiet)
		},
	}
	addQuietFlag(cmd, &quiet)
	return cmd
}

var requestView = output.Message(func(r requestResult, st output.Style) string {
	link := r.URL
	if link == "" {
		link = r.Path
	}
	text := "Ask your person to open this link and add an item for " + r.Service + ":\n  " + st.Cyan(link) + "\n"
	if r.Note != "" {
		text += st.Dim(r.Note) + "\n"
	}
	return text
})

var serviceRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// appIDRE is an app id from the registry (gmail, google-calendar): no dot,
// so never a host. Only an app id gets the app's connect step.
var appIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

type requestResult struct {
	Service string `json:"service"`
	VaultID string `json:"vault_id"`
	URL     string `json:"url,omitempty"`
	Path    string `json:"path"`
	Message string `json:"message"`
	Note    string `json:"note,omitempty"`
}

func runRequest(ctx context.Context, f *Factory, rawService, quiet string) error {
	service := strings.ToLower(strings.TrimSpace(rawService))
	if !serviceRE.MatchString(service) {
		return validationErr("invalid service: use a name like github or a host like api.example.com")
	}
	cred, _, err := agentCredential()
	if err != nil {
		return err
	}
	client := f.AgentAPI()
	self, err := client.Me(ctx, cred)
	if err != nil {
		return agentFail(err)
	}
	if err := validate.ResourceID(self.Vault.ID); err != nil {
		return fmt.Errorf("the server's vault id is not safe to use: %w", err)
	}
	// The vault's own page is /o/<org>/v/<vault>, and an agent cannot read
	// its organization. /w/<vault> opens the same vault for a person who can
	// use it. For an app, the link opens that app's connect step, the same
	// link the gateway gives in app_not_connected, so the account connected
	// through it is switched on for this agent.
	path := "/w/" + url.PathEscape(self.Vault.ID)
	if appIDRE.MatchString(service) {
		q := url.Values{}
		q.Set("connect", service)
		q.Set("source", "agent")
		if self.Name != "" {
			q.Set("agent_name", self.Name)
		}
		if self.ID != "" {
			q.Set("agent_id", self.ID)
		}
		path += "/connections?" + q.Encode()
	}
	res := requestResult{
		Service: service,
		VaultID: self.Vault.ID,
		Path:    path,
		Message: fmt.Sprintf("Ask your person to add an item for %s to the vault %s. Open the url in their browser if you can, in double quotes since it holds & (open \"<url>\" on macOS, xdg-open \"<url>\" on Linux, start \"\" \"<url>\" on Windows), and always show it to them too, in case the browser did not open. Do not ask for a key.", service, self.Vault.Name),
	}
	if origin, err := client.AppOrigin(ctx); err == nil {
		res.URL = origin + path
	} else {
		res.Note = "the dashboard's address is not known: open this path on your OneCLI dashboard"
	}
	return f.print(res, requestView, quiet)
}
