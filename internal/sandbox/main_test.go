package sandbox

import (
	"fmt"
	"os"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testhome"
)

// TestMain runs this package's tests in a throwaway home: the profile is
// written under the home folder, and no test may write in the real one.
// It fails the run when the real home changed (see testhome.Marks).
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
