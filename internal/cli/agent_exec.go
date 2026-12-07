package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/agentapi"
	"github.com/onecli/onecli-cli/v3/internal/agentenv"
	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/localproxy"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/vaultsession"
	"github.com/spf13/cobra"
)

// execOptions are `onecli exec -- <command>`: one command with the proxy
// and the OneCLI certificate set for it only. Unlike `run`, it uses this
// agent's own credential and touches no agent config.
type execOptions struct {
	f *Factory

	NoCA   bool
	DryRun bool
	Vault  string
	// Item is the item every call of the command uses where more than one
	// could serve it. "": the gateway asks (409 multiple_connections).
	Item string
	Args []string
}

func newExecCmd(f *Factory) *cobra.Command {
	o := &execOptions{f: f}
	cmd := &cobra.Command{
		Use:   "exec [flags] -- <command> [args...]",
		Short: "Run one command through the gateway (an agent runs this)",
		Long: `Run one command with this agent's proxy settings and the OneCLI
certificate set for it only: its calls go through the gateway, which adds
the credential. Nothing else in your shell changes.

A connected agent runs it for one tool, such as curl, gh or npm. To start
a whole agent session through the gateway, a person uses 'onecli run'.

Signed in with 'onecli login' instead, it runs the command through a vault
you can use: --vault, else ONECLI_VAULT, the nearest .onecli.json, the
default from 'onecli vaults use', or the only vault your key can use. The
command talks to a local proxy that adds a short-lived credential for the
vault; the command itself never holds it.

When more than one item could serve a call (two accounts of one app, or
two keys for one host), the gateway refuses it with multiple_connections
and lists their ids. --item names the one to use for every call the
command makes, for a tool that cannot send the x-onecli-connection-id
header. Its id comes from 'onecli items' or that answer.

onecli exec ends with the command's own exit code.`,
		Example: `  onecli exec -- curl https://api.github.com/user
  onecli exec --vault Production -- gh pr list
  onecli exec --item itm_123 -- gh pr list
  onecli exec --dry-run -- npm publish`,
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Args = args
			return o.run(cmd.Context())
		},
	}
	// Flags after the command belong to the command.
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().BoolVar(&o.NoCA, "no-ca", false, "Do not set the OneCLI certificate for the command")
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show the command and the names of the variables it would get, without running it")
	cmd.Flags().StringVar(&o.Item, "item", "", "Use this `item` (its id) where more than one could serve a call")
	addSessionVaultFlag(cmd, &o.Vault)
	return cmd
}

// agentSettings resolves this agent's settings: agent.env when it holds the
// credential in use, else the credential and GET /v2/agents/me.
func agentSettings(ctx context.Context, client *agentapi.Client) (agentenv.Settings, string, error) {
	cred, dir, err := agentCredential()
	if err != nil {
		return agentenv.Settings{}, "", err
	}
	s := agentenv.Settings{
		Credential: cred,
		APIHost:    client.BaseURL(),
		CAFile:     filepath.Join(dir, agentenv.CAFileName),
		BundleFile: filepath.Join(dir, agentenv.CABundleFileName),
	}
	vals, _ := agentenv.Read(filepath.Join(dir, agentenv.FileName))
	if vals[agentenv.CredentialVar] == cred {
		if u, perr := url.Parse(vals["HTTPS_PROXY"]); perr == nil && u.Host != "" {
			s.Scheme, s.Address = u.Scheme, u.Host
			s.AgentID, s.VaultID = vals["ONECLI_AGENT_ID"], vals["ONECLI_VAULT_ID"]
		}
	}
	if s.Address == "" {
		self, err := client.Me(ctx, cred)
		if err != nil {
			return agentenv.Settings{}, "", agentFail(err)
		}
		s.Scheme, s.Address = self.Gateway.Scheme, self.Gateway.Address
		s.AgentID, s.VaultID = self.ID, self.Vault.ID
	}
	if err := s.Check(); err != nil {
		return agentenv.Settings{}, "", err
	}
	return s, dir, nil
}

// gatewayPEM reads the gateway's certificate next to agent.env, or fetches
// it. A file in a dir that group or others can write is not trusted: it
// may have been planted, and every command run here would trust it.
func (f *Factory) gatewayPEM(ctx context.Context, client *agentapi.Client, dir string) ([]byte, error) {
	if agentenv.PrivateDir(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, agentenv.CAFileName)); err == nil &&
			bytes.Contains(data, []byte("-----BEGIN CERTIFICATE-----")) {
			return data, nil
		}
	}
	return f.fetchCA(ctx, client)
}

