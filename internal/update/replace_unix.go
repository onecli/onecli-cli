//go:build !windows

package update

import "os"

// replace puts the binary at next in target's place in one rename, in the
// same folder. A process running the old binary keeps its open copy.
func replace(next, target string) error {
	return os.Rename(next, target)
}
