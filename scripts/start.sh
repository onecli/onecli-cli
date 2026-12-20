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
# An agent with no person at hand runs it too. With no terminal attached, or
# with --signup, it signs this machine up by itself (onecli signup): an
# account a person claims later with a link. It asks nothing and never
# waits for anyone. With ONECLI_AGENT_TOKEN set, it connects with that token.
# Where a run with no terminal cannot sign up (a OneCLI that takes no agent
# sign-ups, an onecli from before the command), it prints the sign-in link
# for a person, as it did before sign-ups.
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
#   curl -fsSL https://onecli.sh/start | sh -s -- --signup --services github,linear
#       An agent alone: sign up with no person, and say what it needs. The
#       answer of onecli signup is all of standard output, as JSON.
#   curl -fsSL https://onecli.sh/start | sh -s -- --login
#       Sign in through a browser, also with no terminal attached.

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

  (no option)        Install onecli and sign in to OneCLI (onecli.sh).
                     With no terminal attached: sign up with no person,
                     or print the sign-in link where that cannot be done
  --api-host URL     Sign in to a OneCLI server of your own
  --no-open          Print the sign-in link, do not open a browser
  --no-agent         Do not offer to start an agent, only print the prompt
  --login            Sign in through a browser, whoever runs this
  --signup           Sign up with no person (an agent alone). Prints the
                     answer of onecli signup as JSON, and nothing else,
                     on standard output
  --computer WHOSE   With a sign-up: agent (the agent's own computer, a
                     machine on one vault; the default) or person (your
                     person's computer, one of their devices)
  --services A,B     With a sign-up: the apps or hosts the agent needs
  --email ADDRESS    With a sign-up: only this address can claim
  --use-only         With a sign-up as a person's computer: it never manages
  --name NAME        With a sign-up: this machine's name on the claim page

Examples:
  curl -fsSL https://onecli.sh/start | sh
  curl -fsSL https://onecli.sh/start | sh -s -- --no-open --no-agent
  curl -fsSL https://onecli.sh/start | sh -s -- --signup --services github,linear
  curl -fsSL https://onecli.sh/start | sh -s -- --api-host https://onecli.example.com
EOF
}

# has_command says whether the onecli at $1 has the command $2. The test is
# `onecli help <command>`: it fails on an onecli with no such command.
# (`onecli <command> --help` does not: an onecli that does not know the
# command prints its own help and succeeds.)
has_command() {
  "$1" help "$2" >/dev/null 2>&1
}