// fetchCA fetches the gateway's certificate, warning first when the API
// is plain http to a host other than loopback.
func (f *Factory) fetchCA(ctx context.Context, client *agentapi.Client) ([]byte, error) {
	if w := agentapi.PlainHTTPWarning(client.BaseURL()); w != "" {
		f.Printer().Stderr(w)
	}
	return client.CA(ctx)
}

// agentRunConfig builds the gateway configuration from this agent's own
// credential, in the same shape GET /v1/container-config answers, so run
// and exec build the child's environment with the same code. proxyUser is
// the proxy user name the proxy URLs carry (agentenv.ProxyUser, or an
// item's for one command).
func (f *Factory) agentRunConfig(ctx context.Context, client *agentapi.Client, withCA bool, proxyUser string) (*api.ContainerConfig, error) {
	s, dir, err := agentSettings(ctx, client)
	if err != nil {
		return nil, err
	}
	cfg := &api.ContainerConfig{Env: map[string]string{}}
	for _, kv := range s.PairsAs(proxyUser) {
		if slices.Contains(caTrustKeys, kv[0]) || kv[0] == "PGSSLROOTCERT" {
			// Set by buildChildEnv to the combined bundle, or not at all.
			continue
		}
		cfg.Env[kv[0]] = kv[1]
	}
	if withCA {
		pem, err := f.gatewayPEM(ctx, client, dir)
		if err != nil {
			return nil, fmt.Errorf("could not get the gateway's certificate: %w", err)
		}
		cfg.CACertificate = string(pem)
	}
	return cfg, nil
}

// hasAgentCredential reports whether this place holds an agent credential.
func hasAgentCredential() bool {
	dir, err := agentenv.Dir()
	if err != nil {
		return false
	}
	cred, _ := agentenv.Credential(dir)
	return cred != ""
}

// runSource is where run's gateway configuration comes from.
type runSource string

const (
	runFromSession   runSource = "vault-session"
	runFromAgent     runSource = "agent-credential"
	runFromContainer runSource = "container-config"
)

// runSourceFor picks run's configuration. --agent, or an agent pinned with
// ONECLI_AGENT or the config when no vault is named and this place holds
// no agent credential, means container-config, for a setup from before
// 3.0. So does a place with neither an agent credential nor a key, as
// before. Otherwise the choice exec makes (see useSession).
func (f *Factory) runSourceFor(agentFlag, agent, vaultFlag string) runSource {
	if agentFlag != "" {
		return runFromContainer
	}
	if agent != "" && vaultFlag == "" && f.Getenv(vaultEnvVar) == "" && !hasAgentCredential() {
		return runFromContainer
	}
	session, err := f.useSession(vaultFlag)
	switch {
	case err != nil:
		return runFromContainer
	case session:
		return runFromSession
	}
	return runFromAgent
}

// childEnv is the environment of a command run with gateway access, shared
// by run and exec. caPath "" means no certificate is set. withPG also points
// Postgres clients at the certificate (the agent credential path, as
// agent.env does).
func childEnv(cfg *api.ContainerConfig, caPath string, withPG bool) []string {
	env := buildChildEnv(os.Environ(), cfg.Env, caPath)
	if caPath != "" && withPG {
		env = append(stripKey(env, "PGSSLROOTCERT"), "PGSSLROOTCERT="+caPath)
	}
	return suppressUndiciProxyWarning(env)
}

