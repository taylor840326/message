package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/taylor840326/message"
)

// runCLI drives the same entry point main uses, but with buffers, so the
// command line behaviour is tested without touching the real process stdio.
// Each call gets its own state directory unless the test already set one.
func runCLI(t *testing.T, args []string) (code int, stdout, stderr string) {
	t.Helper()
	if os.Getenv("MESSAGE_STATE_DIR") == "" {
		t.Setenv("MESSAGE_STATE_DIR", t.TempDir())
	}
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

func TestListJobsEmpty(t *testing.T) {
	code, stdout, _ := runCLI(t, []string{"-ps"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout, "no jobs") {
		t.Fatalf("stdout = %q, want the no-jobs message", stdout)
	}
}

func TestStatusUnknownJob(t *testing.T) {
	code, _, stderr := runCLI(t, []string{"-status", "999999"})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "not found") {
		t.Fatalf("stderr = %q, want a not-found error", stderr)
	}
}

func TestForegroundJobIsRegistered(t *testing.T) {
	sh := requireSh(t)
	stateDir := t.TempDir()
	t.Setenv("MESSAGE_STATE_DIR", stateDir)
	t.Setenv("MESSAGE_ROBOT", "wecom:demo")
	t.Setenv("MESSAGE_BODY", "fg note")

	code, _, _ := runCLI(t, []string{"-dry-run", "--", sh, "-c", "echo fg; exit 0"})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	entries, err := os.ReadDir(filepath.Join(stateDir, "jobs"))
	if err != nil {
		t.Fatalf("read jobs dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d job records, want 1", len(entries))
	}
	id := strings.TrimSuffix(entries[0].Name(), ".json")
	job, err := message.ReadJob(id)
	if err != nil {
		t.Fatalf("ReadJob: %v", err)
	}
	if job.Status != message.JobCompleted {
		t.Fatalf("status = %q, want %q", job.Status, message.JobCompleted)
	}
	if job.ExitCode == nil || *job.ExitCode != 0 {
		t.Fatalf("exit code = %v, want 0", job.ExitCode)
	}
	if !strings.Contains(job.Command, "echo fg") {
		t.Fatalf("command = %q, want it to contain the wrapped command", job.Command)
	}

	code, stdout, _ := runCLI(t, []string{"-ps"})
	if code != 0 || !strings.Contains(stdout, id) || !strings.Contains(stdout, "completed") {
		t.Fatalf("-ps = code %d, output:\n%s", code, stdout)
	}
	code, stdout, _ = runCLI(t, []string{"-status", id})
	if code != 0 || !strings.Contains(stdout, "Status:    completed") {
		t.Fatalf("-status = code %d, output:\n%s", code, stdout)
	}
}

func TestDaemonRunsInBackground(t *testing.T) {
	requireSh(t)
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not found in PATH")
	}
	bin := filepath.Join(t.TempDir(), "message-test")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	stateDir := t.TempDir()
	cmd := exec.Command(bin, "-d", "-dry-run", "--", "sh", "-c", "echo daemon-hello; sleep 0.3; exit 5")
	cmd.Env = append(os.Environ(),
		"MESSAGE_STATE_DIR="+stateDir,
		"MESSAGE_ROBOT=wecom:demo,feishu:tok",
		"MESSAGE_BODY=nightly",
	)
	start := time.Now()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("parent failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("parent took %v, want it to return immediately", elapsed)
	}
	outStr := string(out)
	for _, want := range []string{"started in background", "job:", "log:"} {
		if !strings.Contains(outStr, want) {
			t.Fatalf("parent output missing %q:\n%s", want, outStr)
		}
	}
	var jobID, logPath string
	for _, line := range strings.Split(outStr, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "job:"):
			jobID = strings.TrimSpace(strings.TrimPrefix(line, "job:"))
		case strings.HasPrefix(line, "log:"):
			logPath = strings.TrimSpace(strings.TrimPrefix(line, "log:"))
		}
	}
	if jobID == "" || logPath == "" {
		t.Fatalf("could not parse job/log from parent output:\n%s", outStr)
	}

	// Wait for the background command to finish and the worker to record it.
	deadline := time.Now().Add(15 * time.Second)
	var job message.Job
	for {
		data, err := os.ReadFile(filepath.Join(stateDir, "jobs", jobID+".json"))
		if err == nil && json.Unmarshal(data, &job) == nil &&
			(job.Status == message.JobCompleted || job.Status == message.JobFailed) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s did not finish; last record: %+v", jobID, job)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if job.Status != message.JobFailed || job.ExitCode == nil || *job.ExitCode != 5 {
		t.Fatalf("job = %+v, want failed with exit code 5", job)
	}
	if job.LogPath != logPath {
		t.Fatalf("job log = %q, want %q", job.LogPath, logPath)
	}

	// Wait for the log to contain the child output and the dry-run rendering.
	var logData []byte
	for {
		logData, err = os.ReadFile(logPath)
		if err == nil &&
			strings.Contains(string(logData), "daemon-hello") &&
			strings.Contains(string(logData), "Command failed (exit code 5)") &&
			strings.Contains(string(logData), "Note: nightly") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %s incomplete:\n%s", logPath, logData)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The job is visible through -ps and -status right after it finished.
	psCmd := exec.Command(bin, "-ps")
	psCmd.Env = append(os.Environ(), "MESSAGE_STATE_DIR="+stateDir)
	psOut, err := psCmd.Output()
	if err != nil {
		t.Fatalf("-ps: %v", err)
	}
	if !strings.Contains(string(psOut), jobID) || !strings.Contains(string(psOut), "failed") {
		t.Fatalf("-ps output missing job %s:\n%s", jobID, psOut)
	}
	statusCmd := exec.Command(bin, "-status", jobID)
	statusCmd.Env = append(os.Environ(), "MESSAGE_STATE_DIR="+stateDir)
	statusOut, err := statusCmd.Output()
	if err != nil {
		t.Fatalf("-status: %v", err)
	}
	if !strings.Contains(string(statusOut), "Status:    failed") || !strings.Contains(string(statusOut), "Exit code: 5") {
		t.Fatalf("-status output unexpected:\n%s", statusOut)
	}
}

func writeTestFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFileDryRun(t *testing.T) {
	path := writeTestFile(t, "hello")
	t.Setenv("MESSAGE_ROBOT", "wecom:demo,discord:https://discord.com/api/webhooks/1/T,slack:https://hooks.slack.com/services/T/B/S")

	code, _, stderr := runCLI(t, []string{"-dry-run", "-file", path})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\n%s", code, stderr)
	}
	for _, want := range []string{
		"===== WeCom file =====",
		"===== Discord file =====",
		"File: report.txt",
		"Size: 5 bytes",
		"===== Slack file (unsupported) =====",
		"not supported",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "services/T/B/S") || strings.Contains(stderr, "webhooks/1/T") {
		t.Errorf("dry-run output leaked a credential:\n%s", stderr)
	}
}

func TestFileOnlyUnsupportedChannelFails(t *testing.T) {
	path := writeTestFile(t, "hello")
	t.Setenv("MESSAGE_ROBOT", "slack:https://hooks.slack.com/services/T/B/S")

	code, _, stderr := runCLI(t, []string{"-file", path})
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "file delivery skipped") || !strings.Contains(stderr, "not supported") {
		t.Fatalf("stderr missing skip diagnostic:\n%s", stderr)
	}
	if strings.Contains(stderr, "services/T/B/S") {
		t.Errorf("stderr leaked a credential:\n%s", stderr)
	}
}

func TestFileMixedChannels(t *testing.T) {
	path := writeTestFile(t, "hello file")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/webhook/upload_media":
			_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok","type":"file","media_id":"media-1"}`)
		case "/cgi-bin/webhook/send":
			_, _ = io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("MESSAGE_ROBOT", "wecom:"+srv.URL+"/cgi-bin/webhook/send?key=abc,slack:https://hooks.slack.com/services/T/B/S")

	code, _, stderr := runCLI(t, []string{"-file", path})
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "delivered file report.txt to WeCom") {
		t.Errorf("stderr missing delivery line:\n%s", stderr)
	}
	if !strings.Contains(stderr, "file delivery skipped Slack") {
		t.Errorf("stderr missing skip line:\n%s", stderr)
	}
}

func TestFileMissingAndDirectory(t *testing.T) {
	t.Setenv("MESSAGE_ROBOT", "wecom:demo")
	if code, _, stderr := runCLI(t, []string{"-file", filepath.Join(t.TempDir(), "missing")}); code != 1 || !strings.Contains(stderr, "cannot read file") {
		t.Fatalf("missing file: code=%d stderr=%s", code, stderr)
	}
	if code, _, stderr := runCLI(t, []string{"-file", t.TempDir()}); code != 1 || !strings.Contains(stderr, "directory") {
		t.Fatalf("directory: code=%d stderr=%s", code, stderr)
	}
}

func TestFileRejectsIncompatibleFlags(t *testing.T) {
	path := writeTestFile(t, "hello")
	t.Setenv("MESSAGE_ROBOT", "wecom:demo")
	cases := [][]string{
		{"-file", path, "-d"},
		{"-file", path, "--", "echo", "hi"},
		{"-file", path, "-ps"},
	}
	for _, args := range cases {
		code, _, stderr := runCLI(t, args)
		if code != 2 {
			t.Errorf("args %v: exit code = %d, want 2 (stderr: %s)", args, code, stderr)
		}
	}
}
