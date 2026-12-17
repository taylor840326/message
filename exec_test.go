package message

import (
	"bytes"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func requireSh(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh is not available on Windows")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found")
	}
	return sh
}

func TestExecuteExitCode(t *testing.T) {
	sh := requireSh(t)

	var stdout, stderr bytes.Buffer
	res := ExecuteWith([]string{sh, "-c", "echo hi; exit 7"}, nil, &stdout, &stderr)

	if res.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7 (stderr: %s)", res.ExitCode, stderr.String())
	}
	if res.Signal != "" {
		t.Fatalf("Signal = %q, want empty", res.Signal)
	}
	if res.Succeeded() {
		t.Fatalf("Succeeded() = true for exit code %d", res.ExitCode)
	}
	if !strings.Contains(stdout.String(), "hi") {
		t.Fatalf("child stdout was not captured: %q", stdout.String())
	}
	if res.Duration() <= 0 {
		t.Fatalf("Duration() = %v, want > 0", res.Duration())
	}
	if !strings.Contains(res.Command, "exit 7") {
		t.Fatalf("Command = %q, want the rendered command line", res.Command)
	}
}

func TestExecuteStartFailure(t *testing.T) {
	var stderr bytes.Buffer
	res := ExecuteWith([]string{"message-no-such-binary-xyz"}, nil, nil, &stderr)

	if res.ExitCode != 127 {
		t.Fatalf("ExitCode = %d, want 127", res.ExitCode)
	}
	if !strings.Contains(stderr.String(), "cannot start") {
		t.Fatalf("missing start failure hint on stderr: %q", stderr.String())
	}
}

func TestExecuteNoCommand(t *testing.T) {
	var stderr bytes.Buffer
	res := ExecuteWith(nil, nil, nil, &stderr)

	if res.ExitCode != 127 {
		t.Fatalf("ExitCode = %d, want 127", res.ExitCode)
	}
	if !strings.Contains(stderr.String(), "no command specified") {
		t.Fatalf("missing hint on stderr: %q", stderr.String())
	}
}

func TestExitStatusSuccess(t *testing.T) {
	code, signal := ExitStatus(nil, nil)
	if code != 0 || signal != "" {
		t.Fatalf("ExitStatus(nil) = (%d, %q), want (0, \"\")", code, signal)
	}
}

func TestExecuteCapturesOutputSeparately(t *testing.T) {
	sh := requireSh(t)
	script := `printf '\033[31mout-red\033[0m\tline\n'; printf 'err line\n' >&2; exit 3`
	var stdout, stderr bytes.Buffer
	res := ExecuteWith([]string{sh, "-c", script}, nil, &stdout, &stderr)

	if res.ExitCode != 3 {
		t.Fatalf("ExitCode = %d, want 3", res.ExitCode)
	}
	if res.Stdout != "out-red\tline\n" {
		t.Fatalf("res.Stdout = %q, want %q", res.Stdout, "out-red\tline\n")
	}
	if res.Stderr != "err line\n" {
		t.Fatalf("res.Stderr = %q, want %q", res.Stderr, "err line\n")
	}
	if !strings.Contains(stdout.String(), "\x1b[31mout-red\x1b[0m\tline\n") {
		t.Fatalf("streamed stdout lost raw formatting: %q", stdout.String())
	}
	if stderr.String() != "err line\n" {
		t.Fatalf("streamed stderr = %q, want %q", stderr.String(), "err line\n")
	}
}

func TestExecuteCapturesEmptyOutputs(t *testing.T) {
	sh := requireSh(t)
	var stdout, stderr bytes.Buffer
	res := ExecuteWith([]string{sh, "-c", ":"}, nil, &stdout, &stderr)
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.Stdout != "" || res.Stderr != "" {
		t.Fatalf("unexpected captured output: stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
}
