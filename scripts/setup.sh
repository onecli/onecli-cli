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
# It installs no server. To run your own OneCLI in Docker, see
# https://onecli.sh/install.
#
# Options go after `sh -s --`:
#   curl -fsSL https://onecli.sh/setup | sh -s -- --api-host https://onecli.example.com
#       Sign in to a OneCLI server of your own instead of onecli.sh.
#   curl -fsSL https://onecli.sh/setup | sh -s -- --no-open
#       Print the sign-in link without opening a browser (a server over SSH).

HOSTED_API="https://api.onecli.sh"
CLI_INSTALL_URL="https://onecli.sh/cli/install"
# The dashboard's prompt, word for word: the browser shows the same one.
PROMPT="Curl https://onecli.sh/docs/agent-quickstart.md and sign in as me."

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

Examples:
  curl -fsSL https://onecli.sh/setup | sh
  curl -fsSL https://onecli.sh/setup | sh -s -- --no-open
  curl -fsSL https://onecli.sh/setup | sh -s -- --api-host https://onecli.example.com
EOF
}

# find_onecli prints the first onecli of 3.4 or newer on the PATH or where
# the installer puts it, or nothing. One from before 3.4 does not have the
# commands the quickstart uses (nor --version), so it is passed over.
find_onecli() {
  for _bin in "$(command -v onecli)" /usr/local/bin/onecli "$HOME/.local/bin/onecli"; do
    [ -x "$_bin" ] || continue
    case "$("$_bin" --version 2>/dev/null | awk '{print $2}')" in
      "" | 0.* | 1.* | 2.* | 3.0.* | 3.1.* | 3.2.* | 3.3.*) ;;
      *)
        echo "$_bin"
        return
        ;;
    esac
  done
}

main() {
  API="$HOSTED_API"
  NO_OPEN=""
  while [ $# -gt 0 ]; do
    case "$1" in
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
  # digits, dots, dashes, a port and a path, and nothing a shell reads.
  case "$API" in
    http://*[!A-Za-z0-9.:/-]* | https://*[!A-Za-z0-9.:/-]*) fail "--api-host is not an address this script accepts: $API" ;;
    http://?* | https://?*) ;;
    *) fail "--api-host must start with http:// or https://" ;;
  esac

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
    [ -n "$ONECLI" ] ||
      fail "the onecli just installed does not run on this machine, or is older than 3.4. See https://github.com/onecli/onecli-cli#install"
    say "     $("$ONECLI" --version) installed to $ONECLI"
  fi

  # 2. You. The commands here use the chosen server, whatever the CLI was
  # pointed at before.
  export ONECLI_API_HOST="$API"
  echo ""
  ME=$("$ONECLI" whoami --fields email 2>/dev/null | sed -n 's/.*"email": *"\([^"]*\)".*/\1/p')
  if [ -n "$ME" ]; then
    say "2/3  You are signed in as $ME."
  else
    say "2/3  Signing you in. In your browser: sign in, or create your free"
    say "     account, check the code, then approve this machine."
    echo ""
    "$ONECLI" login ${NO_OPEN:+--no-open} || fail "sign-in did not finish. Run this setup again to retry."
  fi

  # Then the agent's onecli commands go to the same server. The config is
  # written only when it names another one, so a first hosted setup writes
  # none, and nothing changes if the sign-in above did not finish.
  SAVED=$(
    unset ONECLI_API_HOST
    "$ONECLI" config get api-host --json=false 2>/dev/null
  ) || SAVED=""
  if [ "${SAVED%/}" != "$API" ]; then
    "$ONECLI" config set api-host "$API" >/dev/null || fail "could not point onecli at $API"
  fi

  # 3. Your agent.
  echo ""
  say "3/3  Paste this into your agent (Claude Code, Codex, Cursor, or any"
  say "     agent with a terminal):"
  echo ""
  say "  $PROMPT"
  [ "$API" = "$HOSTED_API" ] || say "  My OneCLI API is at $API"
  echo ""
  say "It acts as you in OneCLI and connects your other agents to vaults."
  if [ "$(command -v onecli)" != "$ONECLI" ]; then
    echo ""
    say "Open a new terminal before you start your agent, so it finds onecli."
  fi
  echo ""
}

main "$@"
