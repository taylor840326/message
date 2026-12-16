package message

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func useTempState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MESSAGE_STATE_DIR", dir)
	return dir
}

func TestJobSaveReadList(t *testing.T) {
	useTempState(t)

	code := 7
	end := time.Now()
	job := Job{
		ID:       "4242",
		PID:      4242,
		Command:  "sleep 10",
		Start:    end.Add(-time.Minute),
		End:      &end,
		Status:   JobFailed,
		ExitCode: &code,
		LogPath:  "/tmp/job.log",
	}
	if err := SaveJob(job); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	got, err := ReadJob("4242")
	if err != nil {
		t.Fatalf("ReadJob: %v", err)
	}
	if got.Command != job.Command || got.Status != job.Status || got.ExitCode == nil || *got.ExitCode != 7 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if got.Duration() != time.Minute {
		t.Fatalf("Duration() = %v, want 1m", got.Duration())
	}

	jobs, err := ListJobs()
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "4242" {
		t.Fatalf("ListJobs = %+v", jobs)
	}
}

func TestJobInvalidID(t *testing.T) {
	useTempState(t)
	for _, id := range []string{"", "../x", "abc", "1/2"} {
		if _, err := ReadJob(id); err == nil {
			t.Errorf("ReadJob(%q) succeeded, want error", id)
		}
		if err := SaveJob(Job{ID: id}); err == nil {
			t.Errorf("SaveJob(%q) succeeded, want error", id)
		}
	}
}

func TestListJobsEmptyState(t *testing.T) {
	useTempState(t)
	jobs, err := ListJobs()
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("ListJobs = %+v, want empty", jobs)
	}
}

func TestListJobsMarksStale(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell to obtain a dead PID")
	}
	useTempState(t)
	cmd := exec.Command("sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("sh: %v", err)
	}
	deadPID := cmd.Process.Pid
	if ProcessAlive(deadPID) {
		t.Skipf("pid %d is still alive", deadPID)
	}
	job := Job{
		ID:      strconv.Itoa(deadPID),
		PID:     deadPID,
		Command: "true",
		Start:   time.Now().Add(-time.Second),
		Status:  JobRunning,
	}
	if err := SaveJob(job); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	jobs, err := ListJobs()
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Status != JobStale {
		t.Fatalf("ListJobs = %+v, want one stale job", jobs)
	}
	if jobs[0].Duration() != 0 {
		t.Fatalf("stale Duration() = %v, want 0", jobs[0].Duration())
	}
	if _, err := ReadJob(job.ID); err != nil {
		t.Fatalf("ReadJob stale: %v", err)
	}
}

func TestReadJobMissing(t *testing.T) {
	useTempState(t)
	_, err := ReadJob("123456")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}
