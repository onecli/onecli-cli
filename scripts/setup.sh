#!/bin/sh
set -e

# OneCLI - set this machine up with OneCLI
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: curl -fsSL https://onecli.sh/setup | sh
#
# Installs the onecli command, signs you in through your browser (creating
# your free account there if you have none) and ends with the one line to
# paste into your agent. No key is typed or copied.
#
# To run your own OneCLI server in Docker instead, see
# https://onecli.sh/install. This script does not touch one.
#
# Options go after `sh -s --`:
#   curl -fsSL https://onecli.sh/setup | sh -s -- --api-host https://onecli.example.com
#       Sign in to a OneCLI server of your own instead of onecli.sh.
#   curl -fsSL https://onecli.sh/setup | sh -s -- --no-open
#       Print the sign-in link without opening a browser (a server over SSH).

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
EOF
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

  echo ""
  if [ -n "$IN_BROWSER" ]; then
    # A new account's browser tab carries on to the same step, with a copy
    # button and a checklist that follows the agent as it connects.
    say "3/3  Now connect your agent. Continue in your browser, or paste this"
    say "     into your agent (Claude Code, Codex, Cursor, any agent with a"
    say "     terminal):"
  else
    say "3/3  Now connect your agent. Paste this into it (Claude Code, Codex,"
    say "     Cursor, any agent with a terminal):"
  fi
  echo ""
  say "  Use curl to read $QUICKSTART_URL, then follow it to set up OneCLI for me."
  [ -n "$API" ] && say "  My OneCLI API is at $API"
  echo ""
  say "It asks where your agent runs and connects it there."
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
