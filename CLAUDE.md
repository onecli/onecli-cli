# OneCLI CLI

The `onecli` command: an agent holds an agent session (a token for chosen
services of one vault, with an end date) and calls APIs through the OneCLI
gateway; people manage vaults, their services, agent sessions and
keys.
Go, cobra + pflag, one static binary.

## Commands

```bash
task build         # Build the onecli binary
task test          # Run all tests
task test:race     # Run tests with race detector
task lint          # Run golangci-lint
task fmt           # Format all Go files
task tidy          # Clean up dependencies
task clean         # Remove build artifacts
```

Before a PR: `gofmt -l .` is empty, `go vet ./...`, `golangci-lint run ./...`
and `go test -race ./...` pass. Help text is pinned in
`internal/cli/testdata/help/`: after changing it on purpose, run
`go test ./internal/cli -run HelpGolden -update` and review the diff.

## Layout

```
cmd/onecli/          # main: os.Exit(cli.Main(version, os.Args[1:])), nothing else
internal/cli/        # the command tree, one file per command family
  root.go            #   root command, groups, Run, usage errors
  factory.go         #   Factory: streams, env, clients; the only way out to the world
                     #   and the one rule for which key a command uses: ownerClient (API key, else device key),
                     #   starterClient (auth key, else device key, else API key),
                     #   readerClient (API key, else device key, else auth key)
  flags.go checks.go #   shared flags (--yes, --dry-run) and input checks
  errors.go          #   cliError → exit code + {error, code, action}
  help.go            #   help layout and topics (output, exit-codes, environment)
  connect.go status.go services.go check.go exec.go agent_settings.go disconnect.go run*.go
                     #   agent commands, one file each (run has several)
  approvals.go hold_watch.go
                     #   the calls that wait for a person's approval: list, wait, cancel,
                     #   and what exec says of them on its command's stderr
  held_session.go    #   the session this place holds: its token, agent.env, the certificate
  kind.go platform.go #  which agent and system this is
  login.go logout.go whoami.go sessions.go
                     #   sign-in commands, and starting agent sessions
  vaults.go vaults_use.go vault_services.go machines.go devices.go keys.go
                     #   commands that manage, one file per group
  session_common.go  #   a session's end (--for, --no-expiry) and how a <service> is named
  vault_ref.go vault_pick.go confirm.go rows.go
                     #   naming a vault, choosing one, asking first, the JSON a command prints
  signin_session.go  #   the agent session a sign-in's commands share
  run_session.go     #   the session `run` uses: the one held here, or its own
  ca_refresh.go      #   the daily background refresh of the gateway certificates sessions here hold
  update.go          #   onecli update, the background check it starts, and the notice after a command
internal/output/     # Printer: text at a terminal, JSON otherwise; errors; prompts; Clean
internal/api/        # client for the person's calls (/v2, API key), one file per resource
internal/sessionapi/ # client for a session's own calls (its token)
internal/sessionenv/ # agent.env, the CA bundle, gh's login folder, the shell profile line
internal/auth/       # the stored sign-in (~/.onecli/credentials, or the folder ONECLI_CREDENTIALS_DIR names:
                     #   device-key, device, api-key, auth-key, api-host, 0600)
internal/filelock/   # the lock both stores of the credentials folder take around a read-then-write
internal/ownerfs/    # folders and files for their owner alone: a mode, or an access list on Windows
  ownerfstest/       #   the check of that, for tests
internal/sessionstore/ # the sign-in's agent sessions (~/.onecli/credentials/sessions.json, 0600)
internal/localproxy/ # the loopback forwarder that adds a session's token for a command
internal/config/     # ~/.onecli/config.json and the ONECLI_* variables
internal/exitcode/   # exit codes and error codes
internal/update/     # self-update: releases, signature and checksum checks, the swap, the daily check
  keys/              #   the release public keys (Ed25519 PEM) a release must be signed by
  updatetest/        #   a fake release server for tests
internal/validate/   # checks at the boundary: ids, URLs, keys, control characters
internal/e2e/        # tests of the real binary with the system's curl, against a stand-in API and gateway
```

## Releases

release-please tags `vX.Y.Z`; `publish.yml` runs goreleaser in the `release`
environment, which holds `RELEASE_SIGNING_KEY` (the private half of
`internal/update/keys/release-1.pem`; `release-2.pem` is its offline
backup). goreleaser signs `checksums.txt` into `checksums.txt.sig`, and
`actions/attest` adds build provenance. `onecli update` installs nothing
without that signature. Only the key check and goreleaser steps get the key,
and no repo code runs in them: the tests have a step of their own, so keep
`go test` out of goreleaser's hooks. To rotate the key, ship a release that
trusts the new public key first, then sign with it. CI's `release` job
builds and signs a snapshot with a throwaway key on every PR.

Greptile does not review release-please's PR, so `release-pr-check.yml`
writes the required `Greptile Review` check on it, and only when it changes
nothing but `CHANGELOG.md`. Never name a job `Greptile Review`: it would
count as the review.

## Output contract

- Answers go to stdout, everything else (warnings, prompts, progress,
  errors) to stderr. Commands never touch `os.Stdout`/`os.Stderr`: they
  write through `f.Printer()` and `f.Streams`.
