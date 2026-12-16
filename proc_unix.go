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

// terminateJob sends SIGTERM to the whole process group of a background job.
// Background workers are session leaders (Setsid), so their PID is also their
// process-group ID; signalling the group stops the wrapped command and any
// grandchildren together, avoiding orphans. The worker still receives SIGTERM
// and reports the interrupted result normally.
func terminateJob(pid int) error {
	if pid <= 0 {
		return syscall.EINVAL
	}
	err := syscall.Kill(-pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		return syscall.Kill(pid, syscall.SIGTERM)
	}
	return err
}
