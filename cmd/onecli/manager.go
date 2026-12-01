package main

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/onecli/onecli-cli/internal/agentapi"
	"github.com/onecli/onecli-cli/internal/agentenv"
	"github.com/onecli/onecli-cli/internal/api"
	"github.com/onecli/onecli-cli/internal/config"
	"github.com/onecli/onecli-cli/pkg/exitcode"
	"github.com/onecli/onecli-cli/pkg/output"
	"github.com/onecli/onecli-cli/pkg/validate"
)

type ManagerCmd struct {
	Vaults ManagerVaultsCmd `cmd:"" help:"Manage vaults."`
	Agents ManagerAgentsCmd `cmd:"" help:"Manage vault agents."`
	Tokens ManagerTokensCmd `cmd:"" help:"Manage one-use connect tokens."`
}

func (c *ManagerCmd) AfterApply(ctx *kong.Context) error {
	for _, p := range ctx.Path {
		if p.Flag != nil && (p.Flag.Name == "vault" || p.Flag.Name == "id" || p.Flag.Name == "name" || p.Flag.Name == "provider") && p.Flag.Target.String() == "" {
			return validationErr("--" + p.Flag.Name + " must not be empty")
		}
	}
	return nil
}

type ManagerVaultsCmd struct {
	List ManagerVaultsListCmd `cmd:"" help:"List every vault you can use."`
}
type ManagerAgentsCmd struct {
	List       ManagerAgentsListCmd       `cmd:"" help:"List agents, optionally on one vault or made by you."`
	Disconnect ManagerAgentsDisconnectCmd `cmd:"" help:"Disconnect an agent by id."`
}
type ManagerTokensCmd struct {
	Create ManagerTokensCreateCmd `cmd:"" help:"Create a one-use connect token."`
	List   ManagerTokensListCmd   `cmd:"" help:"List live one-use connect tokens."`
	Revoke ManagerTokensRevokeCmd `cmd:"" help:"Revoke a live one-use connect token."`
}
type ManagerOutput struct {
	Fields string `help:"Comma-separated fields to include."`
	Quiet  string `help:"Output only the specified field."`
}

// labelRE is a short label the server takes, such as a provider or a kind.
var labelRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// checkLabel refuses a label the server would not take. what names it in
// the error ("provider", "kind").
func checkLabel(what, label string) error {
	if label != "" && !labelRE.MatchString(label) {
		return validationErr("invalid " + what + ": use 1 to 32 lowercase letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	return nil
}
func checkManagerID(id string) error {
	if err := validate.ResourceID(id); err != nil {
		return validationErr("invalid resource id")
	}
	if strings.ContainsAny(id, "/\\") || len(id) > 64 {
		return validationErr("invalid resource id")
	}
	return nil
}
func managerKey() (string, error) {
	key := loadPersonKey()
	if key == "" {
		return "", &agentError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: "a stored API key is required", action: "onecli login"}
	}
	if err := validate.APIKey(key); err != nil {
		return "", validationErr("invalid stored API key")
	}
	return key, nil
}
func managerClient() (*api.Client, error) {
	key, err := managerKey()
	if err != nil {
		return nil, err
	}
	return api.New(config.APIHost(), key), nil
}
func managerFail(err error) error {
	var ae *agentapi.Error
	if errors.As(err, &ae) {
		if ae.StatusCode == http.StatusUnauthorized {
			return &agentError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: ae.Message, action: "onecli login"}
		}
		return agentFail(err)
	}
	if api.IsStatus(err, http.StatusUnauthorized) {
		return &agentError{code: exitcode.CodeAuthRequired, exit: exitcode.AuthRequired, msg: err.Error(), action: "onecli login"}
	}
	return err
}

type ManagerVaultsListCmd struct {
	ManagerOutput `embed:""`
}

func (c *ManagerVaultsListCmd) Run(out *output.Writer) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	vaults, err := client.ListManagedVaults(newContext())
	if err != nil {
		return managerFail(err)
	}
	rows := make([]managerVault, 0, len(vaults))
	for _, v := range vaults {
		rows = append(rows, managerVaultOutput(v))
	}
	return writeShaped(out, rows, c.Fields, c.Quiet)
}

type ManagerAgentsListCmd struct {
	ManagerOutput `embed:""`
	Vault         string `help:"Only agents on this vault."`
	Mine          bool   `help:"Only agents made by your key, directly or through its tokens."`
}

func (c *ManagerAgentsListCmd) Run(out *output.Writer) error {
	q := url.Values{}
	if c.Vault != "" {
		if err := checkManagerID(c.Vault); err != nil {
			return err
		}
		q.Set("vault", c.Vault)
	}
	if c.Mine {
		q.Set("createdBy", "me")
	}
	client, err := managerClient()
	if err != nil {
		return err
	}
	agents, err := client.ListManagedAgents(newContext(), q)
	if err != nil {
		return managerFail(err)
	}
	rows := make([]managerAgent, 0, len(agents))
	for _, a := range agents {
		rows = append(rows, managerAgentOutput(a))
	}
	return writeShaped(out, rows, c.Fields, c.Quiet)
}

