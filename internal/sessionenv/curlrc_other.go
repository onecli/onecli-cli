//go:build !windows

package sessionenv

// plainPath is path: only Windows has another name for it.
func plainPath(path string) string { return path }
