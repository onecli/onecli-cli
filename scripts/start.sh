#!/bin/sh
set -e

# OneCLI - set this machine up with OneCLI
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: curl -fsSL https://onecli.sh/start | sh
#
# Installs the onecli command, signs you in through your browser (creating
# your free account there if you have none), then offers to start a coding
# agent it finds here with the setup prompt already in it. With no agent it
# knows, it copies the prompt for you to paste. No key is typed or copied.
#
# It installs no server. To run your own OneCLI in Docker, see
# https://onecli.sh/install.
#
# Options go after `sh -s --`:
#   curl -fsSL https://onecli.sh/start | sh -s -- --api-host https://onecli.example.com
#       Sign in to a OneCLI server of your own instead of onecli.sh.
#   curl -fsSL https://onecli.sh/start | sh -s -- --no-open
#       Print the sign-in link without opening a browser (a server over SSH).
#   curl -fsSL https://onecli.sh/start | sh -s -- --no-agent
#       Do not offer to start an agent: only print the prompt.

HOSTED_API="https://api.onecli.sh"
CLI_INSTALL_URL="https://onecli.sh/cli/install"
# The dashboard's prompt, word for word: the browser shows the same one.
PROMPT="Use curl to read https://onecli.sh/docs/quickstart.md, then follow it to set up OneCLI for me."

# The coding agents this script can start with a first prompt, as
# "command|name" lines, in the order they are offered. Each one stays an
# interactive session after the prompt. An agent that is not here (or an
# app, like the Cursor editor) gets the prompt to paste instead.
KNOWN_AGENTS="claude|Claude Code
codex|Codex
opencode|opencode
cursor-agent|Cursor Agent
gemini|Gemini CLI"

say() { printf '  %s\n' "$*"; }
fail() {
  printf '\n  Error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Usage: curl -fsSL https://onecli.sh/start | sh [-s -- OPTIONS]

  (no option)        Install onecli and sign in to OneCLI (onecli.sh)
  --api-host URL     Sign in to a OneCLI server of your own
  --no-open          Print the sign-in link, do not open a browser
  --no-agent         Do not offer to start an agent, only print the prompt

Examples:
  curl -fsSL https://onecli.sh/start | sh
  curl -fsSL https://onecli.sh/start | sh -s -- --no-open --no-agent
  curl -fsSL https://onecli.sh/start | sh -s -- --api-host https://onecli.example.com
EOF
}

# find_onecli prints the first onecli on the PATH or where the installer
# puts it that has the commands the quickstart uses, or nothing. The test
# is `onecli help sessions`: it fails on an onecli with no sessions command.
# (`onecli sessions --help` does not: an onecli that does not know the
# command prints its own help and succeeds.)
find_onecli() {
  for _bin in "$(command -v onecli)" /usr/local/bin/onecli "$HOME/.local/bin/onecli"; do
    [ -x "$_bin" ] || continue
    if "$_bin" help sessions >/dev/null 2>&1; then
      echo "$_bin"
      return
    fi
  done
}

# Is there a person at a terminal to ask? Not when an agent or a pipeline
# runs this script.
can_ask() {
  [ -t 1 ] && (: </dev/tty) 2>/dev/null
}

# signed_in_email prints the email $ONECLI is signed in as, or nothing.
signed_in_email() {
  "$ONECLI" whoami --fields email 2>/dev/null | sed -n 's/.*"email": *"\([^"]*\)".*/\1/p'
}

# choose_agent sets AGENT to the "command|name" line of the known agent
# installed here that the person picks, or to nothing.
choose_agent() {
  AGENT=""
  _found=$(printf '%s\n' "$KNOWN_AGENTS" | while IFS='|' read -r _cmd _name; do
    if command -v "$_cmd" >/dev/null 2>&1; then
      printf '%s|%s\n' "$_cmd" "$_name"
    fi
  done)
  _count=$(printf '%s' "$_found" | grep -c . || true)
  if [ "$_count" -eq 1 ]; then
    printf '  Start %s now and let it finish the setup? [Y/n] ' "${_found#*|}"
    read -r _answer </dev/tty || _answer=n
    case "$_answer" in
      "" | y | Y | yes | Yes | YES) AGENT="$_found" ;;
    esac
    echo ""
  elif [ "$_count" -gt 1 ]; then
    say "Which agent should finish the setup?"
    echo ""
    printf '%s\n' "$_found" | awk -F'|' '{ printf "    %d) %s\n", NR, $2 }'
    say "  $((_count + 1))) None of these, I will paste the prompt myself"
    echo ""
    printf '  Pick a number [1]: '
    read -r _answer </dev/tty || _answer=0
    case "${_answer:=1}" in
      *[!0-9]*) ;;
      *)
        if [ "$_answer" -ge 1 ] && [ "$_answer" -le "$_count" ]; then
          AGENT=$(printf '%s\n' "$_found" | sed -n "${_answer}p")
        fi
        ;;
    esac
    echo ""
  fi
}

