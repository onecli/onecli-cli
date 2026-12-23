package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/onecli/onecli-cli/v3/internal/sessionenv"
	"github.com/spf13/cobra"
)

// vaultUseResult is what `onecli vaults use` prints.
type vaultUseResult struct {
	Status string `json:"status"`
	// Vault is the saved reference: the vault's slug, else its id. Empty
	// once unset.
	Vault   string `json:"vault"`
	VaultID string `json:"vault_id,omitempty"`
	Name    string `json:"name,omitempty"`
	File    string `json:"file"`
}

var vaultUseView = output.Message(func(r vaultUseResult, st output.Style) string {
	if r.Vault == "" {
		return st.Success("No default vault saved in "+r.File) + "\n"
	}
	return st.Success("Your sign-in uses vault "+quote(r.Name)+" by default ("+r.File+")") + "\n"
})

func newVaultsUseCmd(f *Factory) *cobra.Command {
	var here, unset, dryRun bool
	cmd := &cobra.Command{
		Use:   "use [<vault>] [--here] [--unset]",
		Short: "Pick the vault your sign-in uses by default",
		Long: `Save the vault your sign-in uses when a command names none (exec, run,
status, services, check). It goes in your config file, or with --here in
.onecli.json in this folder, for this project only: commit it so the
people on the project use the same vault.

A command takes the first it finds: --vault, ONECLI_VAULT, the nearest
.onecli.json, then this default. With none and one vault you can use, it
uses that one.

--unset removes the saved vault.

With ONECLI_CREDENTIALS_DIR set, only --here works: the default is that of
your own sign-in, and an app's own neither uses nor changes it.
` + vaultArgHelp,
		Example: `  onecli vaults use Production
  onecli vaults use team-keys --here
  onecli vaults use --unset`,
		Args: optionalArg("<vault>"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if unset != (len(args) == 0) {
				return usageErr(cmd, "give a <vault>, or --unset with none")
			}
			path, err := vaultUsePath(here)
			if err != nil {
				return err
			}
			if unset {
				if dryRun {
					return f.Printer().DryRun("Would remove the saved vault", map[string]any{"file": path})
				}
				if err := unsetVault(path, here); err != nil {
					return err
				}
				return f.Printer().Print(vaultUseResult{Status: "ok", File: path}, vaultUseView)
			}
			client, err := f.readerClient()
			if err != nil {
				return err
			}
			v, err := resolveVault(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			res := vaultUseResult{Status: "ok", Vault: vaultRef(v), VaultID: v.ID, Name: v.Name, File: path}
			if dryRun {
				return f.Printer().DryRun("Would save the vault your sign-in uses", res)
			}
			if err := saveVault(path, here, res.Vault); err != nil {
				return err
			}
			return f.Printer().Print(res, vaultUseView)
		},
	}
	cmd.Flags().BoolVar(&here, "here", false, "Save it in .onecli.json in this folder, for this project")
	cmd.Flags().BoolVar(&unset, "unset", false, "Remove the saved vault")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be saved, without saving it")
	return cmd
}

// vaultUsePath is the file the default vault is saved in.
func vaultUsePath(here bool) (string, error) {
	if !here {
		if err := checkOwnDefaultVault(); err != nil {
			return "", err
		}
		return config.ConfigFilePath()
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("reading the working folder: %w", err)
	}
	return filepath.Join(wd, projectFileName), nil
}

// checkOwnDefaultVault refuses to change the default vault for a sign-in
// kept in the folder ONECLI_CREDENTIALS_DIR names: the default is saved
// for the person's own sign-in, and is not used with this one.
func checkOwnDefaultVault() error {
	if !config.CredentialsDirNamed() {
		return nil
	}
	return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
		msg: "the default vault is saved for your own sign-in, and is not used with " + config.CredentialsDirVar + " set",
		action: "name the vault with --vault or " + vaultEnvVar + ", or save it for this project: 'onecli vaults use <vault> --here'. " +
			"To change your own default, unset " + config.CredentialsDirVar}
}

// saveVault saves ref as the default vault.
func saveVault(path string, here bool, ref string) error {
	if !here {
		return configFail(config.SetConfigValue("vault", ref), "vault")
	}
	p, err := readProjectFile(path)
	if err != nil {
		return err
	}
	p["vault"] = ref
	return writeProjectFile(path, p)
}

// unsetVault removes the saved default vault. None saved is not an error.
func unsetVault(path string, here bool) error {
	if !here {
		return config.UnsetConfigValue("vault")
	}
	p, err := readProjectFile(path)
	if err != nil {
		return err
	}
	if _, ok := p["vault"]; !ok {
		return nil
	}
	delete(p, "vault")
	if len(p) == 0 {
		return os.Remove(path)
	}
	return writeProjectFile(path, p)
}

// readProjectFile reads .onecli.json, keeping keys this CLI does not know.
// A missing file is empty.
func readProjectFile(path string) (map[string]any, error) {
	p := map[string]any{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &p) != nil {
		return nil, validationErr(path + " is not valid JSON; it was left as it is")
	}
	return p, nil
}

// writeProjectFile writes .onecli.json, mode 0644: it is meant to be
// committed with the project, and holds no secret.
func writeProjectFile(path string, p map[string]any) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return sessionenv.WriteFileFresh(path, append(data, '\n'), 0o644)
}
