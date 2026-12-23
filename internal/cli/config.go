package cli

import (
	"errors"

	"github.com/onecli/onecli-cli/v3/internal/config"
	"github.com/onecli/onecli-cli/v3/internal/exitcode"
	"github.com/onecli/onecli-cli/v3/internal/output"
	"github.com/spf13/cobra"
)

// configKeys are the keys a person sets.
var configKeys = []string{"api-host", "browser", "skill", "update", "vault"}

const configKeysHelp = `Keys:
  api-host   The OneCLI API (default https://api.onecli.sh;
             ONECLI_API_HOST wins)
  browser    auto (default): 'onecli exec' opens the page where your
             person answers a call the gateway holds; off: it prints
             the link only (ONECLI_BROWSER wins)
  skill      auto (default): keep the OneCLI skill in the skills folder
             of each coding agent found here; off (ONECLI_SKILL wins)
  update     auto (default): install a release once it is a day old;
             notify: say when one is out; off (ONECLI_UPDATE wins)
  vault      The vault your sign-in uses when none is named, as
             'onecli vaults use' sets it (ONECLI_VAULT and a
             project's .onecli.json win)`

type configValue struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type configSet struct {
	Status string `json:"status"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

func newConfigCmd(f *Factory) *cobra.Command {
	cmd := newGroupCmd("config", "Read and change settings")
	cmd.Long = "Read and change the settings in ~/.onecli/config.json.\n\n" + configKeysHelp
	cmd.Example = `  onecli config get api-host
  onecli config set api-host https://onecli.example.com

  # Stop keeping the OneCLI skill in coding agents' skills folders
  onecli config set skill off`
	cmd.AddCommand(newConfigGetCmd(f), newConfigSetCmd(f))
	return cmd
}

// configFail explains a key or a value config does not take. The key is
// repeated only when it is a plain word: a key typed in the wrong place
// may be a secret.
func configFail(err error, key string) error {
	switch {
	case errors.Is(err, config.ErrUnknownConfigKey):
		return &cliError{code: exitcode.CodeValidation, exit: exitcode.Error,
			msg: "unknown config key " + shownWord(key), action: "see 'onecli config --help' for the keys"}
	case errors.Is(err, config.ErrInvalidConfigValue):
		return validationErr(err.Error())
	}
	return err
}

func newConfigGetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:       "get <key>",
		Short:     "Show a setting",
		Long:      "Show the value a setting has now, from the environment or the config file.\n\n" + configKeysHelp,
		Example:   `  onecli config get api-host`,
		Args:      exactArgs("<key>"),
		ValidArgs: configKeys,
		RunE: func(_ *cobra.Command, args []string) error {
			v, err := config.GetConfigValue(args[0])
			if err != nil {
				return configFail(err, args[0])
			}
			return f.Printer().Print(configValue{Key: args[0], Value: v}, output.Message(func(c configValue, _ output.Style) string {
				return c.Value + "\n"
			}))
		},
	}
}

func newConfigSetCmd(f *Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Change a setting",
		Long:  "Change a setting in the config file.\n\n" + configKeysHelp,
		Example: `  onecli config set api-host https://onecli.example.com
  onecli config set skill off`,
		Args:      exactArgs("<key>", "<value>"),
		ValidArgs: configKeys,
		RunE: func(_ *cobra.Command, args []string) error {
			if args[0] == "vault" {
				if err := checkOwnDefaultVault(); err != nil {
					return err
				}
			}
			if err := config.SetConfigValue(args[0], args[1]); err != nil {
				return configFail(err, args[0])
			}
			return f.Printer().Print(configSet{Status: "ok", Key: args[0], Value: args[1]}, output.Message(func(c configSet, st output.Style) string {
				return st.Success("Set "+c.Key+" to "+c.Value) + "\n"
			}))
		},
	}
}