// stripKey drops every KEY=... entry from env.
func stripKey(env []string, key string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

func (o *execOptions) run(ctx context.Context) error {
	f := o.f
	if err := f.checkPlatform(); err != nil {
		return err
	}
	args := o.Args
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 {
		return validationErr("no command given: use 'onecli exec -- <command> [args...]'")
	}
	if o.Item != "" && !agentenv.ValidItemID(o.Item) {
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "invalid item: give the id of one of your items", action: "see your items and their ids: onecli items"}
	}
	binary, err := exec.LookPath(args[0])
	if err != nil {
		return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: fmt.Sprintf("command not found: %s", args[0])}
	}
	session, err := f.useSession(o.Vault)
	if err != nil {
		return err
	}
	if session {
		return o.runSession(ctx, binary, args)
	}
	cfg, err := f.agentRunConfig(ctx, f.AgentAPI(), !o.NoCA && !o.DryRun, o.proxyUser())
	if err != nil {
		return err
	}
	if o.DryRun {
		return f.Printer().DryRun("Would run the command with this agent's proxy settings", o.dryRunDetail(map[string]any{
			"binary": binary, "args": args, "env_set": envNames(cfg, !o.NoCA),
		}))
	}
	// The credential the command gets: the items it may use are the ones
	// --item may name.
	if err := o.checkItem(ctx, f.AgentAPI(), cfg.Env[agentenv.CredentialVar]); err != nil {
		return err
	}
	caPath, err := o.caPath(cfg)
	if err != nil {
		return err
	}
	return o.start(binary, args, childEnv(cfg, caPath, true))
}

// runSession runs the command in a vault session: through a forwarder in
// this process that adds the session's credential, renewed through the
// cache when a long command outlives it. The command never holds it.
func (o *execOptions) runSession(ctx context.Context, binary string, args []string) error {
	f := o.f
	if o.DryRun {
		src, err := f.sessionSourceFor(ctx, o.Vault)
		if err != nil {
			return err
		}
		return f.Printer().DryRun("Would run the command through your sign-in's vault session", o.dryRunDetail(map[string]any{
			"binary": binary, "args": args, "vault": src.vaultLabel(),
			"env_set": envNames(sessionRunConfig(vaultsession.Session{}, "", false), !o.NoCA),
		}))
	}
	src, sess, err := f.openSession(ctx, o.Vault)
	if err != nil {
		return err
	}
	if err := o.checkItem(ctx, agentapi.New(f.APIHost()), sess.Credential); err != nil {
		return err
	}
	src.proxyUser = o.proxyUser()
	ln, err := localproxy.Listen()
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	password := rand.Text()
	src.warn = f.Streams.Err
	go func() {
		_ = (&localproxy.Server{Upstream: src.Upstream, Refused: src.Refused, Password: password}).Serve(ln)
	}()

	cfg := sessionRunConfig(sess, localProxyURL(password, uint16(ln.Addr().(*net.TCPAddr).Port)), !o.NoCA)
	caPath, err := o.caPath(cfg)
	if err != nil {
		return err
	}
	return o.start(binary, args, sessionChildEnv(cfg, caPath))
}

// proxyUser is the proxy user name the command's calls carry: the item's
// when --item names one, else the plain one.
func (o *execOptions) proxyUser() string {
	if o.Item == "" {
		return agentenv.ProxyUser
	}
	return agentenv.ItemProxyUser(o.Item)
}

// dryRunDetail is a dry run's detail, with the item when --item names one.
// Without it the detail is what it was before --item, key for key.
func (o *execOptions) dryRunDetail(detail map[string]any) map[string]any {
	if o.Item != "" {
		detail["item"] = o.Item
	}
	return detail
}

// checkItem confirms, before the command runs, that --item names an item
// cred may use. The gateway would only ignore an id it finds nothing for,
// and the command would get the multiple_connections it was meant to
// avoid, so a typo fails here, with the list to pick from.
func (o *execOptions) checkItem(ctx context.Context, client *agentapi.Client, cred string) error {
	if o.Item == "" {
		return nil
	}
	items, err := client.Items(ctx, cred)
	if err != nil {
		return agentFail(err)
	}
	if slices.ContainsFunc(items, func(it agentapi.Item) bool { return it.ID == o.Item }) {
		return nil
	}
	return &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
		msg: "no item you can use has this id", action: "see your items and their ids: onecli items"}
}

// envNames are the names of the variables a command run with cfg gets.
func envNames(cfg *api.ContainerConfig, withCA bool) []string {
	names := make([]string, 0, len(cfg.Env)+len(caTrustKeys)+1)
	for k := range cfg.Env {
		names = append(names, k)
	}
	if withCA {
		names = append(names, caTrustKeys...)
		names = append(names, "PGSSLROOTCERT")
	}
	slices.Sort(names)
	return names
}

