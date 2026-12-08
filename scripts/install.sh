#!/bin/sh
set -e

# OneCLI CLI - give AI agents your apps and keys without handing them the secrets
# Source: https://github.com/onecli/onecli-cli
# License: Apache 2.0
#
# Usage: curl -fsSL https://onecli.sh/cli/install | sh
#        curl -fsSL https://onecli.sh/cli/install | ONECLI_VERSION=3.2.0 sh
#        curl -fsSL https://onecli.sh/cli/install | ONECLI_INSTALL_DIR=~/bin sh
#
# This script downloads the latest onecli binary (or the version named by
# ONECLI_VERSION) from GitHub Releases, checks it against the release's
# checksums, installs it to /usr/local/bin (or ~/.local/bin, or the folder
# named by ONECLI_INSTALL_DIR, which must exist), and verifies the install. onecli then keeps itself up to date (onecli update).

REPO="onecli/onecli-cli"
BINARY="onecli"

main() {
  # Detect OS
  OS=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$OS" in
    darwin) OS="darwin" ;;
    linux)  OS="linux" ;;
    mingw*|msys*|cygwin*)
      echo "Error: on Windows, install onecli from PowerShell:" >&2
      echo "  irm https://onecli.sh/cli/install.ps1 | iex" >&2
      exit 1
      ;;
    *)
      echo "Error: unsupported operating system: $OS" >&2
      exit 1
      ;;
  esac

  # Detect architecture
  ARCH=$(uname -m)
  case "$ARCH" in
    x86_64|amd64) ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *)
      echo "Error: unsupported architecture: $ARCH" >&2
      exit 1
      ;;
  esac

  echo "Detected: $OS/$ARCH"

  if [ -n "${ONECLI_VERSION:-}" ]; then
    # A pinned version: digits and dots only, as it goes into a URL.
    VERSION="${ONECLI_VERSION#v}"
    case "$VERSION" in
      *[!0-9.]*|""|.*|*.)
        echo "Error: ONECLI_VERSION must look like 3.2.0" >&2
        exit 1
        ;;
    esac
    LATEST="v$VERSION"
    echo "Version: $VERSION (from ONECLI_VERSION)"
  else
    # Fetch latest release info from server (avoids GitHub API rate limits)
    echo "Fetching latest release..."
    RELEASE_INFO=$(curl -fsSL "https://onecli.sh/cli/version?os=${OS}&arch=${ARCH}")
    LATEST=$(echo "$RELEASE_INFO" | sed -n '1p')

    if [ -z "$LATEST" ]; then
      echo "Error: could not determine latest release" >&2
      exit 1
    fi

    VERSION="${LATEST#v}"
    echo "Latest version: $VERSION"
  fi

  # Download archive from GitHub Releases
  ARCHIVE="${BINARY}_${VERSION}_${OS}_${ARCH}.tar.gz"
  DOWNLOAD_URL="https://github.com/$REPO/releases/download/$LATEST/$ARCHIVE"
  TMPDIR=$(mktemp -d)
  trap 'rm -rf "$TMPDIR"' EXIT

  echo "Downloading $ARCHIVE..."
  HTTP_CODE=$(curl -fsSL -w "%{http_code}" -o "$TMPDIR/$ARCHIVE" "$DOWNLOAD_URL" 2>/dev/null) || true

  if [ ! -f "$TMPDIR/$ARCHIVE" ] || [ "$HTTP_CODE" = "404" ]; then
    echo "Error: failed to download $ARCHIVE" >&2
    echo "Check available releases at https://github.com/$REPO/releases" >&2
    exit 1
  fi

  # Check the archive against the release's checksums.txt
  if ! curl -fsSL -o "$TMPDIR/checksums.txt" "https://github.com/$REPO/releases/download/$LATEST/checksums.txt"; then
    echo "Error: failed to download checksums.txt" >&2
    exit 1
  fi
  WANT=$(awk -v f="$ARCHIVE" '$2 == f { print $1 }' "$TMPDIR/checksums.txt")
  if command -v sha256sum >/dev/null 2>&1; then
    GOT=$(sha256sum "$TMPDIR/$ARCHIVE" | awk '{ print $1 }')
  elif command -v shasum >/dev/null 2>&1; then
    GOT=$(shasum -a 256 "$TMPDIR/$ARCHIVE" | awk '{ print $1 }')
  else
    echo "Error: sha256sum or shasum is needed to check the download" >&2
    exit 1
  fi
  if [ -z "$WANT" ] || [ "$GOT" != "$WANT" ]; then
    echo "Error: $ARCHIVE does not match its checksum, nothing was installed" >&2
    exit 1
  fi
  echo "Checksum verified"

  # Extract binary
  tar -xzf "$TMPDIR/$ARCHIVE" -C "$TMPDIR"

  # Install
  if [ -n "${ONECLI_INSTALL_DIR:-}" ]; then
    if [ ! -d "$ONECLI_INSTALL_DIR" ] || [ ! -w "$ONECLI_INSTALL_DIR" ]; then
      echo "Error: ONECLI_INSTALL_DIR is not a folder you can write to: $ONECLI_INSTALL_DIR" >&2
      exit 1
    fi
    INSTALL_DIR="$ONECLI_INSTALL_DIR"
  elif [ -w /usr/local/bin ]; then
    INSTALL_DIR="/usr/local/bin"
  elif [ -d "$HOME/.local/bin" ] || mkdir -p "$HOME/.local/bin" 2>/dev/null; then
    INSTALL_DIR="$HOME/.local/bin"
  else
    echo "Error: cannot find a writable install directory" >&2
    echo "Try: sudo sh -c 'curl -fsSL https://onecli.sh/cli/install | sh'" >&2
    exit 1
  fi

  cp "$TMPDIR/$BINARY" "$INSTALL_DIR/$BINARY"
  chmod +x "$INSTALL_DIR/$BINARY"

  echo ""
  echo "$BINARY $VERSION installed to $INSTALL_DIR/$BINARY"

  # Ensure install dir is in PATH
  PATH_ADDED=""
  SHELL_RC=""
  case ":$PATH:" in
    *":$INSTALL_DIR:"*) ;;
    *)
      PATH_ADDED="1"
      PATH_LINE="export PATH=\"$INSTALL_DIR:\$PATH\""
      case "${SHELL##*/}" in
        zsh)  SHELL_RC="$HOME/.zshrc" ;;
        bash)
          if [ -f "$HOME/.bash_profile" ]; then
            SHELL_RC="$HOME/.bash_profile"
          else
            SHELL_RC="$HOME/.bashrc"
          fi
          ;;
      esac
      if [ -n "$SHELL_RC" ]; then
        if ! grep -q "$INSTALL_DIR" "$SHELL_RC" 2>/dev/null; then
          echo "" >> "$SHELL_RC"
          echo "# OneCLI" >> "$SHELL_RC"
          echo "$PATH_LINE" >> "$SHELL_RC"
        fi
        echo "PATH configured in $SHELL_RC"
      else
        echo ""
        echo "Add $INSTALL_DIR to your PATH:"
        echo "  export PATH=\"$INSTALL_DIR:\$PATH\""
      fi
      export PATH="$INSTALL_DIR:$PATH"
      ;;
  esac

  # Verify installation
  echo ""
  "$INSTALL_DIR/$BINARY" version 2>/dev/null || echo "$BINARY installed successfully"

  # An onecli from before agent sessions has other commands than the ones
  # below: say so, and name no command it does not have.
  if ! "$INSTALL_DIR/$BINARY" help sessions >/dev/null 2>&1; then
    echo ""
    echo "$BINARY $VERSION is from before agent sessions, which the docs and the dashboard's prompt use."
    if [ -z "${ONECLI_VERSION:-}" ]; then
      echo "It is the newest release today. A newer one may still be publishing: run this again in a few minutes."
    fi
    echo "Run '$BINARY --help' for the commands this one has."
  else
  echo ""
  echo "Get started:"
  echo "  Easiest: paste the prompt from your OneCLI dashboard into your agent. It runs the rest."
  echo ""
  echo "  Or by hand, on the agent's machine:"
  echo "  onecli login                    # sign in once: it prints a link to approve in your browser"
  echo "  onecli vaults list              # your vaults and their ids"
  echo "  onecli connect --vault <id> --for 7d   # start an agent session here, for a week (unset: 1 hour)"
  echo "  onecli status                   # connected, and to which vault"
  echo "  onecli services                 # what the agent can use"
  fi

  # Remind user to reload shell if PATH was just added
  if [ -n "$PATH_ADDED" ] && [ -n "$SHELL_RC" ]; then
    echo ""
    echo "To start using $BINARY, run:"
    echo ""
    echo "  source $SHELL_RC"
    echo ""
    echo "Or open a new terminal."
  fi
}

main
