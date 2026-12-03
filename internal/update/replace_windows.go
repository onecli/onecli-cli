//go:build windows

package update

import "os"

// replace puts the binary at next in target's place. Windows does not let a
// running binary be replaced or deleted, but it can be renamed: the old one
// moves aside to target.old, deleted by the next update once nothing runs
// it, and the new one takes its name.
func replace(next, target string) error {
	old := target + ".old"
	_ = os.Remove(old)
	if err := os.Rename(target, old); err != nil {
		return err
	}
	if err := os.Rename(next, target); err != nil {
		_ = os.Rename(old, target) // put the running binary back
		return err
	}
	return nil
}
