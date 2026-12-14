package main

import (
	"bytes"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/taylor840326/message"
)

// runCLI drives the same entry point main uses, but with buffers, so the
// command line behaviour is tested without touching the real process stdio.
func runCLI(t *testing.T, args []string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

// requireSh skips the test on platforms without a POSIX shell.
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

func TestVersion(t *testing.T) {
	code, stdout, _ := runCLI(t, []string{"--version"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if want := "message " + message.Version + "\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
}

func TestHelp(t *testing.T) {
	code, _, stderr := runCLI(t, []string{"-h"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Fatalf("usage text missing from stderr:\n%s", stderr)
	}
}

func TestNoCommand(t *testing.T) {
	code, _, stderr := runCLI(t, nil)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Fatalf("usage text missing from stderr:\n%s", stderr)
	}
}

func TestUnknownFlag(t *testing.T) {
	if code, _, _ := runCLI(t, []string{"-nope"}); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
}

func TestExitCodePassthrough(t *testing.T) {
	sh := requireSh(t)
	t.Setenv("MESSAGE_ROBOT", "")

	code, _, stderr := runCLI(t, []string{"--", sh, "-c", "exit 7"})
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
	if !strings.Contains(stderr, "MESSAGE_ROBOT is not set") {
		t.Fatalf("expected the no-robot hint on stderr:\n%s", stderr)
	}
}

func TestArgsAfterDoubleDashBelongToChild(t *testing.T) {
	sh := requireSh(t)
	t.Setenv("MESSAGE_ROBOT", "")

	// "--version" after "--" must reach the child, not be parsed by message.
	code, stdout, _ := runCLI(t, []string{"--", sh, "-c", `printf %s "$1"`, "_", "--version"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if stdout != "--version" {
		t.Fatalf("child stdout = %q, want %q", stdout, "--version")
	}
}

func TestDryRunRendersBothChannels(t *testing.T) {
	sh := requireSh(t)
	t.Setenv("MESSAGE_ROBOT", "wecom:demo,feishu:tok")
	t.Setenv("MESSAGE_BODY", "nightly build")

	code, stdout, stderr := runCLI(t, []string{"-dry-run", "--", sh, "-c", "echo hi"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if stdout != "hi\n" {
		t.Fatalf("child stdout = %q, want %q", stdout, "hi\n")
	}
	for _, want := range []string{
		"===== WeCom plain text =====",
		"===== Feishu plain text =====",
		"Note: nightly build",
		"Command:",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("dry-run output is missing %q:\n%s", want, stderr)
		}
	}
}
