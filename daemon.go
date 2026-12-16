package message

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

const (
	daemonEnv      = "_MESSAGE_DAEMON"
	daemonLogEnv   = "_MESSAGE_LOG_PATH"
	daemonEnvValue = "1"
)

// isDaemonChild reports whether this process is the detached worker started
// by `message -d`.
func isDaemonChild() bool { return os.Getenv(daemonEnv) == daemonEnvValue }

// spawnDaemon starts a detached copy of the current executable with the given
// arguments. The child's stdin is /dev/null and its stdout/stderr go to a new
// log file under the state directory. It returns the child PID (the job id)
// and the log path.
func spawnDaemon(args []string) (jobID, logPath string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(logsDir(), 0o700); err != nil {
		return "", "", err
	}
	logPath = filepath.Join(logsDir(), fmt.Sprintf("daemon-%d.log", time.Now().UnixNano()))
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", "", err
	}
	defer logFile.Close()
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		_ = os.Remove(logPath)
		return "", "", err
	}
	defer devNull.Close()

	cmd := exec.Command(exe, args...)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Env = append(os.Environ(),
		daemonEnv+"="+daemonEnvValue,
		daemonLogEnv+"="+logPath,
	)
	cmd.SysProcAttr = daemonSysProcAttr()
	if err := cmd.Start(); err != nil {
		_ = os.Remove(logPath)
		return "", "", err
	}
	// Reap the child when it exits; the parent itself may exit right away,
	// in which case the child is re-parented to init and this is a no-op.
	go func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	return strconv.Itoa(pid), logPath, nil
}
