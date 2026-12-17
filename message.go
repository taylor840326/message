// Package message runs a command and reports its outcome to WeCom, Feishu,
// DingTalk, Slack and/or Discord group robots once the command finishes.
//
// It is meant to be used exactly like time(1):
//
//	MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
//
// The package is also importable, so other Go programs can embed the same
// behaviour:
//
//	res := message.Execute([]string{"make", "-j8"})   // run and measure only
//	msg := message.Report(res, "nightly build")       // build the payload
//	eps, _ := notify.ParseRobots("wecom:abc")        // any number of robots
//	errs := message.SendAll(eps, msg, 10*time.Second) // deliver concurrently
//
// Main implements the command line tool; cmd/message is a thin wrapper around
// it. Everything else (execution, rendering, delivery) is exported and safe to
// call from another module.
package message

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/taylor840326/message/notify"
)

// Version is what `message -version` prints. Release builds override it with
//
//	-ldflags "-X github.com/taylor840326/message.Version=<tag>"
//
// and local builds fall back to "dev".
var Version = "dev"

const usageText = `message - run a command and push the result to chat group robots when it finishes

Usage:
  message [options] -- <command> [args...]
  message [options] <command> [args...]
  message -file <path>
  message -ps
  message -status <job-id>
  message -kill <job-id>

Options:
  -d              run the command in the background and return immediately
  -file <path>    upload a local file to the configured robots and exit
                  (WeCom and Discord only; other channels are skipped with an error)
  -dry-run        print what would be sent, without sending it
  -quiet          do not print delivery results
  -timeout 10s    timeout for each delivery
  -ps             list jobs started by message (foreground and background)
  -status <id>    show one job by id (the PID shown by -ps)
  -kill <id>      terminate a running background job started with -d
  -version        print the version and exit

Environment:
  MESSAGE_ROBOT   robot credentials (required); any of:
                    wecom:<key>,feishu:<token>,dingtalk:<token>[:<secret>]
                    slack:<webhook-url>,discord:<webhook-url>
                    wecom=<key>;feishu=<token>
                    {"wecom":"<key>","feishu":"<token>"}
                    https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
                    dingtalk:<access-token>[:<sign-secret>]  (and full webhook URLs)
                  Add a reminder list to a channel with @<target>[+<target>]:
                    wecom@alice+13800138000:<key>
                    feishu@ou_xxx:<token>
                    dingtalk@13800138000:<token>:<secret>
                    slack@U012AB3CD:<webhook-url>
                    discord@123456789012345678:<webhook-url>
                    {"wecom@alice":"<key>"}
                  Targets: WeCom userid or mobile (or all); Feishu open_id/user_id
                  (or all); DingTalk mobile, userId (or all); Slack user ID,
                  here/channel/everyone/all; Discord user ID, &roleID, here/everyone/all.
  MESSAGE_BODY    Note footer value (shown as small muted text at the very
                  bottom of the message); when unset it defaults to
                  "This message was sent by message (https://github.com/taylor840326/message)."
  MESSAGE_STATE_DIR
                  directory for job records and background logs
                  (default ~/.message)

Examples:
  MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
  MESSAGE_ROBOT=wecom@alice+13800138000:abc message -- ./deploy.sh prod
  MESSAGE_BODY="nightly build" MESSAGE_ROBOT=... message -- ./deploy.sh prod
  MESSAGE_ROBOT=... message -d -- ./nightly.sh
  MESSAGE_ROBOT=... message -file ./report.pdf
  message -ps
  message -status 12345
  message -kill 12345

The exit code is the wrapped command's; a failed notification only prints to
stderr and never changes the exit code. With -d the parent exits 0 once the
background job has been started; the command's exit code and notification
appear in the job record and the job log. With -file no command is run; the
exit code is 0 when the file was delivered to at least one supporting channel
and no supporting channel failed. With -kill the worker and its command
process group receive SIGTERM (Windows: the process tree is terminated); the
worker still records the interrupted result and reports it normally.

Captured output:
  The command's stdout and stderr are streamed to the terminal unchanged and
  also captured (ANSI escape sequences stripped). Non-empty streams appear in
  the notification as separate "stdout" and "stderr" code blocks before the
  Note footer. The whole report is kept within 4096 UTF-8 bytes; longer output
  keeps its tail with a truncation marker, and long Command/Note values are
  trimmed as needed. Capture is enabled by default; no extra option is
  required.
`

