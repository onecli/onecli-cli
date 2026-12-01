// Command onecli is the OneCLI command line: it connects AI agents to the
// apps and keys in a vault without handing them the secrets.
package main

import (
	"os"

	"github.com/onecli/onecli-cli/v3/internal/cli"
)

// version is set at build time: -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(cli.Main(version, os.Args[1:]))
}
