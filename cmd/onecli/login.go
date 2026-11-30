package main

import (
	"time"

	"github.com/alecthomas/kong"
	"github.com/onecli/onecli-cli/internal/config"
	"github.com/onecli/onecli-cli/pkg/output"
	"github.com/onecli/onecli-cli/pkg/validate"
)

// LoginCmd signs in to manage vaults and agents.
type LoginCmd struct {
	APIKey  string        `optional:"" name:"api-key" help:"Store an existing API key instead. Use - to read one line from standard input."`
	NoOpen  bool          `optional:"" name:"no-open" help:"Print the sign-in link without opening a browser."`
	Timeout time.Duration `default:"5m" help:"How long to wait for browser sign-in."`
	DryRun  bool          `name:"dry-run" help:"Preview sign-in without sending requests or storing credentials."`
	Fields  string        `help:"Comma-separated fields to include."`
	Quiet   string        `help:"Output only the specified field."`
	keySet  bool
}

func (c *LoginCmd) AfterApply(ctx *kong.Context) error {
	for _, p := range ctx.Path {
		if p.Flag != nil && p.Flag.Name == "api-key" {
			c.keySet = true
		}
	}
	return nil
}

func (c *LoginCmd) Run(out *output.Writer) error {
	key := c.APIKey
	if c.keySet || key != "" {
		if c.NoOpen {
			return validationErr("--no-open cannot be used with --api-key")
		}
		if key == "-" {
			var err error
			key, err = readLine("API key")
			if err != nil {
				return err
			}
		}
		if err := validate.APIKey(key); err != nil {
			return validationErr("invalid API key")
		}
	} else if c.Timeout <= 0 {
		return validationErr("--timeout must be positive")
	}
	if c.DryRun {
		return out.WriteDryRun("Would sign in and store a verified API key", map[string]any{"browser": key == "", "api": config.APIHost()})
	}
	var res AuthLoginResponse
	var err error
	if key != "" {
		res, err = storeVerifiedKey(config.APIHost(), key, "")
	} else {
		res, err = (&AuthLoginCmd{Browser: true, NoOpen: c.NoOpen, Timeout: c.Timeout}).loginWithBrowser(out)
	}
	if err != nil {
		return err
	}
	return writeShaped(out, res, c.Fields, c.Quiet)
}
