# message

English | [简体中文](README.zh-CN.md)

`message` is a small Go tool: put it in front of a command like `time(1)`, and when the command finishes it pushes the result to **WeCom** and/or **Feishu** group robots.

```console
$ MESSAGE_ROBOT=wecom:<key>,feishu:<token> message -- make -j8
```

The command's output passes straight through to the terminal (stdout/stderr are not captured), and `message`'s exit code is exactly the wrapped command's, so it drops into scripts, CI and crontab without changing existing logic.

## Features

- Pushes once the command finishes: command line, start/finish time, duration, exit code, host name, extra note
- WeCom (markdown message with a red/green header) and Feishu (interactive card, automatically falling back to plain text when cards are disabled)
- **Zero third-party dependencies** at runtime, a single static binary
- Cross-compiled for Linux / macOS / Windows × amd64 / arm64 (a tag triggers GitHub Actions to build the release)
- A failed delivery only prints to stderr and never changes the command's exit code
- The layer is importable as a Go library (`message.Execute` / `Report` / `SendAll` / `notify.ParseRobots`), or piece by piece

## Documentation

- [docs/README.md](docs/README.md) — documentation index
- [Requirements](docs/01-requirements.md): background, requirement breakdown, scope, acceptance criteria
- [Design](docs/02-design.md): execution flow, key trade-offs, rendering and protocols, exit codes, edge cases
- [Architecture](docs/03-architecture.md): components and layers, data model, sequences, error and security model, release process, extension points

The English documents are the primary text; a Simplified Chinese mirror lives in [`docs/zh-CN/`](docs/zh-CN/README.md).

## Install

### Download a binary

Download the archive for your platform from [Releases](https://github.com/taylor840326/message/releases), extract it and put the binary on your `PATH`:

```console
$ tar -xzf message-v0.2.0-linux-amd64.tar.gz
$ sudo install -m 0755 message-v0.2.0-linux-amd64 /usr/local/bin/message
```

### From source

```console
$ go install github.com/taylor840326/message/cmd/message@latest
```

## Usage

```console
message [options] -- <command> [args...]
message [options] <command> [args...]
```

`message` parses its own options, and everything after the first non-option argument (or after `--`) is handed to the child process unchanged. Flags that share a name with `message`'s own options are therefore never swallowed:

```console
$ message -- ls --version   # --version belongs to ls
```

Options:

| Option | Description |
| --- | --- |
| `-dry-run` | Print the payloads instead of sending them |
| `-quiet` | Do not print successful deliveries |
| `-timeout 10s` | Timeout for each delivery |
| `-version` | Print the version and exit |

### Environment variables

| Variable | Description |
| --- | --- |
| `MESSAGE_ROBOT` | **Required.** Robot credentials, formats below. When unset the command still runs, nothing is pushed |
| `MESSAGE_BODY` | Extra note, rendered on the last line; left empty when unset |

`MESSAGE_ROBOT` accepts the following shapes; multiple channels are separated by commas and delivered concurrently:

```console
# 1) channel:token (recommended)
MESSAGE_ROBOT=wecom:<wecom-key>,feishu:<feishu-token>

# 2) key=value pairs separated by semicolons
MESSAGE_ROBOT="wecom=<key>;feishu=<token>"

# 3) JSON
MESSAGE_ROBOT='{"wecom":"<key>","feishu":"<token>"}'

# 4) a full webhook URL (useful behind a gateway or proxy)
MESSAGE_ROBOT="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>"
MESSAGE_ROBOT="https://open.feishu.cn/open-apis/bot/v2/hook/<token>"
```

Channel prefixes accept `wecom` / `wx` / `qywx` / `企业微信` and `feishu` / `lark` / `fs` / `飞书`. A bare token without a prefix is rejected on purpose: guessing the vendor could deliver to the wrong robot.

### Rendered notification

```
✅ Command completed
Command: `make -j8`
Started: 2026-12-14 12:00:00 +0800
Finished: 2026-12-14 12:03:20 +0800
Duration: 3m20s
Exit code: 0
Host: builder-01
Note: nightly build
```

When the command fails the title becomes `❌ Command failed (exit code N)` and the Feishu card header turns red; when the command is killed by a signal the title is `⚠️ Command interrupted (signal: killed)`.

### Exit codes

| Situation | Exit code |
| --- | --- |
| Command succeeded | `0` |
| Command failed | The command's own exit code |
| Command killed by a signal | `128 + signal` (SIGKILL → `137`) |
| Command cannot start (missing, not executable) | `127` |
| `message` usage error | `2` |
| Delivery failed | Unchanged; only a stderr line |

### Preview before sending

```console
$ MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="nightly build" message -dry-run -- sh -c 'echo hi; sleep 1'
```

## Using it as a library

The repository is a plain Go module; both the root package `message` and `notify` are importable (nothing lives under `internal/`):

```go
import (
    "log"
    "os"
    "time"

    "github.com/taylor840326/message"
    "github.com/taylor840326/message/notify"
)

func main() {
    endpoints, err := notify.ParseRobots(os.Getenv("MESSAGE_ROBOT"))
    if err != nil {
        log.Fatal(err)
    }

    // One call: run the command and push the result.
    res, errs := message.Notify([]string{"make", "-j8"}, endpoints, "nightly build", 10*time.Second)
    for _, err := range errs {
        log.Println("push failed:", err)
    }
    os.Exit(res.ExitCode)
}
```

Each layer is also usable on its own:

| API | Purpose |
| --- | --- |
| `message.Execute(argv)` / `ExecuteWith(...)` | Run and measure only; returns a `Result` (exit code, signal, start/end) |
| `message.Report(res, note)` | Convert a `Result` into a `notify.Message` |
| `message.SendAll(endpoints, msg, timeout)` | Deliver concurrently to any number of channels; errors are index-aligned |
| `message.JoinCommand(argv)` | Rebuild a copy-pasteable command line |
| `message.Main(args, stdin, stdout, stderr)` | The full CLI behaviour, returning the exit code |

The `notify` package exposes `ParseRobots`, `Message.Text/Markdown/CardBody` and `Endpoint.Send`; see [docs/02-design.md](docs/02-design.md) §11.

## Creating the robots

- WeCom: group chat → `...` in the top-right corner → Group Robot → Add → copy the `key` from the webhook URL.
- Feishu: group settings → Bots → Add Custom Bot → copy the last segment of the webhook URL (everything after `https://open.feishu.cn/open-apis/bot/v2/hook/`). If the bot enables signature verification, note that this tool does not sign requests: disable the signature in the bot settings, or use a custom bot that does not require it.

## Local development

```console
$ make check   # gofmt + go vet + go test
$ make build   # builds bin/message (target ./cmd/message)
$ make dist    # cross-compiles the six platforms into dist/
```

## Release

Pushing a tag triggers GitHub Actions to build and create the Release:

```console
$ git tag v0.2.0
$ git push origin v0.2.0
```

Artifacts: `message-v0.2.0-{linux,darwin,windows}-{amd64,arm64}` (`.tar.gz` except Windows `.zip`) plus `checksums.txt`.

## Language

English is the default for the README, the CLI output, log lines, code comments and commit messages. The Chinese translation lives in [README.zh-CN.md](README.zh-CN.md), and the Chinese documentation mirror in [`docs/zh-CN/`](docs/zh-CN/README.md). GitHub renders Markdown statically, so a JavaScript redirect cannot detect the browser language; the language bar at the top of the file is the switch that always works.

## License

[MIT](LICENSE)
