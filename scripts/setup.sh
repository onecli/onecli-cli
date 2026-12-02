#!/bin/sh
set -e

# OneCLI - set this machine up with OneCLI
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: curl -fsSL https://onecli.sh/setup | sh
#
# Installs the onecli command, signs you in through your browser (creating
# your free account there if you have none), then offers to start a coding
# agent it finds here with the setup prompt already in it. With no agent it
# knows, it copies the prompt for you to paste. No key is typed or copied.
#
# To run your own OneCLI server in Docker instead, see
# https://onecli.sh/install. This script does not touch one.
#
# Options go after `sh -s --`:
#   curl -fsSL https://onecli.sh/setup | sh -s -- --api-host https://onecli.example.com
#       Sign in to a OneCLI server of your own instead of onecli.sh.
#   curl -fsSL https://onecli.sh/setup | sh -s -- --no-open
#       Print the sign-in link without opening a browser (a server over SSH).
#   curl -fsSL https://onecli.sh/setup | sh -s -- --no-agent
#       Do not offer to start an agent: only print the prompt.

HOSTED_API="https://api.onecli.sh"
DEV_API="https://api-dev.onecli.sh"
QUICKSTART_URL="https://onecli.sh/docs/agent-quickstart.md"
CLI_INSTALL_URL="${ONECLI_CLI_INSTALL_URL:-https://onecli.sh/cli/install}"

say() { printf '  %s\n' "$*"; }
fail() {
  printf '\n  Error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage: curl -fsSL https://onecli.sh/setup | sh [-s -- OPTIONS]

  (no option)        Install onecli and sign in to OneCLI (onecli.sh)
  --api-host URL     Sign in to a OneCLI server of your own
  --no-open          Print the sign-in link, do not open a browser
  --no-agent         Do not offer to start an agent, only print the prompt
EOF
}

# The coding agents this script can start with a first prompt, as
# "command|name" lines, in the order they are offered. Each one stays an
# interactive session after the prompt. An agent that is not here (or an
# app, like the Cursor editor) gets the prompt on the clipboard instead.
KNOWN_AGENTS="claude|Claude Code
codex|Codex
opencode|opencode
cursor-agent|Cursor Agent
gemini|Gemini CLI"

# The known agents installed on this machine, as "command|name" lines.
found_agents() {
  printf '%s\n' "$KNOWN_AGENTS" | while IFS='|' read -r _cmd _name; do
    if command -v "$_cmd" >/dev/null 2>&1; then
      printf '%s|%s\n' "$_cmd" "$_name"
    fi
  done
}

# Start an agent with the prompt as its first message, on the person's
# terminal: this script's own input may be the pipe from curl.
start_agent() {
  case "$1" in
    opencode) exec "$1" --prompt "$2" </dev/tty ;;
    gemini) exec "$1" -i "$2" </dev/tty ;;
    *) exec "$1" "$2" </dev/tty ;;
  esac
}

# Put text on the clipboard. Fails when this machine has no way to.
copy_text() {
  if command -v pbcopy >/dev/null 2>&1; then
    printf '%s' "$1" | pbcopy
  elif [ -n "${WAYLAND_DISPLAY:-}" ] && command -v wl-copy >/dev/null 2>&1; then
    printf '%s' "$1" | wl-copy
  elif [ -n "${DISPLAY:-}" ] && command -v xclip >/dev/null 2>&1; then
    printf '%s' "$1" | xclip -selection clipboard
  else
    return 1
  fi
}

# Is there a person at a terminal to ask? Not when an agent or a pipeline
# runs this script.
can_ask() {
  [ -t 1 ] && (: </dev/tty) 2>/dev/null
}

# The newest onecli on this machine, as a path, or nothing. One from before
# 3.4 does not have the commands the quickstart uses, so it is replaced.
current_onecli() {
  _bin=$(command -v onecli 2>/dev/null) || return 0
  case "$("$_bin" --version 2>/dev/null | awk '{print $2}')" in
    "" | 0.* | 1.* | 2.* | 3.0.* | 3.1.* | 3.2.* | 3.3.*) ;;
    *) echo "$_bin" ;;
  esac
}