// Main implements the message command line: it parses args, runs the wrapped
// command with the given stdio, renders the report and delivers it to the
// robots configured in MESSAGE_ROBOT. The returned int is the process exit
// code, and it is always the wrapped command's own exit code once the command
// has been started.
//
// stdio and stdout/stderr are used for the child process and for the tool's
// own diagnostics; pass os.Stdin/os.Stdout/os.Stderr for the usual behaviour.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("message", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usageText) }

	var (
		showVersion = fs.Bool("version", false, "print the version and exit")
		dryRun      = fs.Bool("dry-run", false, "print what would be sent, without sending it")
		quiet       = fs.Bool("quiet", false, "do not print delivery results")
		timeout     = fs.Duration("timeout", 10*time.Second, "timeout for each delivery")
		daemon      = fs.Bool("d", false, "run the command in the background and return immediately")
		file        = fs.String("file", "", "upload a local file to the configured robots and exit")
		listJobs    = fs.Bool("ps", false, "list jobs started by message")
		statusJob   = fs.String("status", "", "show one job by id")
		killJob     = fs.String("kill", "", "terminate a running background job by id")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "message %s\n", Version)
		return 0
	}
	if *file != "" {
		if *daemon || *listJobs || *statusJob != "" || *killJob != "" {
			fmt.Fprintln(stderr, "message: -file cannot be combined with -d, -ps, -status or -kill")
			return 2
		}
		if len(fs.Args()) > 0 {
			fmt.Fprintln(stderr, "message: -file does not run a command; remove the command arguments")
			return 2
		}
		return sendFileCommand(*file, *dryRun, *quiet, *timeout, stderr)
	}
	if *killJob != "" {
		if *daemon || *listJobs || *statusJob != "" {
			fmt.Fprintln(stderr, "message: -kill cannot be combined with -d, -ps or -status")
			return 2
		}
		if len(fs.Args()) > 0 {
			fmt.Fprintln(stderr, "message: -kill does not run a command; remove the command arguments")
			return 2
		}
		return killJobCommand(*killJob, stdout, stderr)
	}
	if *listJobs {
		return listJobsCommand(stdout, stderr)
	}
	if *statusJob != "" {
		return statusJobCommand(*statusJob, stdout, stderr)
	}

	argv := fs.Args()
	if len(argv) == 0 {
		fs.Usage()
		return 2
	}

	if *daemon && !isDaemonChild() {
		childArgs := childArgsFor(*dryRun, *quiet, *timeout, argv)
		jobID, logPath, err := spawnDaemon(childArgs)
		if err != nil {
			fmt.Fprintf(stderr, "message: cannot start in background: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "message: started in background\n  job: %s\n  log: %s\n", jobID, logPath)
		return 0
	}

	logPath := ""
	if isDaemonChild() {
		logPath = os.Getenv(daemonLogEnv)
	}
	job := Job{
		ID:      strconv.Itoa(os.Getpid()),
		PID:     os.Getpid(),
		Command: JoinCommand(argv),
		Start:   time.Now(),
		Status:  JobRunning,
		LogPath: logPath,
	}
	if err := SaveJob(job); err != nil {
		fmt.Fprintf(stderr, "message: cannot write job record: %v\n", err)
	}

	res := ExecuteWith(argv, stdin, stdout, stderr)
	recordJobResult(job, res, stderr)
	msg := Report(res, os.Getenv("MESSAGE_BODY"))

	endpoints, err := notify.ParseRobots(os.Getenv("MESSAGE_ROBOT"))
	if err != nil {
		fmt.Fprintf(stderr, "message: failed to parse MESSAGE_ROBOT, skipping notifications: %v\n", err)
		return res.ExitCode
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(stderr, "message: MESSAGE_ROBOT is not set, skipping notifications")
		return res.ExitCode
	}
	if *dryRun {
		PrintDryRun(stderr, endpoints, msg)
		return res.ExitCode
	}

	errs := SendAll(endpoints, msg, *timeout)
	var failures []string
	for i, ep := range endpoints {
		if err := errs[i]; err != nil {
			failures = append(failures, fmt.Sprintf("%s(%s): %v", ep.Name(), ep.Redacted(), err))
			continue
		}
		if !*quiet {
			fmt.Fprintf(stderr, "message: delivered to %s\n", ep.Name())
		}
	}
	sort.Strings(failures)
	for _, f := range failures {
		fmt.Fprintf(stderr, "message: delivery failed %s\n", f)
	}
	return res.ExitCode
}

func sendFileCommand(path string, dryRun, quiet bool, timeout time.Duration, stderr io.Writer) int {
	info, err := os.Stat(path)
	if err != nil {
		fmt.Fprintf(stderr, "message: cannot read file: %v\n", err)
		return 1
	}
	if info.IsDir() {
		fmt.Fprintf(stderr, "message: %s is a directory\n", path)
		return 1
	}
	file := notify.File{Path: path, Name: filepath.Base(path), Size: info.Size()}

	endpoints, err := notify.ParseRobots(os.Getenv("MESSAGE_ROBOT"))
	if err != nil {
		fmt.Fprintf(stderr, "message: failed to parse MESSAGE_ROBOT: %v\n", err)
		return 1
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(stderr, "message: MESSAGE_ROBOT is not set")
		return 1
	}
	if dryRun {
		PrintFileDryRun(stderr, endpoints, file)
		for _, ep := range endpoints {
			if ep.SupportsFile() {
				return 0
			}
		}
		return 1
	}

	errs := SendFiles(endpoints, file, timeout)
	delivered := 0
	supportedFailed := false
	var skipped, failures []string
	for i, ep := range endpoints {
		if err := errs[i]; err != nil {
			entry := fmt.Sprintf("%s(%s): %v", ep.Name(), ep.Redacted(), err)
			if ep.SupportsFile() {
				failures = append(failures, entry)
				supportedFailed = true
			} else {
				skipped = append(skipped, entry)
			}
			continue
		}
		delivered++
		if !quiet {
			fmt.Fprintf(stderr, "message: delivered file %s to %s\n", file.Name, ep.Name())
		}
	}
	sort.Strings(skipped)
	for _, s := range skipped {
		fmt.Fprintf(stderr, "message: file delivery skipped %s\n", s)
	}
	sort.Strings(failures)
	for _, f := range failures {
		fmt.Fprintf(stderr, "message: file delivery failed %s\n", f)
	}
	if supportedFailed || delivered == 0 {
		return 1
	}
	return 0
}

// childArgsFor rebuilds the message options for the detached worker process,
// followed by "--" and the wrapped command.
func childArgsFor(dryRun, quiet bool, timeout time.Duration, argv []string) []string {
	var args []string
	if dryRun {
		args = append(args, "-dry-run")
	}
	if quiet {
		args = append(args, "-quiet")
	}
	args = append(args, "-timeout", timeout.String(), "--")
	return append(args, argv...)
}

func listJobsCommand(stdout, stderr io.Writer) int {
	jobs, err := ListJobs()
	if err != nil {
		fmt.Fprintf(stderr, "message: cannot list jobs: %v\n", err)
		return 1
	}
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "message: no jobs")
		return 0
	}
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tSTATUS\tEXIT\tELAPSED\tCOMMAND\tLOG")
	for _, job := range jobs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			job.ID, job.Status, jobExit(job), jobElapsed(job),
			oneLine(job.Command), oneLine(emptyDash(job.LogPath)))
	}
	_ = w.Flush()
	return 0
}

