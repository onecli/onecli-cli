package e2e

import (
	"fmt"
	"os"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// TestMain runs this package in a throwaway home, and fails the run when
// the real one changed (see testhome.Marks). Each onecli it starts gets a
// home of its own besides.
func TestMain(m *testing.M) {
	home, err := testhome.Move()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	if err := home.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