main() {
  API=""
  NO_OPEN=""
  NO_AGENT=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --dev) API="$DEV_API" ;;
      --api-host)
        [ $# -ge 2 ] || fail "--api-host needs an address, like https://onecli.example.com"
        API="$2"
        shift
        ;;
      --api-host=*) API="${1#--api-host=}" ;;
      --no-open) NO_OPEN=1 ;;
      --no-agent) NO_AGENT=1 ;;
      -h | --help)
        usage
        exit 0
        ;;
      *)
        usage >&2
        fail "unknown option: $1"
        ;;
    esac
    shift
  done

  API="${API%/}"
  # The address is printed back for an agent to use, so it is letters,
  # digits, dots, dashes and a port, and nothing a shell reads.
  case "$API" in
    "") ;;
    http://*[!A-Za-z0-9.:/-]* | https://*[!A-Za-z0-9.:/-]*) fail "--api-host is not an address this script accepts: $API" ;;
    http://?* | https://?*) ;;
    *) fail "--api-host must start with http:// or https://" ;;
  esac
  [ "$API" = "$HOSTED_API" ] && API=""

  echo ""
  say "OneCLI: your agents use your apps and keys, and never see a secret."
  echo ""

  # 1. The command.
  ONECLI=$(current_onecli)
  if [ -n "$ONECLI" ]; then
    say "1/3  $("$ONECLI" --version) is already installed."
  else
    say "1/3  Installing the onecli command..."
    curl -fsSL "$CLI_INSTALL_URL" | ONECLI_INSTALL_QUIET=1 sh >/dev/null ||
      fail "could not install onecli. Try: curl -fsSL $CLI_INSTALL_URL | sh"
    for _dir in /usr/local/bin "$HOME/.local/bin"; do
      if [ -x "$_dir/onecli" ]; then
        ONECLI="$_dir/onecli"
        break
      fi
    done
    [ -n "$ONECLI" ] || fail "onecli was installed but cannot be found. Open a new terminal and run: onecli login"
    say "     $("$ONECLI" --version) installed to $ONECLI"
  fi

  # 2. Which OneCLI. Only a server other than onecli.sh is written down.
  if [ -n "$API" ]; then
    "$ONECLI" config set api-host "$API" >/dev/null || fail "could not point onecli at $API"
    export ONECLI_API_HOST="$API"
  fi

  # 3. You. Signed in already: nothing to do, and no browser was opened.
  echo ""
  IN_BROWSER=""
  if "$ONECLI" whoami >/dev/null 2>&1; then
    say "2/3  You are already signed in."
  else
    [ -n "$NO_OPEN" ] || IN_BROWSER=1
    say "2/3  Signing you in. In your browser: sign in, or create your free"
    say "     account, check the code, then approve this machine."
    echo ""
    if [ -n "$NO_OPEN" ]; then
      "$ONECLI" login --no-open || fail "sign-in did not finish. Run it again with: onecli login"
    else
      "$ONECLI" login || fail "sign-in did not finish. Run it again with: onecli login"
    fi
  fi

  PROMPT="Use curl to read $QUICKSTART_URL, then follow it to set up OneCLI for me."
  [ -n "$API" ] && PROMPT="$PROMPT
My OneCLI API is at $API"

  # 4. The agent does the rest. Start one that is here, with the prompt in
  # it, or hand the prompt over.
  echo ""
  say "3/3  Your agent does the rest: it asks where your agents run and"
  say "     connects them."
  echo ""
  AGENT=""
  if [ -z "$NO_AGENT" ] && can_ask; then
    AGENTS=$(found_agents)
    COUNT=$(printf '%s' "$AGENTS" | grep -c . || true)
    if [ "$COUNT" -eq 1 ]; then
      printf '  Start %s now and let it finish the setup? [Y/n] ' "${AGENTS#*|}"
      read -r _answer </dev/tty || _answer=n
      case "$_answer" in
        "" | y | Y | yes | Yes | YES) AGENT="$AGENTS" ;;
      esac
      echo ""
    elif [ "$COUNT" -gt 1 ]; then
      say "Which agent should finish the setup?"
      echo ""
      printf '%s\n' "$AGENTS" | awk -F'|' '{ printf "    %d) %s\n", NR, $2 }'
      say "  $((COUNT + 1))) None of these, I will paste the prompt myself"
      echo ""
      printf '  Pick a number [1]: '
      read -r _answer </dev/tty || _answer=0
      [ -n "$_answer" ] || _answer=1
      case "$_answer" in
        *[!0-9]*) ;;
        *)
          if [ "$_answer" -ge 1 ] && [ "$_answer" -le "$COUNT" ]; then
            AGENT=$(printf '%s\n' "$AGENTS" | sed -n "${_answer}p")
          fi
          ;;
      esac
      echo ""
    fi
  fi

  if [ -n "$AGENT" ]; then
    # The agent runs onecli, so it must find the command just installed.
    case ":$PATH:" in
      *":${ONECLI%/onecli}:"*) ;;
      *) export PATH="${ONECLI%/onecli}:$PATH" ;;
    esac
    say "Starting ${AGENT#*|}..."
    echo ""
    start_agent "${AGENT%%|*}" "$PROMPT"
  fi

  # Only a person has a use for the clipboard.
  if can_ask && copy_text "$PROMPT" 2>/dev/null; then
    say "The prompt is copied. Paste it into your agent (Claude Code, Codex,"
    say "Cursor, any agent with a terminal):"
  else
    say "Paste this into your agent (Claude Code, Codex, Cursor, any agent"
    say "with a terminal):"
  fi
  echo ""
  printf '%s\n' "$PROMPT" | while IFS= read -r _line; do say "  $_line"; done
  if [ -n "$IN_BROWSER" ]; then
    echo ""
    say "Your browser tab follows along as the agent connects."
  fi
  case ":$PATH:" in
    *":${ONECLI%/onecli}:"*) ;;
    *)
      echo ""
      say "Open a new terminal first, so the onecli command is found."
      ;;
  esac
  echo ""
}

main "$@"
