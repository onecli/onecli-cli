package cli

import (
	"runtime"

	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// versionResult is what `onecli version` prints. It is local: no network.
type versionResult struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
}

func newVersionCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Show the version",
		Example: `  onecli version`,
		Args:    exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return f.Printer().Print(versionResult{Version: f.Version, OS: f.GOOS, Arch: runtime.GOARCH},
				output.Message(func(v versionResult, _ output.Style) string {
					return "onecli " + v.Version + " (" + v.OS + "/" + v.Arch + ")\n"
				}))
		},
	}
}
