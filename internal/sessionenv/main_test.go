package sessionenv

import (
	"os"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// TestMain runs this package's tests in a throwaway home: agent.env and
// the shell profiles are under the home folder, and no test may touch the
// real one. It fails the run when the real home changed (see
// testhome.Marks).
func TestMain(m *testing.M) {
	os.Exit(testhome.Run(func(*testhome.Guard) int { return m.Run() }))
}