# find_onecli prints the first onecli on the PATH or where the installer
# puts it that has the commands this setup uses, or nothing: sessions, which
# the quickstart uses, and with --signup the newer signup as well.
find_onecli() {
  for _bin in "$(command -v onecli)" /usr/local/bin/onecli "$HOME/.local/bin/onecli"; do
    [ -x "$_bin" ] || continue
    has_command "$_bin" sessions || continue
    [ "$WAY" != signup ] || has_command "$_bin" signup || continue
    echo "$_bin"
    return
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

# option_value prints the value of an option, or fails when it has none.
# An empty value is none: onecli signup refuses one, and dropping it here
# would make an account the caller did not ask for.
option_value() {
  [ -n "${2:-}" ] || fail "$1 needs a value"
  printf '%s' "$2"
}

main() {
  API="$HOSTED_API"
  API_GIVEN=""
  NO_OPEN=""
  NO_AGENT=""
  # WAY is login or signup when an option forces one.
  WAY=""
  SERVICES=""
  EMAIL=""
  USE_ONLY=""
  NAME=""
  COMPUTER=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --api-host)
        [ $# -ge 2 ] || fail "--api-host needs an address, like https://onecli.example.com"
        API="$2"
        API_GIVEN=1
        shift
        ;;
      --api-host=*)
        API="${1#--api-host=}"
        API_GIVEN=1
        ;;
      --no-open) NO_OPEN=1 ;;
      --no-agent) NO_AGENT=1 ;;
      --login) WAY=login ;;
      --signup) WAY=signup ;;
      --services)
        SERVICES=$(option_value "$@") || exit 1
        shift
        ;;
      --services=*) SERVICES=$(option_value --services "${1#--services=}") || exit 1 ;;
      --email)
        EMAIL=$(option_value "$@") || exit 1
        shift
        ;;
      --email=*) EMAIL=$(option_value --email "${1#--email=}") || exit 1 ;;
      --use-only) USE_ONLY=1 ;;
      --computer)
        COMPUTER=$(option_value "$@") || exit 1
        shift
        ;;
      --computer=*) COMPUTER=$(option_value --computer "${1#--computer=}") || exit 1 ;;
      --name)
        NAME=$(option_value "$@") || exit 1
        shift
        ;;
      --name=*) NAME=$(option_value --name "${1#--name=}") || exit 1 ;;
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

  # With no option that forces a way: a token to connect with comes first,
  # then a person at a terminal signs in, and anyone else signs up alone.
  if [ -z "$WAY" ]; then
    if [ -n "${ONECLI_AGENT_TOKEN:-}" ]; then
      WAY=token
    elif can_ask; then
      WAY=login
    else
      WAY=unattended
    fi
  fi
  # --signup is run by a program that reads the answer: standard output is
  # kept for the JSON of onecli signup (3), and the rest goes to stderr.
  exec 3>&1
  if [ "$WAY" = signup ]; then
    exec 1>&2
  fi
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
      # It runs, and it lacks a command this setup uses: the installer took
      # the newest release, and the one this setup needs is not out yet.
      for _bin in /usr/local/bin/onecli "$HOME/.local/bin/onecli"; do
        _found=$("$_bin" --version 2>/dev/null) || continue
        fail "the newest release is $_found, and this setup needs a newer one that is still being published. Run this again in a few minutes."
      done
      fail "the onecli just installed does not run on this machine. See https://github.com/onecli/onecli-cli#install"
    fi
    say "     $("$ONECLI" --version) installed to $ONECLI"
  fi

  # What this prints names the command as a new shell finds it: by its
  # full path when its folder is not on the PATH.
  CMD=onecli
  [ "$(command -v onecli)" = "$ONECLI" ] || CMD="$ONECLI"

  # A token that was handed over: connect with it, at the API the
  # environment names unless --api-host names another. Nothing else to do.
  if [ "$WAY" = token ]; then
    [ -z "$API_GIVEN" ] || export ONECLI_API_HOST="$API"
    echo ""
    say "2/3  Connecting with the agent session token in ONECLI_AGENT_TOKEN."
    echo ""
    "$ONECLI" connect --from-env >&3 || fail "could not connect with the token in ONECLI_AGENT_TOKEN."
    echo ""
    say "3/3  Connected. Run a command through OneCLI with:"
    say "       $CMD exec -- <command>"
    echo ""
    return
  fi

  # 2. You. The commands here use the chosen server, whatever the CLI was
  # pointed at before.
  export ONECLI_API_HOST="$API"
  echo ""
  ME=""
  [ "$WAY" = signup ] || ME=$(signed_in_email)
  # With no terminal, an onecli from before the signup command signs in
  # through a browser, as this setup did before sign-ups.
  if [ "$WAY" = unattended ] && ! has_command "$ONECLI" signup; then
    WAY=login
  fi
  # The number before the sign-in step, blank when a sign-up was tried first.
  STEP="2/3"
  if [ -z "$ME" ] && [ "$WAY" != login ]; then
    # Nobody is here to sign in. onecli signup asks nothing and waits for
    # nobody. On a machine that signed up before it shows that account.
    # --json: the answer is for a program, at a terminal too.
    say "2/3  Signing this machine up. Nobody is asked: a person claims the"
    say "     account later, with the link in the answer."
    echo ""
    SIGNUP=0
    # The computer is the agent's own unless said: --use-only is for a
    # person's computer only.
    [ -n "$COMPUTER" ] || { [ -n "$USE_ONLY" ] && COMPUTER=person; } || COMPUTER=agent
    "$ONECLI" signup --json --computer "$COMPUTER" ${SERVICES:+--services "$SERVICES"} ${EMAIL:+--email "$EMAIL"} \
      ${USE_ONLY:+--use-only} ${NAME:+--name "$NAME"} >&3 || SIGNUP=$?
    case "$WAY:$SIGNUP" in
      *:0) WAY=signup ;;
      unattended:3)
        # onecli signup exits 3 at a OneCLI that takes no agent sign-ups,
        # and has made nothing. Nobody asked for a sign-up by name, so the
        # setup goes on as it did before sign-ups.
        echo ""
        say "     This OneCLI takes no agent sign-ups, and no account was made."
        WAY=login
        STEP="   "
        ;;
      *) fail "the sign-up did not finish. With your person here, run: $CMD login" ;;
    esac
  fi
  if [ -n "$ME" ]; then
    say "2/3  You are signed in as $ME."
  elif [ "$WAY" = login ]; then
    say "$STEP  Signing you in. In your browser: sign in, or create your free"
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

  if [ "$WAY" = signup ]; then
    echo ""
    say "3/3  Your person does the rest. With a claim link in the answer, send"
    say "     them its message_for_person: the link is for them. Until they"
    say "     claim, run one command at a time:"
    say "       $CMD exec -- <command>"
    say "     For news: $CMD wait, or $CMD status."
    echo ""
    return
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
