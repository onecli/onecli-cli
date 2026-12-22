package cli

// Which vault a signed-in person's command uses.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onecli/onecli-cli/v3/internal/api"
	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
)

// namedVault is the vault the person named, nearest first: --vault,
// ONECLI_VAULT, the .onecli.json nearest the working folder, then the
// config default. "" when none names one. folder is where the
// .onecli.json is when that file named it: the person did not type that
// choice, a folder they stand in made it (a cloned repository, say), so
// the command says so.
func (f *Factory) namedVault(flag string) (ref, folder string, err error) {
	if flag != "" {
		return flag, "", nil
	}
	if v := f.Getenv(vaultEnvVar); v != "" {
		return v, "", nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("reading the working folder: %w", err)
	}
	if v, dir, err := projectVault(wd); v != "" || err != nil {
		return v, dir, err
	}
	return config.DefaultVault(), "", nil
}

// chooseVault is the vault a command uses with this client: the one the
// person named (see namedVault), else the only one the key reaches (see
// onlyVault). folder is namedVault's.
func (f *Factory) chooseVault(ctx context.Context, client *api.Client, flag string) (api.Vault, string, error) {
	ref, folder, err := f.namedVault(flag)
	if err != nil {
		return api.Vault{}, "", err
	}
	if ref != "" {
		v, err := resolveVault(ctx, client, ref)
		return v, folder, err
	}
	v, _, err := f.onlyVault(ctx, client)
	return v, "", err
}

// usingVault is the line a signed-in command says its vault with. folder
// is sessionSource.folder.
func usingVault(name, folder string) string {
	line := "Using vault " + output.Clean(name)
	if folder != "" {
		line += ", named by " + projectFileName + " in " + output.Clean(folder)
	}
	return line
}

// projectVault is the vault of the .onecli.json nearest dir, walking up to
// the root, and the folder that file is in, or "" with none.
func projectVault(dir string) (string, string, error) {
	for {
		path := filepath.Join(dir, projectFileName)
		data, err := os.ReadFile(path)
		if err == nil {
			var p struct {
				Vault string `json:"vault"`
			}
			if json.Unmarshal(data, &p) != nil {
				return "", "", validationErr(path + " is not valid JSON: it should be {\"vault\": \"<vault>\"}")
			}
			if p.Vault != "" {
				return p.Vault, dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", nil
		}
		dir = parent
	}
}

// onlyVault is the one vault the key can use. With several, a person at a
// terminal picks one (picked is true); anyone else gets a CONFLICT that
// lists them and says how to name one.
func (f *Factory) onlyVault(ctx context.Context, client *api.Client) (api.Vault, bool, error) {
	first, err := client.FirstVaults(ctx, 2)
	if err != nil {
		return api.Vault{}, false, ownerFail(err)
	}
	switch len(first) {
	case 0:
		return api.Vault{}, false, &cliError{code: exitcode.CodeNotFound, exit: exitcode.NotFound,
			msg: "this sign-in reaches no vault", action: "ask for access to a vault, then try again"}
	case 1:
		return first[0], false, nil
	}
	vaults, err := client.Vaults(ctx)
	if err != nil {
		return api.Vault{}, false, ownerFail(err)
	}
	if !f.canPrompt() {
		names := make([]string, 0, len(vaults))
		for _, v := range vaults {
			names = append(names, output.Clean(v.Name)+" ("+v.ID+")")
		}
		save := "'onecli vaults use <vault>' (add --here for this folder only)"
		if config.CredentialsDirNamed() {
			save = "'onecli vaults use <vault> --here' (for this folder only)"
		}
		return api.Vault{}, false, &cliError{code: exitcode.CodeConflict, exit: exitcode.Conflict,
			msg:    "this sign-in reaches several vaults: " + strings.Join(names, ", "),
			action: "name one: --vault <vault>, or ONECLI_VAULT=<vault>, or save it: " + save}
	}
	v, err := f.pickVault(vaults)
	return v, err == nil, err
}

// pickVault asks the person at the terminal which vault to use this run.
func (f *Factory) pickVault(vaults []api.Vault) (api.Vault, error) {
	var b strings.Builder
	b.WriteString("This sign-in reaches several vaults. Pick one for this run:\n")
	for i, v := range vaults {
		fmt.Fprintf(&b, "  %d) %s (%s)\n", i+1, output.Clean(v.Name), v.ID)
	}
	fmt.Fprintf(&b, "Vault [1-%d]: ", len(vaults))
	_, _ = fmt.Fprint(f.Streams.Err, b.String())
	line, err := f.Streams.ReadLine()
	if err != nil {
		return api.Vault{}, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(vaults) {
		return api.Vault{}, validationErr(fmt.Sprintf("pick a number from 1 to %d", len(vaults)))
	}
	v := vaults[n-1]
	f.Printer().Stderr("Tip: to use it here without asking, run: onecli vaults use " + vaultRef(v) + " --here")
	return v, nil
}

// vaultRef is how a saved setting names a vault: its slug, else its id.
func vaultRef(v api.Vault) string {
	if v.Slug != nil && *v.Slug != "" {
		return *v.Slug
	}
	return v.ID
}
