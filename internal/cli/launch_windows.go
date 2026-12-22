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
	// The full path, as Windows itself reads the name: it drops a dot or a
	// space at the end, so "tool.cmd." starts tool.cmd too.
	path, err := filepath.Abs(binary)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		line, err := batchCmdLine(path, args[1:])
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
	cmd := exec.Command(path, args[1:]...)
	cmd.Args[0] = args[0]
	return cmd, nil
}

// startChild starts cmd and keeps onecli and the command together. The
// command shares the console, so Windows sends it Ctrl+C itself: onecli
// only has to outlive it, however often it is pressed. Windows does not
// end a child with its parent, so the command goes in a job that ends if
// onecli is killed. ended lets go: call it once the command has ended.
// What a command that finished left running stays.
func startChild(cmd *exec.Cmd) (ended func(), err error) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	// 0 when no job can be made: the command runs all the same.
	job, err := killOnCloseJob()
	if err != nil {
		job = 0
	}
	ended = func() {
		signal.Stop(sig)
		if job != 0 {
			_ = setKillOnClose(job, false)
			_ = windows.CloseHandle(job)
		}
	}
	// A job takes in what its processes start from then on, not what they
	// started before. So the command waits until it is in the job: a .cmd
	// file starts the real program at once.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		ended()
		return nil, err
	}
	if job != 0 {
		_ = cmd.Process.WithHandle(func(h uintptr) {
			_ = windows.AssignProcessToJobObject(job, windows.Handle(h))
		})
	}
	if err := resume(uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		ended()
		return nil, err
	}
	return ended, nil
}

// killOnCloseJob makes a job that Windows ends when onecli's handle to it
// closes, which it does however onecli ends.
func killOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	if err := setKillOnClose(job, true); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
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

// resume lets the process pid, which was started suspended, run. Go keeps
// no handle to its thread, so the thread is found by the process it is in.
func resume(pid uint32) error {
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("listing threads: %w", err)
	}
	defer func() { _ = windows.CloseHandle(threads) }()
	resumed := false
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		if err := resumeThread(entry.ThreadID); err != nil {
			return fmt.Errorf("letting it run: %w", err)
		}
		resumed = true
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("listing threads: %w", err)
	}
	if !resumed {
		return errors.New("letting it run: it has no thread")
	}
	return nil
}

func resumeThread(id uint32) error {
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, id)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(thread) }()
	_, err = windows.ResumeThread(thread)
	return err
}
