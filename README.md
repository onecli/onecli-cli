# OneCLI CLI

CLI for [OneCLI](https://onecli.sh) — manage agents, secrets, rules, and configuration from the terminal.

## Install

```bash
curl -fsSL onecli.sh/cli/install | sh
```

Or download from [GitHub Releases](https://github.com/onecli/onecli-cli/releases), or build from source:

```bash
go install github.com/onecli/onecli-cli/cmd/onecli@latest
```

## Quick Start

On the agent's machine:

```bash
onecli connect oc_connect_...   # token from your vault's page, or: onecli signup
onecli status                   # connected, and to which vault
onecli items                    # what the agent can use
```

## Agents (3.0)

Against a OneCLI 3.0 server, an agent connects itself to a vault and runs
as itself. These commands run on the agent's machine and need no API key.

Connect an agent:

```bash
onecli connect oc_connect_...        # token from the vault's page, or: onecli signup
onecli status                        # connected, and to which vault
onecli items                         # what the agent can use
onecli exec -- curl https://api.github.com/user
onecli disconnect                    # when you are done
```

```
onecli connect <connect-token>                         Connect this agent to a vault. Writes agent.env (mode 0600)
onecli signup                                          Print a link and a code for your person, then wait for approval
onecli attach [agent]                                  Put the OneCLI skill and proxy settings into an agent's own config
onecli disconnect [--local-only]                       Remove this agent and delete agent.env
onecli status                                          Whether this agent is connected, and to which vault
onecli items                                           The vault's items this agent can use, never a value
onecli check <method> <url>                            What would happen to one call, without sending it
onecli request <service>                               Ask your person to add an item. Prints a link for them
onecli exec -- <command> [args...]                     Run one command with the proxy and the OneCLI certificate
```

`onecli connect -` reads the token from standard input. `connect`, `signup`,
`attach`, `disconnect` and `exec` take `--dry-run`.

**Windows:** `connect`, `signup`, `exec` and `run` stop with "Connecting an
agent on Windows is not supported yet. Use WSL." The CA bundle they write
needs the system root certificates as a PEM file, and Windows keeps them in
its own store. Run onecli inside WSL instead.

## Commands

The sections below marked **2.x** describe the project, agent-token and grant
model. They still work against 2.x servers.

### Agents (2.x)

```
onecli agents list [--with-grants]                     List all agents (optionally with grants)
onecli agents get-default                              Get the default agent
onecli agents create --name X --identifier Y           Create a new agent
onecli agents delete --id X                            Delete an agent
onecli agents rename --id X --name Y                   Rename an agent
onecli agents regenerate-token --id X                  Regenerate access token
onecli agents credentials --id X                       What the agent can use (read-only)
onecli agents set-secret-mode --id X --mode selective  RETIRED — see 'agents grants'
onecli agents secrets --id X                           RETIRED — see 'agents grants list'
onecli agents set-secrets --id X --secret-ids a,b      RETIRED — see 'agents grants attach-secret'
```

### Grants (2.x, the attach model)

A grant attaches one credential to one agent — the only project-scope policy
write. An agent starts with nothing and uses exactly what its grants attach.
Grants are attach INTENT; `agents credentials` is the EFFECTIVE view with
organization guardrails applied. Changes publish immediately.

```
onecli agents grants list --id X                       The agent's attached connections + secrets
onecli agents grants attach-connection --id X \
  --connection-id Y [--allow t1,t2] [--ask t3]         Attach (no flags = full access)
onecli agents grants detach-connection --id X --connection-id Y
onecli agents grants attach-secret --id X --secret-id Y
onecli agents grants detach-secret --id X --secret-id Y
onecli apps connections grants --id Y                  Which agents a connection is granted to
```

Tool IDs come from `onecli apps permission-definition --provider <app>`. A tool
cannot be in both `--allow` and `--ask`; a grant with every tool set to Never is
a detach (the server rejects it). `--ask` requires the approvals feature.

### Secrets

```
onecli secrets list                                    List all secrets
onecli secrets create --name X --type anthropic ...    Create a new secret
onecli secrets update --id X --value Y                 Update a secret
onecli secrets delete --id X                           Delete a secret
```

### Rules (2.x, legacy model)

Updated servers answer **410 Gone** for every `rules` subcommand. Project access
is granted per agent (`agents grants`); org guardrails live under `org policy`.
The commands remain only for pre-cutover self-hosted servers and retire when
those do.

```
onecli rules list                                      RETIRED — see 'agents grants'
onecli rules get --id X                                RETIRED — see 'agents grants'
onecli rules create --name X --host-pattern Y ...      RETIRED — see 'agents grants attach-connection'
onecli rules update --id X [--action block] ...        RETIRED — see 'agents grants attach-connection'
onecli rules delete --id X                             RETIRED — see 'agents grants detach-connection'
```

### Policy reflections (read-only)

What the PUBLISHED policy actually allows — the replacements for the retired
permission and equipment reads. These resolve the rules, so a credential granted
by a rule shows up here even though no assignment row exists for it.

```
onecli policy effective-permissions --provider gmail        Per-tool verdicts for an app
onecli org policy effective-permissions --provider gmail    …at the org scope
onecli agents credentials --id X                            What one agent can use
onecli apps connections agent-access --id X                 Who can reach a connection
```

### Policy (2.x, project scope, retired)

Updated servers answer **410 Gone** for project-scope policy authoring: project
rules are compiled from agent credential grants, never authored directly. Use
`agents grants` for project access and `org policy` (below, under Organization)
for org guardrails. The commands remain only for self-hosted servers that
predate the attach model.

```
onecli policy rules ...                                RETIRED — see 'agents grants'
onecli policy default ...                              RETIRED — see 'org policy default'
onecli policy publish                                  RETIRED — grants publish immediately
onecli policy status                                   RETIRED — see 'agents grants list'
onecli policy effective-permissions --provider gmail   Per-tool verdicts (still live, read-only)
```

### Organization

Organization-level resources are shared by every project in the org. Authenticate with an organization API key (`oc_org_...`); project selection is not required.

```
onecli org secrets list|create|update|delete           Manage org-level secrets
onecli org rules list|get|create|update|delete         Manage org-level rules (legacy; cloud rejects writes)
onecli org rules permissions get|set --provider X      Layered app permissions (legacy; cloud rejects writes)
onecli org policy rules list|get|create|update|delete|reorder  Org policy-engine rules (draft → publish)
onecli org policy default get|set / publish / status   Org Default Rule + publish + staged diff
onecli org connections list [--provider X]             List org connections
onecli org connections rename --id X --label Y         Rename an org connection
onecli org connections delete --id X                   Delete an org connection
onecli org apps configured|get|configure|remove|toggle Manage org BYOC app credentials
onecli org apps connect --provider X --field k=v       Connect an app org-wide (API-key apps)
onecli org apps authorize --provider X                 Get the OAuth authorize URL (open in a browser)
onecli org apps blocklist list|activate|add|...        Manage org app blocklists
onecli org settings get|set                            Organization settings
```

### Auth

```
onecli auth login [--api-key oc_...]                   Store API key
onecli auth login --browser                            Sign in in a browser; the server makes a key for this terminal
onecli auth logout                                     Remove stored API key
onecli auth status                                     Check current auth state
onecli auth api-key                                    List your API keys (never their values)
onecli auth regenerate-api-key --revoke <id>           Revoke one of your keys
```

Authentication is only required when the server enforces it. In local mode, commands work without logging in.

#### Upgrading to 3.0

Against a OneCLI 3.0 server, two commands change:

- `onecli auth api-key` lists your keys from `/v2/keys` as `{"keys": [...]}` and never shows a key's value. It no longer prints `{"apiKey": "..."}`.
- `onecli auth regenerate-api-key` with no flag refuses, because a 3.0 server makes keys only for a signed-in person. Use `onecli auth login --browser` for a new key, and `--revoke <id>` to cut one off.

Against a server before 3.0, both commands behave as in 2.x.

### Run (2.x)

```
onecli run -- <command> [args...]                      Run a command with gateway access
onecli run --agent my-agent -- claude                  One-off run as a specific agent
```

`onecli run` launches any command behind the OneCLI gateway — proxy and CA
trust are configured automatically, and credentials are injected at the
gateway. The agent identity resolves as `--agent` flag > `ONECLI_AGENT` env >
`onecli config set agent <identifier>`; when none is set, the project's
default agent is used.

### Config

```
onecli config get <key>                                Read config value
onecli config set <key> <value>                        Write config value
```

Keys:

| Key | Description |
|-----|-------------|
| `api-host` | API base URL (default: `https://api.onecli.sh`) |
| `project` | Project slug used when no `--project` flag is given |
| `agent` | Agent identifier `onecli run` uses when no `--agent` flag is given (pins this machine to an agent) |

## Environment Variables

| Variable | Description |
|----------|-------------|
| `ONECLI_API_KEY` | API key (overrides stored key) |
| `ONECLI_API_HOST` | API base URL (default: `https://api.onecli.sh`). `connect` writes the api it reached into agent.env, and an agent's commands use that one when this is unset |
| `ONECLI_PROJECT` | Project slug (overrides the `project` config key) |
| `ONECLI_AGENT` | Agent identifier for `onecli run` (overrides the `agent` config key) |
| `ONECLI_ENV` | `dev` or `production` |

## Output

All output is JSON. Filter with `--fields`, extract single values with `--quiet`:

```bash
onecli agents list --quiet id
onecli agents list --fields id,name,secretMode
```

## License

Apache 2.0
