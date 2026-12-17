package message

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Result is the outcome of one command execution.
type Result struct {
	// Command is the command line as a copy-pasteable shell command.
	Command string
	// Host is the host name the command ran on, or "" when unavailable.
	Host     string
	Start    time.Time
	End      time.Time
	ExitCode int
	// Signal is non-empty when the command was killed by a signal.
	Signal string
	// Stdout and Stderr hold the captured tail of each stream (at most
	// OutputCaptureLimit bytes per stream) with ANSI escape sequences
	// stripped. The captured bytes are also streamed to the original writers
	// unchanged, so terminal output keeps its original formatting.
	Stdout string
	Stderr string
}

// Duration is how long the command ran.
func (r Result) Duration() time.Duration { return r.End.Sub(r.Start) }

// Succeeded reports whether the command exited with status 0.
func (r Result) Succeeded() bool { return r.ExitCode == 0 }

// Execute runs argv with stdio inherited from the current process, so output
// streams straight to the terminal and stays pipeable. The stdout and stderr
// streams are also teed into bounded tails for the notification report.
func Execute(argv []string) Result {
	return ExecuteWith(argv, os.Stdin, os.Stdout, os.Stderr)
}

// ExecuteWith is Execute with explicit stdio; nil values fall back to
// os.Stdin/os.Stdout/os.Stderr. It installs a SIGINT/SIGTERM forwarder for the
// duration of the run and removes it afterwards, so repeated calls from a
// library are safe.
func ExecuteWith(argv []string, stdin io.Reader, stdout, stderr io.Writer) Result {
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	now := time.Now()
	if len(argv) == 0 {
		fmt.Fprintln(stderr, "message: no command specified")
		return Result{Start: now, End: now, ExitCode: 127}
	}

	res := Result{Command: JoinCommand(argv), Host: Hostname()}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = stdin

	// Use explicit pipes instead of letting os/exec create them through
	// non-*os.File writers: that way stdout/stderr can be tee'd into bounded
	// tails without Wait blocking forever on a background grandchild that
	// inherited the pipe.
	outR, outW, outErr := os.Pipe()
	errR, errW, errErr := os.Pipe()
	if outErr != nil || errErr != nil {
		if outR != nil {
			_ = outR.Close()
			_ = outW.Close()
		}
		if errR != nil {
			_ = errR.Close()
			_ = errW.Close()
		}
		cmd.Stdout = stdout
		cmd.Stderr = stderr
	} else {
		cmd.Stdout = outW
		cmd.Stderr = errW
	}

	res.Start = time.Now()
	if err := cmd.Start(); err != nil {
		if outR != nil {
			_ = outW.Close()
			_ = outR.Close()
			_ = errW.Close()
			_ = errR.Close()
		}
		res.End = time.Now()
		fmt.Fprintf(stderr, "message: cannot start %q: %v\n", argv[0], err)
		res.ExitCode = 127
		return res
	}

	var stdoutCap, stderrCap captureWriter
	var copyWG sync.WaitGroup
	if outR != nil {
		_ = outW.Close()
		_ = errW.Close()
		copyWG.Add(2)
		go func() {
			defer copyWG.Done()
			defer outR.Close()
			_, _ = io.Copy(io.MultiWriter(&stdoutCap, stdout), outR)
		}()
		go func() {
			defer copyWG.Done()
			defer errR.Close()
			_, _ = io.Copy(io.MultiWriter(&stderrCap, stderr), errR)
		}()
	}

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	done := make(chan struct{})
	defer close(done)

	// The child usually sits in the same process group and gets Ctrl-C on its
	// own; forwarding covers the cases where it does not (systemd, setsid, ...).
	var forwarded atomic.Bool
	go func() {
		for {
			select {
			case s := <-sigCh:
				if cmd.Process == nil {
					continue
				}
				_ = cmd.Process.Signal(s)
				if forwarded.Swap(true) {
					// Second signal: stop being polite, otherwise a stubborn
					// child keeps the wrapper around forever.
					_ = cmd.Process.Kill()
				}
			case <-done:
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	res.End = time.Now()
	res.ExitCode, res.Signal = ExitStatus(waitErr, cmd.ProcessState)

	if outR != nil {
		// Normally the pipes reach EOF as soon as the command exits. If a
		// background grandchild inherited them, give the drainers a short
		// grace period and then close the read ends so the wrapper still
		// returns when the wrapped command does.
		done := make(chan struct{})
		go func() {
			copyWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
			_ = outR.Close()
			_ = errR.Close()
			<-done
		}
		res.Stdout = stdoutCap.String()
		res.Stderr = stderrCap.String()
	}
	return res
}

// ExitStatus folds the error returned by Cmd.Wait into an exit code and, when
// the process was terminated by a signal, the signal name. Signal deaths map to
// 128+signal (e.g. SIGKILL -> 137).
func ExitStatus(err error, ps *os.ProcessState) (int, string) {
	if err == nil {
		return 0, ""
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ps != nil {
			if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				sig := ws.Signal()
				return 128 + int(sig), sig.String()
			}
		}
		if code := ee.ExitCode(); code >= 0 {
			return code, ""
		}
	}
	return 1, ""
}

// Hostname returns the host name, or "" when the system cannot provide one.
func Hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}