- At a terminal: tables, details and short messages, with colour unless
  `NO_COLOR` or `TERM=dumb`. Piped or redirected: compact JSON, one value.
  `--json` and `--fields a,b` force JSON. Help is always text.
- Every command passes its result with a view: `f.Printer().Print(v, view)`.
  The JSON is `v` itself (snake_case keys); the view is how it reads for a
  person (`output.Table`, `output.Detail`, `output.Message`).
- Errors: `✗ message` and `Next: action` at a terminal;
  `{"error","code","action"}` on stderr otherwise. Return a `*cliError`
  with an exit code from `internal/exitcode`; never print and exit yourself.
- Exit codes: 0 ok, 1 error, 2 auth, 3 not found, 4 conflict, 5 forbidden,
  130 interrupted. `exec` and `run` exit with the command's own code.
  `approvals wait` adds 10 to 15, one for each way a wait ends without an
  answer (`onecli help exit-codes`).
- Server text shown at a terminal goes through `output.Clean`.

## Rules for commands

- **No secret value is ever printed, logged or put in an error.** A
  service's value is read from stdin or a hidden prompt only, never a flag
  or an argument; dry runs show `[hidden]` and do not read it. Two
  secrets are ever printed: a new agent session's token, once, from
  `sessions create`, and a new auth key, once, from `machines create`
  and `machines keys create`. A session token is taken
  from stdin or `ONECLI_AGENT_TOKEN`, never an argument. An auth key is
  taken from stdin or `ONECLI_AUTH_KEY`, never an argument. Errors never
  repeat an argument that may be a secret (`shownWord`).
- Every write takes `--dry-run`. Anything that cannot be undone asks first
  (`f.confirm`), and needs `--yes` when no person can answer (a pipe, CI,
  an agent, `--json`).
- Check input before any call (`checks.go`, `internal/validate`): a bad
  value is a `VALIDATION_ERROR` and is never sent.
- A `<vault>` argument is an id, or an exact name or slug
  (`resolveVault`): never a guess; a shared name is a `CONFLICT`.
- A `<service>` argument is an id, an exact name, or an app or a host only
  one service has (`resolveService`): never a guess either.
- `sessions create` is never retried silently: its answer shows a secret
  once, so it sends no `Idempotency-Key`.
- No aliases, no hidden commands or flags, no "this moved" stubs
  (`TestRemovedCommandsAreUnknown`). A removed spelling is an unknown one.
- Every visible command has a one-line `Short` (no full stop), a `Long`
  when there is more to say, an `Example`, and lines under 80 columns.

## Tests

Command tests run the real tree in memory: `newHarness(t)` gives a fake
API (`h.api`, `httptest`), buffers for the streams, and `h.ok(...)` /
`h.fails(code, exit, ...)`. `h.terminal()` makes the streams act as a
terminal; `h.in` is stdin, `h.secret` what a hidden prompt reads.
`ownerHarness(t)` signs a person in (`h.key`; `h.authKey` holds a
machine's auth key) and serves the routes of both from fixtures;
`sessionHarness(t, vaults)` is a sign-in with no session here, against an
API that starts, extends and ends agent sessions and records each.
Use the `canary` value for anything secret, and assert it appears in the
request body and nowhere else (`h.mustNotContain`). For updates,
`h.releases()` gives the run a stand-in 3.5.0 binary and a fake release
server (`internal/update/updatetest`); `detached(t)` records the background
check instead of starting it.

A package whose tests may touch the home folder runs them in a throwaway
one: `testhome.Run` in its `TestMain`. A test that needs another home calls
`testhome.Set`, never `t.Setenv("HOME", ...)`: Windows reads other variables.
The same tests run on Windows in `windows-tests.yml`.

## Skills

`.agents/skills/` holds the vetted skills this repo follows (pinned in
`skills-lock.json`): `cli-for-agents`, `cobra-viper`, `go`, `go-release`
and the `golang-*` set. `skills/onecli/SKILL.md` is the skill for agents
that use the CLI, for a person who adds it by hand.

The skill an agent gets on its own is not in this repo: it is the page the
API serves at `GET /v2/skill`, with the files that page names
(`GET /v2/skill/{file}`: `run.md`, `placeholders.md`, `writes.md`,
`errors.md`, `connections.md`). `internal/skill` keeps it in each agent's
skills folder as `skills/onecli/`, and `onecli run` makes sure it is there
before the agent starts. There is one skill: `onecli run` installs no
`onecli-gateway` skill, and removes the one older versions left once the
`onecli` skill is there to replace it (`internal/cli/run_skill.go`).

`onecli run` still installs a `UserPromptSubmit` hook for Claude Code, the
one agent that runs it (`internal/cli/run_hook.go`). Under the gateway it
tells the agent to load the `onecli` skill. Keep it: in live runs of Claude
Code on a task where a local tool asked for its own Google sign-in, the agent
loaded the skill in 3 of 9 runs with the description alone and in 9 of 9
with the hook. Cursor reads Claude Code's hooks only from
`~/.claude/settings.json`, OpenCode runs plugins, and Codex shows hook
context in its transcript: a run takes out the hook older versions
registered for them, and the skill's description does the work there.
