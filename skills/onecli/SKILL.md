---
name: onecli
description: Use the onecli command to connect an AI agent to a OneCLI vault and call APIs through the OneCLI gateway, or to manage vaults, items, agents, connect tokens and API keys. Use when a task mentions OneCLI, onecli, a vault, a connect token, agent.env, or calling an API without holding its key.
---

# onecli for agents

OneCLI lets an agent call APIs without holding their keys. The agent
connects to a vault once; after that its HTTPS calls go through the OneCLI
gateway, which adds the right credential on the way out. You never see a
key's value, and no onecli command prints one.

## How onecli answers you

- Run from an agent, stdout is not a terminal, so every answer is **one
  compact JSON value** on stdout. You need no flag. `--fields a,b` keeps
  only those keys.
- Errors go to **stderr** as `{"error": "...", "code": "...", "action": "..."}`.
  Do what `action` says before trying anything else.
- Exit codes: 0 ok, 1 error, 2 sign-in or connection needed, 3 not found,
  4 conflict, 5 forbidden (do not retry), 130 interrupted. `onecli exec`
  and `onecli run` exit with the command's own code.
- `onecli <command> --help` is short and has examples. `onecli help
  exit-codes` lists every error code.
- onecli updates itself in the background. If a command or flag shown here
  is missing, `onecli update` installs the newest release.

## Connect, then work

```bash
onecli status                     # connected? to which vault? (exit 2: not connected)
onecli connect oc_connect_...     # with a token your person gave you
onecli connect                    # no token: prints a link and a code for your person
                                  # on stderr, then waits for them to approve
onecli items                      # what you can use: apps and keys, never a value
onecli check GET https://api.github.com/user   # what a call would do, without sending it
onecli exec -- curl https://api.github.com/user   # one command through the gateway
onecli request github             # ask your person for an app you lack (prints a link)
onecli attach claude              # put the skill and proxy settings into your config
onecli disconnect                 # when you are done
```

- Never put a token or a credential in a file, a commit or a message. Read a
  token from standard input with `onecli connect -` when you can.
- `check` answers `allowed`, `blocked`, `needs_approval`, `no_item` or
  `destination_refused`. Do not send a call that is blocked.
- A call refused with `multiple_connections` (409) could use more than one
  item, and lists their ids. Send the `x-onecli-connection-id` header with
  one of them, or, for a tool that cannot add a header, run it with
  `onecli exec --item <id> -- <command>`. `onecli items` shows every id.
- When `connect` with no token prints a link and a code, show both to your
  person exactly as printed, and wait.

## Managing, for a person who signed in

These use the person's own key (`onecli login`). Run them only when the
person asks.

```bash
onecli whoami
onecli vaults list
onecli vaults items list --vault Production
onecli agents list --vault Production
onecli tokens create --vault Production --name helper   # a one-use token, shown once
onecli keys list                                        # metadata only
```

- A `<vault>` is its id, or its exact name or slug. A name two vaults share
  is a `CONFLICT` that lists their ids: use an id.
- Run a write with `--dry-run` first. Deleting a vault or an item,
  disconnecting an agent and revoking an API key need `--yes` when run by
  an agent; use it only when the person asked for that exact change.
- A key's value goes in only through standard input
  (`onecli vaults items add --vault V --name N --host H < file`), never as
  an argument. Never ask the person to paste a key into the chat.

## Older names

`onecli manager …` and `onecli auth …` are the names from before 3.4. They
still work and print the JSON they printed before, with a warning on stderr.
Prefer `vaults`, `agents`, `tokens`, `login`, `whoami` and `keys`.
