package sessionapi

import (
	"fmt"
	"os"
	"testing"

	"github.com/onecli/onecli-cli/v3/internal/testnet"
)

// TestMain keeps this package's tests on this machine: no test can reach
// a server that is not a loopback address (see testnet.LoopbackOnly).
func TestMain(m *testing.M) {
	if err := testnet.LoopbackOnly(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
