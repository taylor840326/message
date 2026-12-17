package message

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/taylor840326/message/notify"
)

// Report converts an execution result into the notification payload, filling
// in the note (MESSAGE_BODY equivalent) supplied by the caller.
func Report(res Result, note string) notify.Message {
	return notify.Message{
		Command:  res.Command,
		Host:     res.Host,
		Start:    res.Start,
		End:      res.End,
		Duration: res.Duration(),
		ExitCode: res.ExitCode,
		Signal:   res.Signal,
		Note:     note,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
	}
}

// SendAll delivers msg to every endpoint concurrently, each with its own
// timeout, and returns one error per endpoint. The returned slice is
// index-aligned with endpoints: nil means that channel was delivered.
func SendAll(endpoints []notify.Endpoint, msg notify.Message, timeout time.Duration) []error {
	errs := make([]error, len(endpoints))

	var wg sync.WaitGroup
	for i, ep := range endpoints {
		wg.Add(1)
		go func(i int, ep notify.Endpoint) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			errs[i] = ep.Send(ctx, msg)
		}(i, ep)
	}
	wg.Wait()
	return errs
}

// SendFiles uploads file to every endpoint concurrently, each with its own
// timeout, and returns one error per endpoint. The returned slice is
// index-aligned with endpoints: nil means the file was delivered.
func SendFiles(endpoints []notify.Endpoint, file notify.File, timeout time.Duration) []error {
	errs := make([]error, len(endpoints))

	var wg sync.WaitGroup
	for i, ep := range endpoints {
		wg.Add(1)
		go func(i int, ep notify.Endpoint) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			errs[i] = ep.SendFile(ctx, file)
		}(i, ep)
	}
	wg.Wait()
	return errs
}

// Notify runs argv with stdio inherited from the current process and pushes
// the resulting report to endpoints. It returns the execution result plus the
// per-endpoint delivery errors (see SendAll).
func Notify(argv []string, endpoints []notify.Endpoint, note string, timeout time.Duration) (Result, []error) {
	res := Execute(argv)
	return res, SendAll(endpoints, Report(res, note), timeout)
}

// PrintDryRun writes what would be sent to every endpoint, without performing
// any request. It is what `message -dry-run` uses.
func PrintDryRun(w io.Writer, endpoints []notify.Endpoint, msg notify.Message) {
	fmt.Fprintf(w, "message: dry-run, nothing below will actually be sent\n")
	for i, ep := range endpoints {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "===== %s plain text =====\n%s\n", ep.Name(), msg.Text())
		if len(ep.Mentions) > 0 {
			fmt.Fprintf(w, "mentions: %s\n", joinMentions(ep.Mentions))
			if ep.Kind == notify.KindWeCom {
				fmt.Fprintf(w, "----- %s mention reminder -----\nReminder: %s\n", ep.Name(), msg.Title())
			}
		}
		switch ep.Kind {
		case notify.KindWeCom, notify.KindFeishu:
			fmt.Fprintf(w, "\n----- %s markdown -----\n%s\n", ep.Name(), msg.Markdown())
		case notify.KindDingTalk:
			fmt.Fprintf(w, "\n----- %s markdown -----\n%s\n", ep.Name(), msg.DingTalkMarkdown())
		case notify.KindSlack:
			fmt.Fprintf(w, "\n----- %s markdown -----\n%s\n", ep.Name(), msg.SlackMarkdown())
		}
	}
}

func joinMentions(mentions []string) string {
	return strings.Join(mentions, ", ")
}

// PrintFileDryRun writes what `message -file -dry-run` would do for every
// endpoint, without reading or uploading the file.
func PrintFileDryRun(w io.Writer, endpoints []notify.Endpoint, file notify.File) {
	fmt.Fprintln(w, "message: dry-run, nothing below will actually be sent")
	for i, ep := range endpoints {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if !ep.SupportsFile() {
			fmt.Fprintf(w, "===== %s file (unsupported) =====\n%v\n", ep.Name(), ep.FileSupportError())
			continue
		}
		fmt.Fprintf(w, "===== %s file =====\nFile: %s\nSize: %d bytes\n", ep.Name(), file.Name, file.Size)
	}
}
