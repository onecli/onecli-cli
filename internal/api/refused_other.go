//go:build !windows

package api

import "syscall"

// errRefused is what a connection nobody listens for ends with.
const errRefused = syscall.ECONNREFUSED
