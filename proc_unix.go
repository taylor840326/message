//go:build !windows

package message

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether a process with the given PID exists. It uses
// signal 0: no error or EPERM (the process exists but is owned by someone
// else) means alive, ESRCH means gone.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}
