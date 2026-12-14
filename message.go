// Package message runs a command and reports its outcome to WeCom and/or
// Feishu group robots once the command finishes.
//
// It is meant to be used exactly like time(1):
//
//	MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
//
// The package is also importable, so other Go programs can embed the same
// behaviour:
//
//	res := message.Execute([]string{"make", "-j8"})   // run and measure only
//	msg := message.Report(res, "nightly build")        // build the payload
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
	"sort"
	"time"

	"github.com/taylor840326/message/notify"
)

// Version is what `message -version` prints. Release builds override it with
//
//	-ldflags "-X github.com/taylor840326/message.Version=<tag>"
//
// and local builds fall back to "dev".
var Version = "dev"

const usageText = `message - run a command and push the result to WeCom / Feishu when it finishes

Usage:
  message [options] -- <command> [args...]
  message [options] <command> [args...]

Options:
  -dry-run        print what would be sent, without sending it
  -quiet          do not print delivery results
  -timeout 10s    timeout for each delivery
  -version        print the version and exit

Environment:
  MESSAGE_ROBOT   robot credentials (required); any of:
                    wecom:<key>,feishu:<token>
                    wecom=<key>;feishu=<token>
                    {"wecom":"<key>","feishu":"<token>"}
                    https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
  MESSAGE_BODY    extra note; the line is left empty when unset

Examples:
  MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
  MESSAGE_BODY="nightly build" MESSAGE_ROBOT=... message -- ./deploy.sh prod

The exit code is the wrapped command's; a failed notification only prints to
stderr and never changes the exit code.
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

	argv := fs.Args()
	if len(argv) == 0 {
		fs.Usage()
		return 2
	}

	res := ExecuteWith(argv, stdin, stdout, stderr)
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
