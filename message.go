// Package message runs a command and reports its outcome to WeCom (企业微信)
// and/or Feishu (飞书) group robots once the command finishes.
//
// It is meant to be used exactly like time(1):
//
//	MESSAGE_ROBOT=wecom:abc,feishu:def message -- make -j8
//
// The package is also importable, so other Go programs can embed the same
// behaviour:
//
//	res := message.Execute([]string{"make", "-j8"})   // run and measure only
//	msg := message.Report(res, "每日构建")             // build the payload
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
		fmt.Fprintf(stderr, "message: MESSAGE_ROBOT 解析失败，跳过推送: %v\n", err)
		return res.ExitCode
	}
	if len(endpoints) == 0 {
		fmt.Fprintln(stderr, "message: 未设置 MESSAGE_ROBOT，跳过推送")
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
			fmt.Fprintf(stderr, "message: 已推送 %s\n", ep.Name())
		}
	}
	sort.Strings(failures)
	for _, f := range failures {
		fmt.Fprintf(stderr, "message: 推送失败 %s\n", f)
	}
	return res.ExitCode
}