func statusJobCommand(id string, stdout, stderr io.Writer) int {
	job, err := ReadJob(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "message: job %s not found\n", id)
		} else {
			fmt.Fprintf(stderr, "message: %v\n", err)
		}
		return 1
	}
	refreshJob(&job)
	fmt.Fprintf(stdout, "Job:       %s\n", job.ID)
	fmt.Fprintf(stdout, "Status:    %s\n", job.Status)
	fmt.Fprintf(stdout, "Command:   %s\n", oneLine(job.Command))
	fmt.Fprintf(stdout, "Started:   %s\n", job.Start.Format(time.RFC3339))
	if job.End != nil {
		fmt.Fprintf(stdout, "Finished:  %s\n", job.End.Format(time.RFC3339))
	} else {
		fmt.Fprintln(stdout, "Finished:  -")
	}
	fmt.Fprintf(stdout, "Elapsed:   %s\n", jobElapsed(job))
	fmt.Fprintf(stdout, "Exit code: %s\n", jobExit(job))
	if job.Signal != "" {
		fmt.Fprintf(stdout, "Signal:    %s\n", job.Signal)
	}
	if job.LogPath != "" {
		fmt.Fprintf(stdout, "Log:       %s\n", job.LogPath)
	}
	return 0
}

func killJobCommand(id string, stdout, stderr io.Writer) int {
	job, err := ReadJob(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stderr, "message: job %s not found\n", id)
		} else {
			fmt.Fprintf(stderr, "message: %v\n", err)
		}
		return 1
	}
	refreshJob(&job)
	if job.Status != JobRunning {
		fmt.Fprintf(stderr, "message: job %s is not running (status: %s)\n", id, job.Status)
		return 1
	}
	if job.LogPath == "" {
		fmt.Fprintf(stderr, "message: job %s is a foreground job; -kill only stops background jobs started with -d\n", id)
		return 1
	}
	if err := terminateJob(job.PID); err != nil {
		fmt.Fprintf(stderr, "message: cannot kill job %s: %v\n", id, err)
		return 1
	}
	fmt.Fprintf(stdout, "message: sent termination signal to job %s\n", id)
	return 0
}

func jobExit(job Job) string {
	if job.ExitCode == nil {
		return "-"
	}
	return strconv.Itoa(*job.ExitCode)
}

func jobElapsed(job Job) string {
	if job.Status == JobStale || (job.End == nil && job.Status != JobRunning) {
		return "-"
	}
	return job.Duration().Round(time.Second).String()
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "\t", " ")
}

func emptyDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
