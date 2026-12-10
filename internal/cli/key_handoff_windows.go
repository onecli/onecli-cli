//go:build windows

package cli

import "github.com/onecli/onecli-cli/v3/internal/config"

// keepKeyOutOfProcessEnv moves the keys out of this process's environment
// into its memory, so nothing it starts inherits one. It does not start
// onecli again as the Unix build does: a process cannot replace itself on
// Windows, and another process's environment is not read through a file.
func keepKeyOutOfProcessEnv() { config.TakeKeysFromEnv(nil, nil) }
