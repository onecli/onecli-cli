# OneCLI CLI

The command line for [OneCLI](https://onecli.sh): give AI agents your apps
and keys without handing them the secrets. An agent gets an agent session:
a token for chosen services of one vault, with an end date. Its calls go
through the OneCLI gateway, which adds the real key on the way out. You
manage the vaults, their services and the agent sessions from the same
command.

## Install

```bash
curl -fsSL https://onecli.sh/cli/install | sh
```

Pin a version with `ONECLI_VERSION`:

```bash
curl -fsSL https://onecli.sh/cli/install | ONECLI_VERSION=3.9.0 sh

# Into a folder you name (it must exist), not /usr/local/bin or ~/.local/bin
curl -fsSL https://onecli.sh/cli/install | ONECLI_INSTALL_DIR=~/bin sh
```

On Windows, in PowerShell (no administrator rights needed):

```powershell
irm https://onecli.sh/cli/install.ps1 | iex
```

There, onecli signs you in, manages your vaults and agent sessions, and runs
one command through the gateway with `onecli exec`. `onecli run` and
`onecli connect` do not work on Windows itself yet: for those, use WSL.
Use `curl.exe` there, not PowerShell's own `Invoke-WebRequest`: Windows
PowerShell 5.1 sends its call past the gateway, with no key added, and
PowerShell 7 does not trust the gateway's certificate.

Or download a binary from [GitHub Releases](https://github.com/onecli/onecli-cli/releases),
or build it:

```bash
go install github.com/onecli/onecli-cli/v3/cmd/onecli@latest
```

onecli keeps itself up to date (see [Updates](#updates)); a build from
source does not.

## Quick start

You, starting an agent on your own machine:

```bash
onecli login                         # sign in once, in your browser
onecli vaults list                   # your vaults
onecli run --vault Production -- claude
```

`login` makes this computer one of your devices and stores one device key
(`oc_device_...`, 90 days), which manages as you and starts agent
sessions as this device. `onecli login --use-only` asks for a device key
that only starts agent sessions. `onecli devices list` shows your devices.

`run` starts an agent session for that run, for all the vault's services
(`--services github,Stripe` picks some), keeps it alive while the agent
runs, and ends it when the agent exits.

An agent, where it runs:

```bash
onecli connect                       # starts a session with the sign-in here
onecli services                      # what this session can use (never a value)
onecli request gmail                 # ready and with which account, or the one line to send your person
onecli request gmail --another       # the line to add a different account, also when one is ready
onecli exec -- curl https://api.github.com/user
```

On a computer where you ran `onecli login`, `connect` starts the session
with your sign-in and asks nobody: on the vault `--vault` names, else
`ONECLI_VAULT`, the nearest `.onecli.json`, the default from
`onecli vaults use`, or the only vault you reach. With no sign-in and no
token it starts nothing, and says the two ways in: `onecli signup
--computer agent` on the agent's own computer, `onecli login` with you
there. For a short job, start the session yourself and hand over its
token, which is shown once:

```bash
onecli sessions create --vault Production --services github --for 7d
# on the agent's machine, with the API that sessions create printed
printf '%s' "$TOKEN" | ONECLI_API_HOST=<api> onecli connect --token -
```

An agent with nobody to ask makes an account itself, and a person claims
it later:

```bash
onecli signup --computer agent --services github,linear   # no email, no password, no browser
onecli exec -- curl https://httpbin.org/bearer   # works at once, with the Test key
onecli wait                          # returns when the account was opened, claimed or connected
```

`signup` makes an unclaimed account with one vault and the Test key,
which lasts 7 days, and stores a key it never prints. `--computer` says
whose computer it is: `agent` (the agent's own: it becomes a machine on
one vault, with an auth key in `~/.onecli/credentials/auth-key` that has
no end and stops after 90 days unused) or `person` (the person's: it
becomes one of their devices, with a device key in
`~/.onecli/credentials/device-key`). Its answer holds a claim link, the
code the claim page shows, and a message ready to send. The person who
opens the link signs in or signs up the normal way, and what the agent
asked for is listed for them to connect. If they choose the other kind on
the claim page, the next command collects the new key by itself. Until then only
`onecli exec` works and only the Test key's host is reached. `connect`
and `run` answer `CLAIM_REQUIRED`. After the claim the same sign-in works
in the person's account, and nothing is run again. `onecli status` shows
the account, the link and the code at any time. `--email` lets only that
address claim.

With the token, `sessions create` prints the lines to run where the agent
runs, among them a setup command for a place with no onecli: put
`ONECLI_API_HOST` and `ONECLI_AGENT_TOKEN` in its environment, run that
command there once, and it writes the agent's settings.

## Commands

Run `onecli --help`, or `onecli <command> --help` for flags and examples.

**Agent commands**, run where the agent runs. They use the agent session's
own token, from agent.env or `ONECLI_AGENT_TOKEN`, never your key:

```
onecli request <app|host>        Get the line to send your person to add Gmail, GitHub or any app
onecli connect                   Connect this shell to an agent session
onecli status                    Show this agent session
onecli services                  List the services this session can use
onecli check <method> <url>      Ask what a call would do, without sending it
onecli exec -- <command>         Run one command through the gateway (an agent runs this)
onecli approvals                 See, collect and cancel the calls that wait for approval
onecli disconnect                End this agent session
```

Signed in with `onecli login` and with no session connected here, `status`,
`services`, `check` and `exec` use a short agent session this device
starts (you do, with an API key alone) on a vault it reaches
(`--vault`, `ONECLI_VAULT`, or `onecli vaults use`). `onecli logout` ends
it.

`onecli run` with your sign-in starts a session for that run alone, for
all the vault's services or the ones `--services` names. The agent it
starts gets a local proxy and a local address for its own `onecli`
commands (`ONECLI_RUN_SESSION`): never the session's token, and never a
key: not the auth key, not the API key. Inside the run, `onecli status`,
`services`, `check` and `exec` speak for that run's session.
`onecli connect` is refused there: the run has its own agent session.
For another service, you add it on the session's page.

Inside `onecli run` the agent holds no token, so the session part of a
OneCLI SDK cannot be used there: use the onecli commands. Under
`--enforce` nothing but the gateway is reachable, so an SDK cannot call
the OneCLI API at all.

With `--enforce`, the agent runs in an OS sandbox whose only way out is
the gateway, and where your OneCLI, SSH and AWS keys cannot be read.
Without `--enforce`, the agent runs as you and can read your files, your
OneCLI keys among them.

For Claude Code, that is its own sandbox. It holds the commands Claude
runs, and Claude's file tools cannot open your keys either. Outside it,
and so not held by `--enforce`, are hooks, MCP servers, plugins, commands
you type after `!`, and what your own Claude Code settings leave open.
Under `--enforce`, Claude cannot edit its own settings, hooks, skills,
commands or agents: a hook in one would run outside the sandbox.

The sandbox walls the agent in. It does not wall others out: with
`--enforce` the agent's way out is a local port with no password, so
while the run lives, other programs on this machine can use the session
through that port.

With `--enforce` over an agent session this place already holds (after
`onecli connect`), the agent's own `onecli` commands (`status`,
`services`, `check`) cannot reach a OneCLI API at this
machine's own address. Its calls through the gateway work.

**Sign in**, once per device or machine:

```
onecli login | logout | whoami
onecli signup | wait
```

**Start agents**, with this device's sign-in (`onecli login`), or a
machine's auth key in `ONECLI_AUTH_KEY`:

```
onecli run -- <command>
onecli sessions list | get | create | rename | extend | end
onecli sessions services add <session> <service> | remove <session> <service>
```

**Manage OneCLI**, as a person signed in with `onecli login`:

```
onecli vaults list | get | create | rename | delete | use
onecli vaults services list | get | add | set-value | rename | move | delete
onecli vaults sources list | connect | disconnect
onecli machines list --vault <vault> | get | create | update | pause | resume | delete
onecli machines keys list <machine> | create <machine> | revoke <machine> <key>
onecli devices list | rename <device> <name> | sign-out <device>
onecli keys list | get | revoke
onecli mcp apps list | allow <app> | block <app>
```

## Devices, machines and auth keys

A **device** is a computer a person ran `onecli login` on. It holds one
device key, which acts as its person: it manages (unless it signed in with
`--use-only`) and starts agent sessions as that device. `onecli devices
sign-out <device>` revokes its key, ends its agent sessions and removes it.

A **machine** belongs to one vault, for a place with no person at it: a
CI job, a server. It holds auth keys
(`oc_auth_...`), and an auth key does one thing: it starts agent sessions
on its machine's vault, and changes and ends the sessions it started. It
manages nothing.

```bash
onecli machines create --vault Production --name ci-runner   # prints its auth key once
```

The key is printed once. Put it in the job's or the server's secret
store, set `ONECLI_AUTH_KEY` from there, and run, with nothing else set
up:

```bash
onecli run -- claude
```

or store it, read from standard input (a key is never an argument):

```bash
onecli login --auth-key - < key-file
```

An auth key has no end date: it stops by itself after 90 days unused. A
machine holds several at once, so a key is replaced with no downtime: `onecli machines keys
create`, switch, `keys revoke`.
`onecli machines pause <machine>` stops a machine and its sessions at
once, and `resume` brings the same keys and sessions back.

Which key a command uses, of the ones the run holds:

| The command | Uses |
|-------------|------|
| Starts an agent session (`run`, `exec`, `sessions create`, `connect`) | the auth key, else the device key, else the API key |
| Reads, or changes a session | the API key, else the device key, else the auth key (which sees its machine's vault and the sessions it started) |
| Manages (vaults, services, machines, devices, API keys) | the API key, else the device key. With an auth key alone it is refused: `FORBIDDEN`, exit 5. A use-only device key is refused by the server: `FORBIDDEN` |

A key in the environment (`ONECLI_AUTH_KEY`, `ONECLI_API_KEY`, or both) is
the whole sign-in of that run: nothing `onecli login` stored is used with
it. `onecli run` and `onecli exec` never pass a key on to the command they
start.

A `<vault>` is its id, or its exact name or slug. A name in another case
is offered as a hint, never used. A `<service>` is its id, or its exact
name, or an app or a host only one service of the vault has. A word two
services share is a `CONFLICT` that lists them.

**Other:** `onecli update`, `onecli config get|set`, `onecli version`,
and the help topics
`onecli help output`, `onecli help exit-codes`, `onecli help environment`.

## Agent sessions

An agent session is what an agent holds: one token, for the services you
picked in one vault, until its end date. It ends at that date, when you end
it (`onecli sessions end`), or when the agent ends it itself
(`onecli disconnect`). An ended session never comes back.

```bash
onecli sessions list                               # the live ones
onecli sessions extend <session> --for 7d            # move its end date
onecli sessions services add <session> Stripe        # from its next call on
onecli sessions services remove <session> github
onecli sessions end <session>
```

An agent cannot ask for more. When its session lacks a service, or its
time runs out, it tells you: add the service (above, or on the session's
page), or start a new session.

## Adding a key

A key's value is never taken on the command line, where `ps` and your shell
history would show it. `vaults services add` asks for it without echo, or
reads it from standard input. It is sent once and no command shows it again.

```bash
onecli vaults services add --vault Production --name Stripe --host api.stripe.com
onecli vaults services add --vault Production --provider anthropic < claude.key
onecli vaults services set-value <service> < new.key
```

### From a secret manager

A key can read its value from 1Password or Bitwarden instead: it holds a
reference to an item, and the gateway reads the value when a call needs it.
Connect the secret manager to the vault once. The token or pairing code
is read from standard input or a hidden prompt, never a flag:

```bash
onecli vaults sources connect --vault Production --provider 1password < token.txt
onecli vaults sources connect --vault Production --provider bitwarden   # the code of 'aac listen --psk'
onecli vaults sources list --vault Production

onecli vaults services add --vault Production --name Stripe --host api.stripe.com \
  --from 1password --ref op://dev/stripe/credential
onecli vaults services add --vault Production --name GitHub --host api.github.com \
  --from bitwarden --find github.com          # approve on your computer
onecli vaults services add --vault Production --name GitHub --host api.github.com \
  --from bitwarden --item <item-id> --field password
onecli vaults services set-value <service> --from 1password --ref op://dev/stripe/new
onecli vaults sources disconnect bitwarden --vault Production
```

Everyone who manages the vault can use anything the connected account can
read: give it access only to what agents need. `vaults services list` and
`get` show where each key reads from (`source`), never a value.

An API key is sent as `Authorization: Bearer <key>`, as in the dashboard.
For an API that wants it elsewhere, add `--header X-Api-Key` (that header,
as it is), `--param key` (a URL parameter) or `--path-template /bot{value}`
(in the URL path).

Apps (GitHub, Gmail and the rest) are connected on the vault's page in the
dashboard.

## Two services for one call

When more than one service could serve a call (two Gmail accounts, or two
keys for one host), the gateway refuses it with `multiple_services` (409)
and lists their ids. A call names the one to use with the
`x-onecli-service-id` header. For a tool that cannot send a header, name it
for every call the command makes:

```bash
onecli services                                # each account's name, app and id
onecli exec --service-id <service> -- gh pr list
onecli check GET https://api.github.com/user --service-id <service>
```

The service counts only where it could serve the call: a call to another
host is unchanged. An id this session cannot use fails with `NOT_FOUND`
before the command runs. `onecli check --service-id` answers for that
service, and blocked with the code `service_not_found` for an id the
session does not have.

`onecli request gmail` says which account is ready. To add a different one,
`onecli request gmail --another` gives the line to send your person, also
when Gmail is ready.

## When the proxy is blocked

Some hosted platforms put their own proxy in front of an agent and refuse
to tunnel through the gateway. `onecli exec` checks the proxy path once
before the command runs, and where it is blocked (but the gateway still
answers at its address) it sends each call to
`https://<gateway>/r/<host>/<path>` instead, with the session token added
by onecli and through the platform's own proxy settings. It says so in one
line on stderr. The command trusts a certificate made for this run only:
its key never leaves memory, and the file is removed when the command
ends. HTTP/1.1 only: a WebSocket gets a 502. `onecli exec --dry-run` says
which way it would use (`"way": "proxy"` or `"address"`).

## A call that waits for approval

A rule can make a call need a person's approval. OneCLI then keeps the
call and answers it at once with `403 approval_pending`: nothing was sent
yet. The answer holds an `approval_id` and the `url` of the page where the
person approves or denies. What an agent does:

1. Run the command with `onecli exec -- <command>`.
2. It stops with `approval_pending` and a link. Give your person the link.
   They approve the call, or the whole command.
3. When they approved, run the same command again. If it stops again,
   repeat.

When the person approves the call, OneCLI sends the kept call itself,
once, and keeps the service's answer for 15 minutes: the same command run
again gets it.

When the person approves the whole command, nothing was sent. One
approval of a command covers one run of it: its calls to that service go
through without asking. Approved on a read, it covers reads only: the
first change asks again. 15 minutes at most. Another run, or another
command, asks again. Approved on a read, only that command's waiting
reads end: a waiting change of the same command stays waiting for its own
answer. A read is a request that only reads: a GET or HEAD, or git's
clone or fetch. A GET that runs code or changes data, as a few services
have, is not one. For this, `onecli exec` tells the gateway the
command line with each call of the command, and the person sees it on the
approve page. Values that look like credentials are shown as `***`. A
command line longer than 512 bytes is not told: each of its calls is
approved by itself.

For a command that makes several calls, ask the person to approve the
whole command. Approved call by call, a later run sends again a write
that already gave its answer: a new approval, and approving it does the
write a second time.

Every tool an agent has for a call that waits:

| Tool | What it does |
| --- | --- |
| `onecli approvals` | Lists the calls of this session that wait, and the approve page |
| `onecli approvals wait <id>` | Waits for a call's outcome, and prints the service's answer |
| `onecli approvals cancel <id>` | Takes a waiting call back, or drops a read's kept answer |
| `X-OneCLI-Replaces: <id>` | A header of a new call: it takes the place of the waiting call with this id |
| `X-OneCLI-Keep: false` | A header of a call: it is not kept, and waits on its open connection for up to 3 minutes |
| `onecli status` | Prints the approve page as `approve_url` |

The states of a call, and what to do:

| State | What it means | What to do |
| --- | --- | --- |
| `waiting` | Nobody answered yet | Give your person the link |
| `sending` | Approved, and OneCLI is sending it | Wait for it |
| `answered` | Sent, and its answer is kept | Run the same command again, or `onecli approvals wait <id>` |
| `command_approved` | The person approved the whole command. Nothing was sent | Run the same command again |
| `denied` | Nothing was sent | Do not send it again on your own |
| `expired` | Nobody answered in 15 minutes. Nothing was sent | Run the command again when your person is there |
| `cancelled` | The call was taken back. Nothing was sent | Send it again if it is still wanted |
| `unknown` | Approved and sent, and no answer came back. It may have run | Check before you send it again |

`onecli approvals wait` writes the answer's body to stdout, byte for byte
as the service sent it, and everything else to stderr, so it pipes. It
sends nothing, so it is safe to run again. Its exit code says how the wait
ended:

| Exit | Code | The call |
| --- | --- | --- |
| 0 | | was answered: the body is on stdout, the status on stderr |
| 3 | `NOT_FOUND` | is not one of this session, or its 15 minutes are over |
| 10 | `APPROVAL_DENIED` | was denied. Nothing was sent |
| 11 | `APPROVAL_EXPIRED` | was not answered in 15 minutes. Nothing was sent |
| 12 | `APPROVAL_CANCELLED` | was cancelled. Nothing was sent |
| 13 | `APPROVAL_UNKNOWN` | was sent, and no answer came back: it may have run |
| 14 | `APPROVAL_PENDING` | still waits when `--timeout` (default 15m) passed |
| 15 | `APPROVAL_COMMAND_APPROVED` | was not sent: the person approved the whole command. Run the same command again |

`--json` prints one object instead: the call, its state, and the answer's
status, headers and body.

The same call sent again, by running the same command again, gets the
answer too. What it gets after that depends on the call:

- **A call that changes something** (every method but GET and HEAD) is
  told its answer once, by `onecli approvals wait` or by the same call
  sent again. Sent after that, it is a new call and a new approval, and
  approving it does the thing a second time.
- **A read** (GET or HEAD) that the service answered with no error gets
  that same kept answer every time it is sent again, for the 15 minutes.
  It is not sent to the service again. `onecli approvals wait` says so on
  stderr, with the time it ends, and `--json` has `"read_again": true`.
  `onecli approvals cancel <id>` drops the kept answer: the same call sent
  after that is a new call and a new approval. The header
  `X-OneCLI-Replaces: <id>` on the new call does the same in one step.
- **Everything else** is told once, for a read too: denied, expired, an
  error from the service, and an answer whose body was not kept.

A call sent with `onecli exec` ends at once with that 403, so when its
command ended `exec` says on stderr each kept call of the session that
waits, with the command that collects its answer, and the approve page.
It looks after a command that exits non-zero. Where `exec` sends the
calls to the gateway's address it reads every answer itself, so there it
looks after an answer that said a call waits, whatever the exit code, and
not otherwise. Anywhere else a command that exits 0 costs no call: if a
service answered 403 `approval_pending` and the command still exited 0,
`onecli approvals` lists what waits.

A command that still runs after 1.5 seconds is watched as it runs too:
`exec` looks every few seconds and says each call of the session that
waits and was not said yet. That may be a call an earlier command left
waiting. Each line names its call, and the command to run again is the
one that call came from.

```
onecli: a call waits for your person's approval, and nothing was sent yet: POST api.example.com/v1/refunds. They can approve the call or the whole command it came from. Once they did, run that command again. For this call's answer alone: onecli approvals wait 0f8e7c1a-5d1b-4c0e-9a57-2f6d3b1c9e44
onecli: your person approves or denies at: https://app.example.com/approve/...
```

With a sign-in, the `onecli approvals wait` of the first line ends with
`--vault` and the vault `exec` used, so it reaches the same session from
any folder.

A few calls cannot be kept: a body over 1 MiB, git, and a call to a model
provider. Under `onecli exec`
they stop at once too, with `approval_pending` and the link. Nothing of
them is stored, so your person can only approve the whole command or
deny. When they approved, the agent runs the same command again, and its
calls go through without asking. A read whose answer is over 1 MiB: ask
your person to approve the command. A clone or fetch is covered whole by
one approval of its command. An organization's kept calls also share one
size limit: past it, a call stops this way too, and an answer is kept
without its body (`approval_answer_too_large`). `onecli approvals` lists
such a call with `"command_only": true`, and `exec` says it on stderr:

```
onecli: a call waits for your person's approval, and nothing was sent: POST api.example.com/v1/upload. OneCLI could not keep this call, so they approve the whole command it came from. Once they did, run that command again.
onecli: your person approves or denies at: https://app.example.com/approve/...
```

Such a call waits on its open connection instead, for up to 3 minutes,
only when there is no command to approve (it was not run with
`onecli exec`, or its command line is over 512 bytes), when it was sent
with the header `X-OneCLI-Keep: false`, for Postgres, and for a request
whose answer carries a secret (GitHub's secret scanning alerts): only
that one call can be approved, not its command. The command that
made it only waits. (A WebSocket that needs approval is refused: it never
waits.) The header applies to a new call only: while the same call of the
session is still kept, it is answered as that kept call, with or without
it, so collect its outcome or cancel it first.

The person answers a held call while it waits. If nobody answers in those
3 minutes it fails with 403 `manual_approval_denied`, `reason: "expired"`,
and the answer carries `url`, the approve link. The agent tells its person
and gives them the link first, and sends the call again when they are
ready. For a call sent with the header under `onecli exec`, they can
approve the whole command on that page. While the command runs, `exec`
says each held call too:

```
onecli: the gateway holds a call for your person's approval: POST api.example.com/v1/uploads
```

`exec` prints the link of the approve page and opens nothing: the agent
gives the link to its person. Only an `http` or `https` link of the expected
shape is printed. The command's stdout and exit code are never changed.

## git and gh

agent.env, `onecli run` and `onecli exec` set what git and gh need to work
through the gateway. An agent holds no SSH key and SSH never reaches the
gateway, so `GIT_CONFIG_COUNT`, `GIT_CONFIG_KEY_n` and `GIT_CONFIG_VALUE_n`
(git 2.31 or later) rewrite GitHub and Gist SSH remotes to https. They go
after any settings your shell already passes git this way, such as a
container's `safe.directory`, and `ONECLI_GIT_CONFIG_AT` says where they
start, so a shell started from one that has them adds none. `GH_TOKEN` is a
placeholder, since gh refuses to run without one: the gateway replaces it
with the session's credential. It replaces any `GH_TOKEN` of your shell, so
a real token never reaches the agent.

`connect` writes the same into Claude Code's `~/.claude/settings.json`, so
Claude Code started from an editor, without agent.env, has them too. The
rewrites go after any git settings that file's `env` already passes. Its
values are fixed, so they take the place of git settings a shell passes
the same way: put such a setting in that `env`, or in a git config file.
`disconnect` takes the rewrites out and puts the file's own count back.

jcode takes any `GH_TOKEN` for a GitHub Copilot login: it would start on
Copilot, and its first message would fail. So for jcode the placeholder is in
a gh login folder of its own, `gh-config`, named by `GH_CONFIG_DIR`, and
`GH_TOKEN` is empty. That is so in `onecli run -- jcode`, and in every shell
that reads agent.env where jcode has its folder (`~/.jcode`, or the one
`JCODE_HOME` names). There:

- Your own gh aliases and settings do not apply.
- A script that reads `GH_TOKEN` itself can use `GH_TOKEN=$(gh auth token)`.
- Do not run `gh auth login`, `refresh`, `switch` or `logout`. gh keeps its
  logins in the system's keyring, whatever its folder, so they can change
  your own. With the placeholder in `GH_TOKEN`, gh refuses them.
- `GH_TOKEN` keeps the placeholder when the shell has a `GITHUB_TOKEN`, which
  gh would use in its place. Set yours before agent.env is read: gh uses one
  that is set later, such as in `~/.zshrc`.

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
0 ok, 1 error, 2 sign-in or session needed, 3 not found, 4 conflict,
5 forbidden or denied, 130 interrupted. Exit 2 has two codes:
`AUTH_REQUIRED` (sign in, or connect: a session that is over never comes
back) and `SESSION_PAUSED` (the agent session is paused and works again by
itself: connect nothing, tell whoever can manage your session). `exec` and
`run` exit with the command's own code.

Every command that changes something takes `--dry-run`. Deleting a vault
or a service, ending an agent session and revoking an API key ask first;
where no one can answer (a script, CI, an agent, `--json`) they need
`--yes`.

## Configuration

| Setting | Variable | `onecli config` key |
|---------|----------|---------------------|
| The OneCLI API (default `https://api.onecli.sh`) | `ONECLI_API_HOST` | `api-host` |
| A machine's auth key (`oc_auth_...`): starts agent sessions, for a CI job or a server | `ONECLI_AUTH_KEY` | |
| A person's API key (`oc_key_...`): manages | `ONECLI_API_KEY` | |
| This agent session's token, instead of agent.env | `ONECLI_AGENT_TOKEN` | |
| The vault the sign-in uses (id, name or slug) | `ONECLI_VAULT` | `vault` |
| Set by `onecli run` for the agent it starts: a local address its own `onecli` commands use. Not a token | `ONECLI_RUN_SESSION` | |
| The folder for agent.env (default `~/.config/onecli`) | `ONECLI_HOME` | |
| The one shell file that gets the line reading agent.env (default: `~/.profile`, `~/.zprofile` for zsh, and `~/.bash_profile` or `~/.bash_login` when one exists) | `ONECLI_PROFILE` | |
| `dev`: keep a second sign-in and settings apart (`~/.onecli/credentials-dev`, `config-dev.json`) | `ONECLI_ENV` | |
| Another folder for the sign-in, as an absolute path (default `~/.onecli/credentials`): for an app with a sign-in of its own, below | `ONECLI_CREDENTIALS_DIR` | |
| Updates: `auto` (default), `notify` or `off` | `ONECLI_UPDATE` | `update` |
| Keep the OneCLI skill in coding agents' skills folders: `auto` (default) or `off` | `ONECLI_SKILL` | `skill` |

The variable wins over the setting. A sign-in is stored in
`~/.onecli/credentials` (mode 0700), each file mode 0600: `device-key`,
`device` (the device's id), `api-key` or `auth-key` (a key pasted with
`onecli login --api-key -` or `--auth-key -`), `api-host` (the API the keys
were made at, the only one they are sent to), and `sessions.json` (the
sessions the sign-in's commands share). Settings are in
`~/.onecli/config.json`.

### An app with a sign-in of its own

An app that runs `onecli` for itself can sign in apart from you on the same
computer. It names a folder of its own in `ONECLI_CREDENTIALS_DIR`, on every
command it runs, and is then another device of yours: signing one out leaves
the other signed in.

```bash
export ONECLI_CREDENTIALS_DIR="$HOME/.my-app/onecli"
onecli login --use-only --device-name "my-laptop · my-app"
```

- The folder must hold nothing else: a sign-in and a sign-out remove files
  there.
- The config file stays yours. The app names its API in `ONECLI_API_HOST` and
  its vault with `--vault` or `ONECLI_VAULT`: it never uses or changes your
  default vault.
- `onecli run --enforce` is refused with the variable set. The sandbox hides
  the default folders only, so an agent you start with `--enforce` yourself
  can read the app's folder too.

## The OneCLI skill

After a command, onecli keeps its skill in the skills folder of each coding
agent whose config folder exists in your home: Claude Code, Cursor, Codex,
Hermes, jcode, OpenCode and OpenClaw. It goes where the agent reads skills:
`~/.agents/skills` for Codex and `~/.config/opencode/skills` for OpenCode,
`skills` in the agent's own config folder for the others. No session or
sign-in is needed. It reads the page the OneCLI API serves, and the files
that page names (`run.md`, `placeholders.md`, `writes.md`, `errors.md` and
`connections.md`, kept beside it), in the background, so a command never
waits for it. It reads them only over https, or over plain http from this
computer: an API on another host over plain http gets no skill synced,
since anyone on the way could change the page. The API is the one your
agents' calls go to: `ONECLI_API_HOST`, then the API that started the
session in agent.env, then the one you signed in at.

`onecli run` makes sure the agent it starts has the skill before it starts,
and a person is told when it could not. An agent onecli does not know gets
it under `~/.onecli/skills/onecli`, named by `ONECLI_SKILL_PATH`. A run also
removes the `onecli-gateway` skill older versions installed, once the
`onecli` skill is there to replace it, and the hook they registered for
agents that never ran it. Claude Code keeps its hook, which now tells it to
load the `onecli` skill.

The CLI overwrites a skill file only while it is byte for byte what the CLI
last wrote there. A file someone else put there stays, also a OneCLI skill
installed by hand, and so does one you changed. Such a file is never brought
up to date, so a person at a terminal is told which agents have one, after a
command or before `onecli run` starts an agent: the first time, and again
when the skill changed and the file lacks that too, at most once a day. To
get the CLI's again, delete the file. The next sync writes it, and
`onecli run` does so before its agent starts.

`connect` writes the session's proxy settings into Claude Code's
`~/.claude/settings.json` too, when `~/.claude` exists, for its next start.
`disconnect` removes those settings, but leaves the skill installed.

An agent sends no model call before it has a login, so in a fresh sandbox
Claude Code and Codex say "Not logged in" although the vault holds a model
key. For each model key the session holds, `connect` gives the agents that
are set up here, and have no login of their own, a stand-in:

| Agent | Model key | The stand-in |
| --- | --- | --- |
| Claude Code | Anthropic | `ANTHROPIC_AUTH_TOKEN` in the `env` of `~/.claude/settings.json` |
| jcode | Anthropic | a login in `~/.jcode/auth.json`, or in the folder `JCODE_HOME` names |
| Codex | OpenAI | a login in `~/.codex/auth.json`, or in the folder `CODEX_HOME` names |

Codex's stand-in is a ChatGPT login when the session holds a ChatGPT
sign-in, and a key when it holds OpenAI keys only. A model key the vault's
permissions keep from the session gets no stand-in.

A stand-in is a fixed value and no credential: the gateway replaces it with
the vault's on each call. An agent that has a login of its own keeps it,
and `connect` makes no agent's folder. A login counts also where onecli
cannot read it: in the system's keychain, in an environment variable, in
settings an organization manages for Claude Code, or as an Anthropic
profile. `onecli connect --dry-run` lists the agents that would get one.

`onecli run` gives the agent it starts a stand-in too. For Claude Code it is
the same token, in the agent's environment only. `disconnect` takes the
stand-ins out, and leaves a login that is not one. It does so in a place
that holds no session too, where `onecli run` gave one. One it could not
take out is named in its answer, and `onecli disconnect` again tries it
again.

While Claude Code's stand-in is in its settings, it is used in place of a
login you make there later. To use your own login, run `onecli disconnect`
first.

It syncs once an hour, and when the CLI's version or the API changes: the
skill changes with the API, not with the CLI, so an agent's copy stays close
to what the gateway answers. A failed try is made again after an hour too.
After a command, a person at a terminal is told once which agents got the
skill. In CI (`CI` set) nothing is synced. To stop it, run
`onecli config set skill off`. `ONECLI_SKILL=auto|off` wins over the
setting, and any other value turns it off. Files already written stay.

## The gateway's certificates

A session trusts the gateway's certificates, which change now and then.
onecli reads them again about once a day, in the background, for the session
of `agent.env` and those your sign-in started, so a session that lasts keeps
working. A failed try leaves what is there and is made again after an hour.
It runs in CI too. An API reached over plain `http://` on another host is
left out.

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