// caPath writes the bundle the command trusts, or "" when cfg has no
// certificate: system roots plus the gateway's, since SSL_CERT_FILE
// replaces a trust store and the command may reach hosts past the proxy.
func (o *execOptions) caPath(cfg *api.ContainerConfig) (string, error) {
	if cfg.CACertificate == "" {
		return "", nil
	}
	return writeGatewayCACert(cfg.CACertificate)
}

// start runs the command with env and ends with its exit code.
func (o *execOptions) start(binary string, args, env []string) error {
	cmd := exec.Command(binary, args[1:]...)
	cmd.Args[0] = args[0]
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.f.Streams.In, o.f.Streams.Out, o.f.Streams.Err
	if err := cmd.Run(); err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return &exitStatus{code: ee.ExitCode()}
		}
		return fmt.Errorf("could not start %s: %w", args[0], err)
	}
	return nil
}

// attachOptions are `onecli attach [agent]`: the OneCLI skill into each
// agent's skills folder, and for Claude Code the proxy settings into the
// env block of its settings.json. They apply from the agent's next start.
type attachOptions struct {
	f *Factory

	Agent  string
	DryRun bool
}

func newAttachCmd(f *Factory) *cobra.Command {
	o := &attachOptions{f: f}
	cmd := &cobra.Command{
		Use:   "attach [<agent>]",
		Short: "Add the OneCLI skill and proxy settings to an agent",
		Long: `Write the OneCLI skill into an agent's skills folder, and for Claude Code
the proxy settings into its settings.json, so the agent uses the gateway
from its next start. With no agent named, every one found in your home
folder: claude, cursor, codex, hermes, opencode, openclaw.

'onecli disconnect' undoes it.`,
		Example: `  onecli attach
  onecli attach claude
  onecli attach codex --dry-run`,
		Args:      optionalArg("agent"),
		ValidArgs: []string{"claude", "cursor", "codex", "hermes", "opencode", "openclaw"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.Agent = args[0]
			}
			return o.run(cmd.Context())
		},
	}
	cmd.Flags().BoolVar(&o.DryRun, "dry-run", false, "Show what would be written, without writing it")
	return cmd
}

var attachView = output.Message(func(r attachResult, st output.Style) string {
	var b strings.Builder
	for _, a := range r.Attached {
		b.WriteString(st.Success("Attached "+a.Agent) + "\n")
		b.WriteString("  " + st.Dim("skill   ") + " " + a.Skill + "\n")
		if a.Settings != "" {
			b.WriteString("  " + st.Dim("settings") + " " + a.Settings + "\n")
		}
		if a.Note != "" {
			b.WriteString("  " + st.Dim(a.Note) + "\n")
		}
	}
	b.WriteString("\n" + r.Next + "\n")
	return b.String()
})

type attachedAgent struct {
	Agent    string `json:"agent"`
	Skill    string `json:"skill"`
	Settings string `json:"settings,omitempty"`
	Note     string `json:"note,omitempty"`
}

type attachResult struct {
	Attached []attachedAgent `json:"attached"`
	Next     string          `json:"next"`
}

// attachSkillName is the folder of the skill attach writes.
const attachSkillName = "onecli"

// attachSkill wraps the agent page in the front matter agents load skills by.
func attachSkill(page string) string {
	return "---\nname: onecli\ndescription: >-\n  OneCLI: call APIs through the OneCLI gateway with no key of your own.\n" +
		"  Load when an API call needs a credential, a call is refused or held,\n  or you need to know what you can use.\n---\n\n" + page
}

// attachTargets returns the agents to attach to.
func attachTargets(home, name string) ([]agentSpec, error) {
	if name != "" {
		spec, ok := agentSkillDir(name)
		if !ok {
			return nil, validationErr("unknown agent: use claude, cursor, codex, hermes, opencode or openclaw")
		}
		return []agentSpec{spec}, nil
	}
	var found []agentSpec
	for _, a := range supportedAgents {
		if st, err := os.Stat(filepath.Join(home, a.spec.baseDir)); err == nil && st.IsDir() {
			found = append(found, a.spec)
		}
	}
	if len(found) == 0 {
		return nil, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "no agent config found in your home folder", action: "name one: 'onecli attach claude'"}
	}
	return found, nil
}

