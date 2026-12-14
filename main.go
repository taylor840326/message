// Command message runs a command and reports the outcome to WeCom (企业微信)
// and/or Feishu (飞书) group robots once the command finishes.
//
// It is meant to be used exactly like time(1):
//
//	MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/taylor840326/message/internal/notify"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const usageText = `message - 执行命令并在结束后推送通知到企业微信 / 飞书

用法:
  message [选项] -- <命令> [参数...]
  message [选项] <命令> [参数...]

选项:
  -dry-run        只打印将要发送的内容，不实际发送
  -quiet          不打印推送结果
  -timeout 10s    单次推送的超时时间
  -version        打印版本并退出

环境变量:
  MESSAGE_ROBOT   机器人凭证（必填），支持以下写法:
                    wecom:<key>,feishu:<token>
                    wecom=<key>;feishu=<token>
                    {"wecom":"<key>","feishu":"<token>"}
                    https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>
  MESSAGE_BODY    特殊说明，未设置时该行留空

示例:
  MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
  MESSAGE_BODY="每日构建" MESSAGE_ROBOT=... message -- ./deploy.sh prod

退出码与被执行的命令一致；通知发送失败只打印到 stderr，不改变退出码。
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("message", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usageText) }

	var (
		showVersion = fs.Bool("version", false, "打印版本并退出")
		dryRun      = fs.Bool("dry-run", false, "只打印将要发送的内容，不实际发送")
		quiet       = fs.Bool("quiet", false, "不打印推送结果")
		timeout     = fs.Duration("timeout", 10*time.Second, "单次推送的超时时间")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Printf("message %s\n", version)
		return 0
	}

	argv := fs.Args()
	if len(argv) == 0 {
		fs.Usage()
		return 2
	}

	res := execute(argv)
	msg := notify.Message{
		Command:  joinCommand(argv),
		Host:     hostname(),
		Start:    res.start,
		End:      res.end,
		Duration: res.end.Sub(res.start),
		ExitCode: res.code,
		Signal:   res.signal,
		Note:     os.Getenv("MESSAGE_BODY"),
	}

	endpoints, err := notify.ParseRobots(os.Getenv("MESSAGE_ROBOT"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "message: MESSAGE_ROBOT 解析失败，跳过推送: %v\n", err)
		return res.code
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(os.Stderr, "message: 未设置 MESSAGE_ROBOT，跳过推送")
		return res.code
	}
	if *dryRun {
		printDryRun(endpoints, msg)
		return res.code
	}

	sendAll(endpoints, msg, *timeout, *quiet)
	return res.code
}

type execResult struct {
	start  time.Time
	end    time.Time
	code   int
	signal string
}

// execute runs the command with inherited stdio, so its output streams straight
// to the terminal and stdout/stderr stay pipeable.
func execute(argv []string) execResult {
	res := execResult{}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	res.start = time.Now()
	if err := cmd.Start(); err != nil {
		res.end = time.Now()
		fmt.Fprintf(os.Stderr, "message: 无法启动 %q: %v\n", argv[0], err)
		res.code = 127
		return res
	}

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	// The child usually sits in the same process group and gets Ctrl-C on its
	// own; forwarding covers the cases where it does not (systemd, setsid, ...).
	var forwarded atomic.Bool
	go func() {
		for s := range sigCh {
			if cmd.Process == nil {
				continue
			}
			_ = cmd.Process.Signal(s)
			if forwarded.Swap(true) {
				// Second signal: stop being polite, otherwise a stubborn child
				// keeps the wrapper around forever.
				_ = cmd.Process.Kill()
			}
		}
	}()

	waitErr := cmd.Wait()
	res.end = time.Now()
	res.code, res.signal = exitStatus(waitErr, cmd.ProcessState)
	return res
}

func exitStatus(err error, ps *os.ProcessState) (int, string) {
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

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return ""
	}
	return h
}

// joinCommand renders argv as a copy-pasteable shell command line: arguments
// that are not obviously safe get single-quoted.
func joinCommand(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = shellQuote(a)
	}
	return strings.Join(parts, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("_@%+=:,./-", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sendAll(endpoints []notify.Endpoint, msg notify.Message, timeout time.Duration, quiet bool) {
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []string
	)
	for _, ep := range endpoints {
		wg.Add(1)
		go func(ep notify.Endpoint) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()

			if err := ep.Send(ctx, msg); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Sprintf("%s(%s): %v", ep.Name(), ep.Redacted(), err))
				mu.Unlock()
				return
			}
			if !quiet {
				fmt.Fprintf(os.Stderr, "message: 已推送 %s\n", ep.Name())
			}
		}(ep)
	}
	wg.Wait()

	sort.Strings(errs)
	for _, e := range errs {
		fmt.Fprintf(os.Stderr, "message: 推送失败 %s\n", e)
	}
}

func printDryRun(endpoints []notify.Endpoint, msg notify.Message) {
	fmt.Fprintf(os.Stderr, "message: dry-run，以下内容不会真正发送\n")
	for i, ep := range endpoints {
		if i > 0 {
			fmt.Fprintln(os.Stderr)
		}
		fmt.Fprintf(os.Stderr, "===== %s 纯文本 =====\n%s\n", ep.Name(), msg.Text())
		if ep.Kind == notify.KindWeCom || ep.Kind == notify.KindFeishu {
			fmt.Fprintf(os.Stderr, "\n----- %s markdown -----\n%s\n", ep.Name(), msg.Markdown())
		}
	}
}
