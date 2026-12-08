package cli

import "github.com/spf13/cobra"

// The flags several commands share, added the same way everywhere.

// addYesFlag adds --yes to a command that cannot be undone.
func addYesFlag(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVarP(yes, "yes", "y", false, "Do not ask for confirmation (needed when no one can be asked)")
}

// addDryRunFlag adds --dry-run to a command that changes something.
func addDryRunFlag(cmd *cobra.Command, dryRun *bool) {
	cmd.Flags().BoolVar(dryRun, "dry-run", false, "Show the request that would be sent, without sending it")
}

// refuseEmpty fails when one of the named flags was given an empty value
// (for a list: no value at all).
func refuseEmpty(cmd *cobra.Command, names ...string) error {
	for _, name := range names {
		if fl := cmd.Flags().Lookup(name); fl != nil && fl.Changed && (fl.Value.String() == "" || fl.Value.String() == "[]") {
			return validationErr("--" + name + " must not be empty")
		}
	}
	return nil
}