func (o *attachOptions) run(ctx context.Context) error {
	f := o.f
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolving home dir: %w", err)
	}
	targets, err := attachTargets(home, o.Agent)
	if err != nil {
		return err
	}
	client := f.AgentAPI()
	s, dir, err := agentSettings(ctx, client)
	if err != nil {
		return err
	}
	if !o.DryRun {
		// settings.json points SSL_CERT_FILE and the like at the bundle:
		// make sure it is there (a credential from the environment may
		// have no agent.env folder yet).
		pem, err := f.gatewayPEM(ctx, client, dir)
		if err != nil {
			return fmt.Errorf("could not get the gateway's certificate: %w", err)
		}
		if _, err := writeCA(dir, pem); err != nil {
			return err
		}
	}
	page, err := client.Skill(ctx)
	if err != nil {
		return fmt.Errorf("could not fetch the OneCLI skill: %w", err)
	}
	skill := attachSkill(page)

	res := attachResult{Next: "the settings apply from the agent's next start"}
	for _, spec := range targets {
		a := attachedAgent{
			Agent: spec.agentName,
			Skill: filepath.Join(home, spec.baseDir, "skills", attachSkillName, "SKILL.md"),
		}
		if spec.baseDir == ".claude" {
			a.Settings = filepath.Join(home, ".claude", "settings.json")
		} else {
			a.Note = "settings come from the shell: agent.env is read by your profile"
		}
		if !o.DryRun {
			if err := os.MkdirAll(filepath.Dir(a.Skill), 0o750); err != nil {
				return fmt.Errorf("creating %s: %w", filepath.Dir(a.Skill), err)
			}
			if err := os.WriteFile(a.Skill, []byte(skill), 0o600); err != nil {
				return fmt.Errorf("writing %s: %w", a.Skill, err)
			}
			if a.Settings != "" {
				if err := setSettingsEnv(a.Settings, s.Pairs()); err != nil {
					return fmt.Errorf("writing %s: %w", a.Settings, err)
				}
			}
		}
		res.Attached = append(res.Attached, a)
	}
	if o.DryRun {
		return f.Printer().DryRun("Would write the OneCLI skill and settings into these agents' config", res)
	}
	return f.Printer().Print(res, attachView)
}

// readSettings reads a JSON settings file, or an empty one when missing.
func readSettings(path string) (map[string]any, error) {
	settings := map[string]any{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return settings, nil
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, errors.New("the file is not plain JSON; it was left as it is")
	}
	return settings, nil
}

func writeSettings(path string, settings map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return agentenv.WriteFileFresh(path, append(data, '\n'), 0o600)
}

// setSettingsEnv puts pairs into the "env" object of a settings file,
// keeping every other key.
func setSettingsEnv(path string, pairs [][2]string) error {
	settings, err := readSettings(path)
	if err != nil {
		return err
	}
	env, _ := settings["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
	}
	for _, kv := range pairs {
		env[kv[0]] = kv[1]
	}
	settings["env"] = env
	return writeSettings(path, settings)
}

// unsetSettingsEnv removes from the "env" object each key that still holds
// the value attach wrote. A value someone changed since is left. Reports
// whether the file changed.
func unsetSettingsEnv(path string, pairs [][2]string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	settings, err := readSettings(path)
	if err != nil {
		return false, err
	}
	env, _ := settings["env"].(map[string]any)
	changed := false
	for _, kv := range pairs {
		if v, ok := env[kv[0]].(string); ok && v == kv[1] {
			delete(env, kv[0])
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if len(env) == 0 {
		delete(settings, "env")
	}
	return true, writeSettings(path, settings)
}

// detachAll undoes attach for every known agent: the settings that still
// hold this agent's values, and the skill file. Returns what changed.
func detachAll(home string, pairs [][2]string) []string {
	var changed []string
	for _, a := range supportedAgents {
		skill := filepath.Join(home, a.spec.baseDir, "skills", attachSkillName, "SKILL.md")
		if data, err := os.ReadFile(skill); err == nil && strings.HasPrefix(string(data), "---\nname: onecli\n") {
			if os.Remove(skill) == nil {
				_ = os.Remove(filepath.Dir(skill))
				changed = append(changed, skill)
			}
		}
	}
	if len(pairs) > 0 {
		settings := filepath.Join(home, ".claude", "settings.json")
		if ok, err := unsetSettingsEnv(settings, pairs); err == nil && ok {
			changed = append(changed, settings)
		}
	}
	return changed
}
