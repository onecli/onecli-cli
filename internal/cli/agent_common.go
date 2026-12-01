package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/onecli/onecli-cli/v4/internal/agentapi"
	"github.com/onecli/onecli-cli/v4/internal/agentenv"
	"github.com/onecli/onecli-cli/v4/internal/config"
)

// agentAPIHost is where an agent's calls go: ONECLI_API_HOST, then the api
// agent.env names (the one that minted its credential), then the config
// file and the hosted default. The credential is read from agent.env even
// in a shell that never read the file (cron, a service, docker exec), so
// its api is read from there too: a self-hosted agent's credential is
// never sent to the hosted api. To connect this place somewhere else, run
// disconnect first or set ONECLI_API_HOST.
func agentAPIHost() string {
	if os.Getenv(agentenv.APIHostVar) == "" {
		if dir, err := agentenv.Dir(); err == nil {
			if host := agentenv.APIHost(dir); host != "" {
				return host
			}
		}
	}
	return config.APIHost()
}

// agentCredential resolves the agent's own credential and the folder of
// agent.env. It fails with AUTH_REQUIRED when there is none.
func agentCredential() (string, string, error) {
	cred, dir, _, err := agentCredentialFrom()
	return cred, dir, err
}

// agentCredentialFrom is agentCredential that also names where it was read.
func agentCredentialFrom() (string, string, agentenv.Source, error) {
	dir, err := agentenv.Dir()
	if err != nil {
		return "", "", agentenv.SourceNone, err
	}
	cred, src := agentenv.Credential(dir)
	if cred == "" {
		return "", dir, src, notConnected("no agent credential: ONECLI_AGENT_CREDENTIAL is not set and no agent.env was found")
	}
	return cred, dir, src, nil
}

// agentKindSigns are the variables each agent documents for the commands it
// runs, in the order they are checked. Generic ones are left out on
// purpose: Cursor's CURSOR_TRACE_ID is in every Cursor terminal, a person's
// too, and HERMES_* or OPENCLAW_* also name settings people export.
// OpenClaw and Hermes start other agents, which keep their variable, so
// they come last: the agent that runs the command wins.
var agentKindSigns = []struct {
	kind  string
	signs []string
}{
	{"claude", []string{"CLAUDECODE"}},
	{"codex", []string{"CODEX_THREAD_ID", "CODEX_CI", "CODEX_SANDBOX"}},
	{"cursor", []string{"CURSOR_AGENT"}},
	{"opencode", []string{"OPENCODE"}},
	{"openclaw", []string{"OPENCLAW_SHELL"}},
	{"hermes", []string{"HERMES_AGENT"}},
}

// detectKind guesses which agent runs this command from its environment.
// "" when nothing says: the server then keeps the kind unknown. A label
// only, it never decides access.
func detectKind(getenv func(string) string) string {
	for _, k := range agentKindSigns {
		for _, sign := range k.signs {
			if getenv(sign) != "" {
				return k.kind
			}
		}
	}
	return ""
}

// agentKind is the kind given with --kind, else the one guessed from the
// environment.
func (f *Factory) agentKind(flag string) string {
	if flag != "" {
		return flag
	}
	return detectKind(f.Getenv)
}

// detectRuntime says what this runs on: macos on a Mac, docker inside a
// container, else linux. Windows never gets here: checkPlatform stops it.
func (f *Factory) detectRuntime() string {
	if f.GOOS == "darwin" {
		return "macos"
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "docker"
	}
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		s := string(data)
		if strings.Contains(s, "docker") || strings.Contains(s, "containerd") || strings.Contains(s, "kubepods") {
			return "docker"
		}
	}
	return "linux"
}

// writeCA writes the gateway's certificate next to agent.env, mode 0644,
// and the bundle of system roots plus that certificate beside it, in a dir
// only this user can write (the same rule agent.env follows): commands run
// through the gateway trust these files. With no system roots found it
// fails before anything is traded, rather than write a bundle that holds
// the gateway's certificate alone.
func writeCA(dir string, pem []byte) (string, error) {
	if err := agentenv.EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	if _, err := agentenv.WriteCABundle(dir, string(pem)); err != nil {
		return "", err
	}
	path := filepath.Join(dir, agentenv.CAFileName)
	if err := agentenv.WriteFileFresh(path, pem, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// connectedResult is what connect and signup print.
type connectedResult struct {
	Connected bool    `json:"connected"`
	Created   bool    `json:"created"`
	AgentID   string  `json:"agent_id"`
	Name      string  `json:"name"`
	VaultID   string  `json:"vault_id"`
	ExpiresAt *string `json:"expires_at"`
	Gateway   string  `json:"gateway"`
	AgentEnv  string  `json:"agent_env"`
	CAFile    string  `json:"ca_file"`
	Profile   string  `json:"profile,omitempty"`
	Next      string  `json:"next"`
}

// saveAgent writes agent.env for a and the profile line. It never writes
// a connect token or a poll token: only the agent's own credential, and
// apiHost, the api that minted it.
func saveAgent(dir, caPath, apiHost string, a agentapi.Agent, noProfile bool) (connectedResult, error) {
	s := agentenv.Settings{
		AgentID:    a.ID,
		VaultID:    a.VaultID,
		Credential: a.Credential,
		APIHost:    apiHost,
		Scheme:     a.Gateway.Scheme,
		Address:    a.Gateway.Address,
		CAFile:     caPath,
		BundleFile: filepath.Join(filepath.Dir(caPath), agentenv.CABundleFileName),
	}
	envPath, err := agentenv.Write(dir, s)
	if err != nil {
		return connectedResult{}, fmt.Errorf("%w; nothing was written", err)
	}
	res := connectedResult{
		Connected: true,
		Created:   true,
		AgentID:   a.ID,
		Name:      a.Name,
		VaultID:   a.VaultID,
		ExpiresAt: a.ExpiresAt,
		Gateway:   a.Gateway.Scheme + "://" + a.Gateway.Address,
		AgentEnv:  envPath,
		CAFile:    caPath,
		Next:      "open a new shell, or run: . " + envPath,
	}
	if !noProfile {
		profile, err := agentenv.ProfilePath()
		if err == nil {
			if _, err := agentenv.EnsureProfileLine(profile, envPath); err == nil {
				res.Profile = profile
			}
		}
	}
	return res, nil
}