# Start an agent with the prompt as its first message, reading from the
# person's terminal. This script's own input may be the pipe from curl, so
# the agent is given the terminal by its real name (like /dev/ttys003):
# Claude Code cannot watch /dev/tty itself on macOS and stops with
# "EINVAL: invalid argument, kqueue". Returns only when it cannot start.
start_agent() {
  if [ ! -t 0 ]; then
    # Ask about the screen (3 is a copy of it): inside $( ) output is a pipe.
    exec 3<&1
    _term=$(tty <&3 2>/dev/null) || _term=""
    exec 3<&-
    case "$_term" in
      /dev/*) exec <"$_term" ;;
      *) return 1 ;;
    esac
  fi
  case "$1" in
    opencode) exec "$1" --prompt "$2" ;;
    gemini) exec "$1" -i "$2" ;;
    *) exec "$1" "$2" ;;
  esac
}

# Put text on the clipboard of the person at this machine. Fails when it
# cannot: over SSH, pbcopy would fill the clipboard of the Mac signed in to.
copy_text() {
  if [ -z "${SSH_CONNECTION:-}" ] && command -v pbcopy >/dev/null 2>&1; then
    printf '%s' "$1" | pbcopy
  elif [ -n "${WAYLAND_DISPLAY:-}" ] && command -v wl-copy >/dev/null 2>&1; then
    printf '%s' "$1" | wl-copy
  elif [ -n "${DISPLAY:-}" ] && command -v xclip >/dev/null 2>&1; then
    printf '%s' "$1" | xclip -selection clipboard
  else
    return 1
  fi
}

# The banner: >> onecli with the robot and a gold key, as on onecli.sh. Colour
# and block characters are for a person at a terminal; anything else (a pipe,
# a log, NO_COLOR, a dumb terminal) gets the name in plain text.
banner() {
  if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != "dumb" ]; then
    printf '\n'
    printf '                                              \033[0m\033[38;2;244;251;247m▄█▄\033[0m      \033[0m\033[38;2;255;244;194m▄\033[0m\033[38;2;255;215;94m▄▄\033[0m \033[0m\n'
    printf '                                    \033[0m\033[38;2;147;227;180m▄\033[0m  \033[0m\033[38;2;147;227;180m▄\033[0m     \033[0m\033[38;2;244;251;247m█\033[0m\033[38;2;244;251;247m\033[48;2;4;38;26m▀\033[0m\033[38;2;244;251;247m█\033[0m\033[38;2;244;251;247m\033[48;2;4;38;26m▀\033[0m\033[38;2;244;251;247m█\033[0m     \033[0m\033[38;2;255;215;94m█▄█\033[0m \033[0m\n'
    printf '  \033[0m\033[38;2;63;220;126m▄\033[0m   \033[0m\033[38;2;63;220;126m▄\033[0m      \033[0m\033[38;2;147;227;180m▄▄▄\033[0m  \033[0m\033[38;2;147;227;180m▄▄▄▄\033[0m   \033[0m\033[38;2;147;227;180m▄▄▄\033[0m   \033[0m\033[38;2;147;227;180m▄▄▄▄\033[0m \033[0m\033[38;2;147;227;180m█\033[0m  \033[0m\033[38;2;147;227;180m▄\033[0m     \033[0m\033[38;2;244;251;247m▀\033[0m\033[38;2;244;251;247m\033[48;2;207;230;217m▀▀▀\033[0m\033[38;2;244;251;247m▀\033[0m      \033[0m\033[38;2;255;215;94m█▄\033[0m \033[0m\n'
    printf '   \033[0m\033[38;2;63;220;126m▀▄\033[0m  \033[0m\033[38;2;63;220;126m▀▄\033[0m   \033[0m\033[38;2;147;227;180m█\033[0m   \033[0m\033[38;2;147;227;180m█\033[0m \033[0m\033[38;2;147;227;180m█\033[0m   \033[0m\033[38;2;147;227;180m█\033[0m \033[0m\033[38;2;147;227;180m█▄▄▄█\033[0m \033[0m\033[38;2;147;227;180m█\033[0m     \033[0m\033[38;2;147;227;180m█\033[0m  \033[0m\033[38;2;147;227;180m█\033[0m    \033[0m\033[38;2;244;251;247m▄▀███▀▄\033[0m     \033[0m\033[38;2;255;215;94m█▄\033[0m \033[0m\n'
    printf '  \033[0m\033[38;2;63;220;126m▄▀\033[0m  \033[0m\033[38;2;63;220;126m▄▀\033[0m    \033[0m\033[38;2;147;227;180m▀▄▄▄▀\033[0m \033[0m\033[38;2;147;227;180m█\033[0m   \033[0m\033[38;2;147;227;180m█\033[0m \033[0m\033[38;2;147;227;180m▀▄▄▄▄\033[0m \033[0m\033[38;2;147;227;180m▀▄▄▄▄\033[0m \033[0m\033[38;2;147;227;180m▀▄\033[0m \033[0m\033[38;2;147;227;180m█\033[0m      \033[0m\033[38;2;244;251;247m█\033[0m \033[0m\033[38;2;244;251;247m█\033[0m       \033[0m\033[38;2;255;215;94m▀\033[0m  \033[0m\n'
  else
    printf '\n  >> onecli\n'
  fi
}

main() {
  API="$HOSTED_API"
  NO_OPEN=""
  NO_AGENT=""
  while [ $# -gt 0 ]; do
    case "$1" in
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
  # digits, dots, dashes, a port and a path, and nothing a shell reads.
  case "$API" in
    http://*[!A-Za-z0-9.:/-]* | https://*[!A-Za-z0-9.:/-]*) fail "--api-host is not an address this script accepts: $API" ;;
    http://?* | https://?*) ;;
    *) fail "--api-host must start with http:// or https://" ;;
  esac

  banner
  echo ""
  say "OneCLI: your agents use your apps and keys, and never see a secret."
  echo ""

  # 1. The command.
  ONECLI=$(find_onecli)
  if [ -n "$ONECLI" ]; then
    say "1/3  $("$ONECLI" --version) is already installed."
  else
    say "1/3  Installing the onecli command..."
    # Downloaded before it runs: piped into sh, a failed download would run
    # as an empty script, and succeed.
    INSTALLER=$(curl -fsSL "$CLI_INSTALL_URL") ||
      fail "could not download onecli. Check your connection, then run this again."
    sh -c "$INSTALLER" >/dev/null ||
      fail "could not install onecli. Try: curl -fsSL $CLI_INSTALL_URL | sh"
    ONECLI=$(find_onecli)
    if [ -z "$ONECLI" ]; then
      # It runs, and it has no sessions command: the installer took the
      # newest release, and the one this setup needs is not out yet.
      for _bin in /usr/local/bin/onecli "$HOME/.local/bin/onecli"; do
        _found=$("$_bin" --version 2>/dev/null) || continue
        fail "the newest release is $_found, and this setup needs a newer one that is still being published. Run this again in a few minutes."
      done
      fail "the onecli just installed does not run on this machine. See https://github.com/onecli/onecli-cli#install"
    fi
    say "     $("$ONECLI" --version) installed to $ONECLI"
  fi

  # 2. You. The commands here use the chosen server, whatever the CLI was
  # pointed at before.
  export ONECLI_API_HOST="$API"
  echo ""
  ME=$(signed_in_email)
  if [ -n "$ME" ]; then
    say "2/3  You are signed in as $ME."
  else
    say "2/3  Signing you in. In your browser: sign in, or create your free"
    say "     account, check the code, then approve this machine."
    echo ""
    "$ONECLI" login ${NO_OPEN:+--no-open} || fail "sign-in did not finish. Run this setup again to retry."
    ME=$(signed_in_email)
  fi

  # Then the agent's onecli commands go to the same server, through the
  # config. It is written only when it names another one, so a first hosted
  # setup writes none, and nothing changes if the sign-in above did not
  # finish.
  unset ONECLI_API_HOST
  SAVED=$("$ONECLI" config get api-host --json=false 2>/dev/null) || SAVED=""
  if [ "${SAVED%/}" != "$API" ]; then
    "$ONECLI" config set api-host "$API" >/dev/null || fail "could not point onecli at $API"
  fi

  # 3. Your agent, which runs this onecli: another one on the PATH, or none,
  # would not do. A new terminal finds it once the installer's PATH line
  # is read; an agent started here finds it now.
  NEW_TERMINAL=""
  if [ "$(command -v onecli)" != "$ONECLI" ]; then
    NEW_TERMINAL=1
    PATH="${ONECLI%/*}:$PATH"
  fi
  [ "$API" = "$HOSTED_API" ] || PROMPT="$PROMPT
My OneCLI API is at $API"
  # The agent is told which account this terminal holds. It may know its
  # person by another email, and then takes the sign-in for someone else's:
  # it signs in again, or stops. Only a plain email is passed on.
  case "$ME" in
    "" | *[!A-Za-z0-9@._+-]*) ;;
    *@*) PROMPT="$PROMPT
This terminal is already signed in to OneCLI as me: $ME" ;;
  esac
  echo ""
  say "3/3  Your agent does the rest: it acts as you in OneCLI and starts"
  say "     agent sessions for your other agents."
  echo ""
  AGENT=""
  if [ -z "$NO_AGENT" ] && can_ask; then
    choose_agent
  fi
  if [ -n "$AGENT" ]; then
    say "Starting ${AGENT#*|}..."
    echo ""
    start_agent "${AGENT%%|*}" "$PROMPT" || say "Could not start it here."
    echo ""
  fi

  # Only a person has a use for the clipboard.
  if can_ask && copy_text "$PROMPT" 2>/dev/null; then
    say "The prompt is copied. Paste it into your agent (Claude Code, Codex,"
    say "Cursor, or any agent with a terminal):"
  else
    say "Paste this into your agent (Claude Code, Codex, Cursor, or any agent"
    say "with a terminal):"
  fi
  echo ""
  printf '%s\n' "$PROMPT" | while IFS= read -r _line; do say "  $_line"; done
  if [ -n "$NEW_TERMINAL" ]; then
    echo ""
    say "Open a new terminal before you start your agent, so it finds onecli."
  fi
  echo ""
}

main "$@"
