//go:build !windows

package message

import "syscall"

// daemonSysProcAttr detaches the child into a new session so that it does not
// receive the terminal's SIGHUP when the parent exits or the terminal closes.
func daemonSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}
