//go:build windows

package message

import "syscall"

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
