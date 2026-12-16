//go:build windows

package message

import (
	"os/exec"
	"strconv"
	"syscall"
)

// ProcessAlive reports whether a process with the given PID exists and is
// still running. On Windows it opens the process with the minimal query right
// and checks its exit code against STILL_ACTIVE.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const (
		processQueryLimitedInformation = 0x1000
		stillActive                    = 259
	)
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// terminateJob force-terminates a background job and its child processes on
// Windows using the system taskkill utility (Process groups do not provide a
// reliable SIGTERM equivalent for detached console processes).
func terminateJob(pid int) error {
	if pid <= 0 {
		return syscall.EINVAL
	}
	if err := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run(); err != nil {
		return err
	}
	return nil
}
