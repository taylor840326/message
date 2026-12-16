package message

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Job statuses recorded by the job registry.
const (
	// JobRunning means the message process that owns the job is still alive.
	JobRunning = "running"
	// JobCompleted means the wrapped command exited with status 0.
	JobCompleted = "completed"
	// JobFailed means the wrapped command exited non-zero or was killed.
	JobFailed = "failed"
	// JobStale is a derived status: the record says running but the process
	// is gone (for example, the machine crashed or the worker was SIGKILLed
	// before it could update the record).
	JobStale = "stale"
)

// Job describes one command run started by message, either in the foreground
// or in the background with -d.
type Job struct {
	// ID is the job identifier, which is also the PID of the message worker
	// process that owns the job.
	ID       string     `json:"id"`
	PID      int        `json:"pid"`
	Command  string     `json:"command"`
	Start    time.Time  `json:"start"`
	End      *time.Time `json:"end,omitempty"`
	Status   string     `json:"status"`
	ExitCode *int       `json:"exit_code,omitempty"`
	Signal   string     `json:"signal,omitempty"`
	// LogPath is the per-job output log for background jobs (-d) and empty
	// for foreground jobs.
	LogPath string `json:"log_path,omitempty"`
}

// Duration is how long the job has been running, or how long it took once it
// finished. For stale jobs the duration is zero because the end time is
// unknown.
func (j Job) Duration() time.Duration {
	if j.End != nil {
		return j.End.Sub(j.Start)
	}
	if j.Status == JobRunning {
		return time.Since(j.Start)
	}
	return 0
}

// StateDir returns the directory where message stores job records and daemon
// logs. MESSAGE_STATE_DIR overrides the default ~/.message.
func StateDir() string {
	if d := os.Getenv("MESSAGE_STATE_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "message")
	}
	return filepath.Join(home, ".message")
}

func jobsDir() string { return filepath.Join(StateDir(), "jobs") }
func logsDir() string { return filepath.Join(StateDir(), "logs") }

func validJobID(id string) bool {
	if id == "" || len(id) > 20 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// SaveJob writes a job record atomically (temp file + rename).
func SaveJob(job Job) error {
	if !validJobID(job.ID) {
		return fmt.Errorf("invalid job id %q", job.ID)
	}
	if err := os.MkdirAll(jobsDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := filepath.Join(jobsDir(), "."+job.ID+".json.tmp-"+strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(jobsDir(), job.ID+".json")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadJob loads one job record by id. It returns an error wrapping
// os.ErrNotExist when the record does not exist.
func ReadJob(id string) (Job, error) {
	if !validJobID(id) {
		return Job{}, fmt.Errorf("invalid job id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(jobsDir(), id+".json"))
	if err != nil {
		return Job{}, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return Job{}, fmt.Errorf("corrupt job record %s: %w", id, err)
	}
	return job, nil
}

// ListJobs returns every job record, running jobs first and then the rest by
// start time (newest first). Records still marked running whose worker
// process is gone are re-labelled JobStale and saved back.
func ListJobs() ([]Job, error) {
	entries, err := os.ReadDir(jobsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	jobs := make([]Job, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") ||
			strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".json")
		job, err := ReadJob(id)
		if err != nil {
			continue
		}
		refreshJob(&job)
		jobs = append(jobs, job)
	}
	sort.Slice(jobs, func(i, j int) bool {
		ri, rj := jobs[i].Status == JobRunning, jobs[j].Status == JobRunning
		if ri != rj {
			return ri
		}
		return jobs[i].Start.After(jobs[j].Start)
	})
	return jobs, nil
}

// refreshJob marks a record stale when it claims to be running but the worker
// process no longer exists.
func refreshJob(job *Job) {
	if job.Status == JobRunning && !ProcessAlive(job.PID) {
		job.Status = JobStale
		_ = SaveJob(*job)
	}
}

// recordJobResult updates a running job record with the command's outcome.
func recordJobResult(job Job, res Result, stderr io.Writer) {
	end := res.End
	code := res.ExitCode
	job.End = &end
	job.ExitCode = &code
	job.Signal = res.Signal
	job.Status = JobCompleted
	if res.ExitCode != 0 {
		job.Status = JobFailed
	}
	if err := SaveJob(job); err != nil {
		fmt.Fprintf(stderr, "message: cannot update job record: %v\n", err)
	}
}
