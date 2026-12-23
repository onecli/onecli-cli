package e2e

import (
	"os"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// TestMain runs this package in a throwaway home, and fails the run when
// the real one changed (see testhome.Marks). Each onecli it starts gets a
// home of its own besides.
func TestMain(m *testing.M) {
	os.Exit(testhome.Run(func(*testhome.Guard) int { return m.Run() }))
}
