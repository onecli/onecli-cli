// Package ownerfs makes and checks the folders and files that hold tokens
// and keys, so that nobody but their owner can read or swap them. On macOS
// and Linux that is the file's mode. Windows ignores the mode, so there it
// is the owner and the access list.
package ownerfs

import "time"

// renameWaits are the waits between tries at replacing or removing a file
// another process has open, about a second in all. Windows refuses while
// it is open, and a reader or a virus scanner is done in a moment.
var renameWaits = []time.Duration{
	10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond,
	150 * time.Millisecond, 300 * time.Millisecond, 400 * time.Millisecond,
}

// retry calls do until it works, fails with an error that is not busy, or
// has been tried once after each of waits. It returns the last error.
func retry(waits []time.Duration, busy func(error) bool, do func() error) error {
	err := do()
	for _, wait := range waits {
		if err == nil || !busy(err) {
			return err
		}
		time.Sleep(wait)
		err = do()
	}
	return err
}
