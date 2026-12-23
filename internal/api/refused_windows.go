//go:build windows

package api

import "golang.org/x/sys/windows"

// errRefused is what a connection nobody listens for ends with. The
// syscall package has a name for it on Windows that no call returns.
const errRefused = windows.WSAECONNREFUSED