type ManagerAgentsDisconnectCmd struct {
	ManagerOutput `embed:""`
	ID            string `required:"" help:"Agent id."`
	DryRun        bool   `name:"dry-run" help:"Preview without disconnecting."`
}

func managerDelete(out *output.Writer, path, id string, dry bool, shape ManagerOutput) error {
	client, err := managerClient()
	if err != nil {
		return err
	}
	if dry {
		return out.WriteDryRun("Would remove the resource", map[string]any{"method": "DELETE", "path": path})
	}
	if err := client.DeleteManaged(newContext(), path); err != nil {
		return managerFail(err)
	}
	return writeShaped(out, managerDeleted{ID: id, Deleted: true}, shape.Fields, shape.Quiet)
}
func (c *ManagerAgentsDisconnectCmd) Run(out *output.Writer) error {
	if err := checkManagerID(c.ID); err != nil {
		return err
	}
	return managerDelete(out, "/v2/agents/"+url.PathEscape(c.ID), c.ID, c.DryRun, c.ManagerOutput)
}

type ManagerTokensCreateCmd struct {
	ManagerOutput `embed:""`
	Vault         string        `required:"" help:"Vault id."`
	Name          string        `help:"Name fixed on the token for its agent."`
	Provider      string        `help:"Provider label fixed on the token."`
	ExpiresIn     time.Duration `name:"expires-in" default:"15m" help:"Token lifetime, a whole number of minutes from 1m to 60m."`
	DryRun        bool          `name:"dry-run" help:"Preview without making a token."`
}

func (c *ManagerTokensCreateCmd) Run(out *output.Writer) error {
	if err := checkManagerID(c.Vault); err != nil {
		return err
	}
	if err := checkAgentName(c.Name); err != nil {
		return err
	}
	if err := checkLabel("provider", c.Provider); err != nil {
		return err
	}
	if c.ExpiresIn < time.Minute || c.ExpiresIn > time.Hour || c.ExpiresIn%time.Minute != 0 {
		return validationErr("--expires-in must be a whole number of minutes from 1m to 60m")
	}
	client, err := managerClient()
	if err != nil {
		return err
	}
	body := map[string]any{"expiresInMinutes": int(c.ExpiresIn / time.Minute)}
	if c.Name != "" {
		body["name"] = c.Name
	}
	if c.Provider != "" {
		body["provider"] = c.Provider
	}
	if c.DryRun {
		return out.WriteDryRun("Would create a one-use connect token", map[string]any{"method": "POST", "path": "/v2/vaults/" + c.Vault + "/connect-tokens", "body": body})
	}
	// Validate the command's origin before creating a token that is shown once.
	host := strings.TrimRight(config.APIHost(), "/")
	if !agentenv.ValidAPIHost(host) {
		return validationErr("invalid API host for an install command")
	}
	res, err := client.CreateConnectToken(newContext(), c.Vault, body)
	if err != nil {
		return managerFail(err)
	}
	token := res.ConnectToken
	if !agentenv.ValidConnectToken(token) {
		return errors.New("the server returned an invalid connect token")
	}
	result := managerCreatedToken{
		managerToken:   managerTokenOutput(res.ManagedConnectToken),
		ConnectToken:   token,
		ConnectCommand: "onecli connect " + token,
		InstallCommand: "curl -fsSL " + host + "/v1/install/connect | sh -s -- " + token,
	}
	return writeShaped(out, result, c.Fields, c.Quiet)
}

type ManagerTokensListCmd struct {
	ManagerOutput `embed:""`
	Vault         string `required:"" help:"Vault id."`
}

func (c *ManagerTokensListCmd) Run(out *output.Writer) error {
	if err := checkManagerID(c.Vault); err != nil {
		return err
	}
	client, err := managerClient()
	if err != nil {
		return err
	}
	tokens, err := client.ListConnectTokens(newContext(), c.Vault)
	if err != nil {
		return managerFail(err)
	}
	rows := make([]managerToken, 0, len(tokens))
	for _, token := range tokens {
		rows = append(rows, managerTokenOutput(token))
	}
	return writeShaped(out, rows, c.Fields, c.Quiet)
}

type ManagerTokensRevokeCmd struct {
	ManagerOutput `embed:""`
	Vault         string `required:"" help:"Vault id."`
	ID            string `required:"" help:"Token id."`
	DryRun        bool   `name:"dry-run" help:"Preview without revoking."`
}

func (c *ManagerTokensRevokeCmd) Run(out *output.Writer) error {
	if err := checkManagerID(c.Vault); err != nil {
		return err
	}
	if err := checkManagerID(c.ID); err != nil {
		return err
	}
	return managerDelete(out, "/v2/vaults/"+url.PathEscape(c.Vault)+"/connect-tokens/"+url.PathEscape(c.ID), c.ID, c.DryRun, c.ManagerOutput)
}
