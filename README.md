# OneCLI CLI

The command line for [OneCLI](https://onecli.sh): give AI agents your apps
and keys without handing them the secrets. An agent connects to a vault and
calls APIs through the OneCLI gateway, which adds the credential on the way
out. You manage the vaults, keys and agents from the same command.

## Install

```bash
curl -fsSL https://onecli.sh/cli/install | sh
```

Pin a version with `ONECLI_VERSION`, for example to stay on 3.2:

```bash
curl -fsSL https://onecli.sh/cli/install | ONECLI_VERSION=3.2.0 sh
```

On Windows, in PowerShell (no administrator rights needed):

```powershell
irm https://onecli.sh/cli/install.ps1 | iex
```

There, onecli signs you in and manages your vaults and agents. It cannot
yet connect an agent that runs on Windows itself: run that agent in WSL.

Or download a binary from [GitHub Releases](https://github.com/onecli/onecli-cli/releases),
or build it:

```bash
go install github.com/onecli/onecli-cli/v3/cmd/onecli@latest
```

onecli keeps itself up to date (see [Updates](#updates)); a build from
source does not.

## Quick start

On the agent's machine:

```bash
onecli login                         # sign in once, in your browser
onecli vaults list                   # your vaults
onecli connect --vault Production    # connect this machine's agent to one
onecli items                         # what the agent can use (never a value)
onecli exec -- curl https://api.github.com/user
```

Or connect an agent without signing in: make a token with
`onecli tokens create --vault Production`, and on the agent's machine run
`onecli connect oc_connect_...`. With no token, `onecli connect` prints a
link and a code for you to approve, then waits.

## Commands

Run `onecli --help`, or `onecli <command> --help` for flags and examples.

**Agent commands**, run where the agent runs. They use the agent's own
credential, from agent.env, never your key:

```
onecli connect [<token>]         Connect this agent to a vault
onecli status                    Show this agent's connection
onecli items                     List what this agent can use
onecli check <method> <url>      Ask what a call would do, without sending it
onecli request <service>         Ask your person for an item this agent lacks
onecli exec -- <command>         Run one command through the gateway (an agent runs this)
onecli run -- <command>          Start an agent through the gateway (a person runs this)
onecli attach [<agent>]          Add the OneCLI skill and proxy settings to an agent
onecli disconnect                Disconnect this agent
```

**Owner commands**, after `onecli login`:

```
onecli login | logout | whoami
onecli vaults list | get | create | rename | delete
onecli vaults items list | get | add | rename | move | delete
onecli agents list | get | rename | disconnect
onecli tokens create | list | revoke
onecli keys list | get | revoke
```

A `<vault>` is its id, or its exact name or slug. A name in another case
is offered as a hint, never used.

**Other:** `onecli update`, `onecli config get|set`, `onecli sandbox audit`, `onecli version`,
`onecli completion bash|zsh|fish|powershell`, and the help topics
`onecli help output`, `onecli help exit-codes`, `onecli help environment`.

## Adding a key

A key's value is never taken on the command line, where `ps` and your shell
history would show it. `vaults items add` asks for it without echo, or
reads it from standard input. It is sent once and no command shows it again.

```bash
onecli vaults items add --vault Production --name Stripe --host api.stripe.com
op read op://dev/stripe/key | onecli vaults items add --vault Production \
  --name Stripe --host api.stripe.com
onecli vaults items add --vault Production --provider anthropic < claude.key
```

An API key is sent as `Authorization: Bearer <key>`, as in the dashboard.
For an API that wants it elsewhere, add `--header X-Api-Key` (that header,
as it is), `--param key` (a URL parameter) or `--path-template /bot{value}`
(in the URL path).

Apps (GitHub, Gmail and the rest) are connected on the vault's page in the
dashboard.

## Two items for one call

When more than one item could serve a call (two Gmail accounts, or two keys
for one host), the gateway refuses it with `multiple_connections` (409) and
lists their ids. A call names the one to use with the
`x-onecli-connection-id` header. For a tool that cannot send a header, name
it for every call the command makes:

```bash
onecli items                                   # each item's id
onecli exec --item itm_123 -- gh pr list
```

The item counts only where it could serve the call: a call to another host
is unchanged. An id that is not one of your items fails with `NOT_FOUND`
before the command runs.

## Output

At a terminal, answers are tables and short messages, with colour
(`NO_COLOR=1` turns it off). Piped or redirected, every answer is compact
JSON, so scripts and agents read it without a flag:

```bash
onecli vaults list                          # a table
onecli vaults list | jq -r '.[].id'         # JSON
onecli vaults list --fields id,name         # JSON with only these keys
onecli whoami --json                        # JSON at a terminal too
```

Errors go to stderr: `✗ message` and the next step at a terminal,
`{"error": "...", "code": "...", "action": "..."}` otherwise. Exit codes:
0 ok, 1 error, 2 sign-in needed, 3 not found, 4 conflict, 5 forbidden,
130 interrupted. `exec` and `run` exit with the command's own code.

Every command that changes something takes `--dry-run`. Deleting a vault
or an item, disconnecting an agent and revoking an API key ask first;
where no one can answer (a script, CI, an agent, `--json`) they need
`--yes`.

## Demo sandbox (preview)

`onecli demo` is a free hosted demo sandbox, where the OneCLI offers one: a
box already connected as an agent to your Personal vault, to try OneCLI in.
Each person gets one, once. It is a preview: it may change or be removed,
and it is not in the command list. It uses the key `onecli login` saved.

```bash
onecli demo start
onecli demo status
onecli demo open
onecli demo run -- curl -s https://httpbin.org/bearer
onecli demo run -- 'echo one && echo two'
onecli demo end
```

`start` answers once the sandbox is connected, and shows the running one
when you have one already. `status`, `open`, `run` and `end` answer
`NO_DEMO_SANDBOX` when you have none. `open` opens the sandbox's desktop in
your browser, signed in already. Each run makes a fresh link that works for
10 minutes; it is printed only with `--no-open`, or where no browser opens,
since it signs its holder in. `run` runs one shell command: the words after
`--` joined with spaces, or one quoted string, at most 4,000 characters. A
command still running after 45 seconds is stopped and exits 124. At a
terminal `run` prints the command's output; otherwise it prints
`exit_code`, `stdout`, `stderr` and `truncated`. Either way it **exits with
the command's own exit code** when the call itself worked. A refused call
prints nothing on stdout, and on stderr an error whose code says why:
`DEMO_SANDBOX_LIMIT` (each person gets one demo sandbox),
`DEMO_SANDBOX_STARTING` (one is being made: run `start` again shortly),
`DEMO_SANDBOX_NO_VAULT`, `DEMO_SANDBOX_FULL`, `DEMO_SANDBOX_NOT_CONFIGURED`,
`DEMO_SANDBOX_PROVIDER`, `DEMO_SANDBOX_NOT_OFFERED` (this OneCLI has no demo
sandbox), `VALIDATION_ERROR` and `RATE_LIMITED` (5 `start` calls in 10
minutes, 10 `open` links and 30 `run` calls a minute). `demo end` ends the
sandbox at once; `start`, `open` and `end` take `--dry-run`.

## What changed in 3.4

3.4 works with OneCLI 3.0 servers, as 3.0 to 3.3 do. What changed:

- At a terminal, answers are text, not JSON. Piped, they are JSON as
  before, compact instead of indented. Use `--json` for JSON at a terminal.
- `onecli vaults list` now lists your OneCLI vaults. Before 3.4 it listed
  external vault connections, such as 1Password.
- `manager …` is now `vaults`, `agents` and `tokens`; `auth login|logout|status|api-key`
  is now `login`, `logout`, `whoami` and `keys`. The old names still work,
  print the JSON they printed before, and warn on stderr. They go in 4.0.
- The 2.x commands (`secrets`, `apps`, `projects`, `rules`, `policy`, `org`,
  `counts`, `migrate`, and the 2.x `agents` subcommands) are gone: each
  says what replaced it. For a 2.x server, install CLI 3.2 with
  `ONECLI_VERSION=3.2.0`.
- `--quiet <key>` still works; `--fields <key>` is the JSON way.
- The Go module is `github.com/onecli/onecli-cli/v3`, so `go install` gets
  the latest 3.x.

The agent commands (`connect`, `status`, `items`, `check`, `request`,
`exec`, `run`, `attach`, `disconnect`) keep their names, flags and JSON.

## Configuration

| Setting | Variable | `onecli config` key |
|---------|----------|---------------------|
| The OneCLI API (default `https://api.onecli.sh`) | `ONECLI_API_HOST` | `api-host` |
| An API key to use instead of the stored one | `ONECLI_API_KEY` | |
| This agent's credential, instead of agent.env | `ONECLI_AGENT_CREDENTIAL` | |
| The folder for agent.env (default `~/.config/onecli`) | `ONECLI_HOME` | |
| The shell profile that reads agent.env | `ONECLI_PROFILE` | |
| The agent `onecli run` starts as (setups before 3.0) | `ONECLI_AGENT` | `agent` |
| `dev`: keep a second key and settings apart (`~/.onecli/credentials-dev`, `config-dev.json`) | `ONECLI_ENV` | |
| Updates: `auto` (default), `notify` or `off` | `ONECLI_UPDATE` | `update` |

The variable wins over the setting. Your key is stored in
`~/.onecli/credentials/api-key` (mode 0600), settings in
`~/.onecli/config.json`.

## Updates

onecli checks for a new release once a day, in the background, and
installs it once it has been out a day, so a bad release can be pulled
before it reaches you. `onecli update` installs the newest release now,
`onecli update 3.6.0` a given one (older ones too), and
`onecli update --dry-run` checks the release it would install, signature
included, without installing it.

```bash
onecli config set update notify   # tell me instead, at most once a day
onecli config set update off      # neither
```

`ONECLI_UPDATE=auto|notify|off` wins over the setting, and any other value
turns updates off. In CI (`CI` set) onecli never checks or updates on its
own, and the notice never shows when an agent runs onecli, with `--json`,
or off a terminal.
A onecli in a folder you cannot write to (installed with `sudo`) is
updated with `sudo onecli update`.

A release is installed only when its `checksums.txt` carries a signature
by a OneCLI release key (the public keys are in
[`internal/update/keys`](internal/update/keys)), the archive matches its
checksum there, and the new binary runs and reports the version asked
for. The old binary is swapped out in one rename, so a failed update
leaves it as it was.

To check a download yourself:

```bash
# Built by this repository's release workflow, from its tag
gh attestation verify onecli_3.6.0_linux_amd64.tar.gz --repo onecli/onecli-cli

# Signed by the release key (OpenSSL 3), and the archive matches
curl -fsSLO https://raw.githubusercontent.com/onecli/onecli-cli/main/internal/update/keys/release-1.pem
openssl pkeyutl -verify -rawin -pubin -inkey release-1.pem \
  -in checksums.txt -sigfile checksums.txt.sig
sha256sum --ignore-missing -c checksums.txt
```

## License

Apache 2.0
