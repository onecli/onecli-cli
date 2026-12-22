//go:build windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// childCommand is the command that starts binary with args (args[0] is the
// name it was called by). A .cmd or .bat file, which is how npm installs
// its programs, runs in cmd.exe: Go's own quoting is not safe there, so the
// command line is written by batchCmdLine.
func childCommand(binary string, args []string) (*exec.Cmd, error) {
	switch strings.ToLower(filepath.Ext(binary)) {
	case ".cmd", ".bat":
		script, err := filepath.Abs(binary)
		if err != nil {
			return nil, err
		}
		line, err := batchCmdLine(script, args[1:])
		if err != nil {
			return nil, validationErr(err.Error())
		}
		sys, err := windows.GetSystemDirectory()
		if err != nil {
			return nil, fmt.Errorf("finding cmd.exe: %w", err)
		}
		cmd := exec.Command(filepath.Join(sys, "cmd.exe"))
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
		return cmd, nil
	case ".ps1":
		return nil, validationErr("Windows cannot start a .ps1 file directly: use 'powershell -File " + args[0] + "', or the .cmd file next to it")
	}
	cmd := exec.Command(binary, args[1:]...)
	cmd.Args[0] = args[0]
	return cmd, nil
}

// superviseChild keeps onecli and the command it runs together. The
// command shares the console, so Windows sends it Ctrl+C itself: onecli
// only has to outlive it, however often it is pressed. Windows does not
// end a child with its parent, so once started() is called the command
// ends if onecli is killed. ended() lets go: what a command that finished
// left running stays.
func superviseChild(cmd *exec.Cmd) (started func(), ended func()) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	var job windows.Handle
	started = func() { job = endWithParent(cmd.Process) }
	ended = func() {
		signal.Stop(sig)
		if job != 0 {
			_ = setKillOnClose(job, false)
			_ = windows.CloseHandle(job)
		}
	}
	return started, ended
}

// endWithParent puts p in a job that Windows ends when onecli's handle to
// it closes, which it does however onecli ends. 0 when that is not
// possible: the command runs all the same.
func endWithParent(p *os.Process) windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var assigned error
	err = errors.Join(setKillOnClose(job, true), p.WithHandle(func(h uintptr) {
		assigned = windows.AssignProcessToJobObject(job, windows.Handle(h))
	}))
	if err != nil || assigned != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

func setKillOnClose(job windows.Handle, on bool) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if on {
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}
