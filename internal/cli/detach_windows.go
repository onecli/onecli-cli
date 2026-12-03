//go:build windows

package cli

// Windows implementations of the detached-child helpers. The features
// that spawn detached helpers are the enforce-mode forwarder, effectively
// Unix-only today (`onecli run` relies on syscall.Exec, which returns
// EWINDOWS on Windows), and the background update check, which runs on
// Windows too.

import (
	"os"
	"syscall"
)

// detachedProcess is Windows' DETACHED_PROCESS creation flag: the child
// has no console, so none opens and closing the parent's does not end it.
const detachedProcess = 0x00000008

// detachedSysProcAttr: no setsid on Windows. The child gets no console
// (DETACHED_PROCESS) and its own Ctrl-C group (CREATE_NEW_PROCESS_GROUP).
func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP}
}

// processAliveByPID: on Windows os.FindProcess actually opens a handle
// and fails when the process does not exist (unlike Unix, where it
// always succeeds).
func processAliveByPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	_ = proc.Release()
	return true
}
