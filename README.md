# message

English | [简体中文](README.zh-CN.md)

`message` is a small Go tool: put it in front of a command like `time(1)`, and when the command finishes it pushes the result to **WeCom**, **Feishu**, **DingTalk**, **Slack** and/or **Discord** group robots / webhooks.

```console
$ MESSAGE_ROBOT=wecom:<key>,feishu:<token> message -- make -j8
$ MESSAGE_ROBOT=dingtalk:<token>:<secret>,slack:<webhook-url>,discord:<webhook-url> message -- make -j8
```

The command's output passes straight through to the terminal and is also captured: once the command finishes, the tails of its stdout and stderr are pushed inside the notification, with the whole message capped at 4096 UTF-8 bytes. `message`'s exit code is exactly the wrapped command's, so it drops into scripts, CI and crontab without changing existing logic.

## Features

- Pushes once the command finishes: command line, start/finish time, duration, exit code, host name, extra note
- Captures stdout and stderr by default (ANSI escapes stripped from the captured copy) and renders non-empty streams as separate labelled code blocks in the notification; the whole message is kept within 4096 UTF-8 bytes with tail truncation
- WeCom (markdown message with a red/green header), Feishu (interactive card, automatically falling back to plain text when cards are disabled), DingTalk (markdown message, optional HMAC-SHA256 signing), Slack (incoming webhook, mrkdwn) and Discord (channel webhook, coloured embed)
- **Zero third-party dependencies** at runtime, a single static binary
- Cross-compiled for Linux / macOS / Windows × amd64 / arm64 (a tag triggers GitHub Actions to build the release)
- A failed delivery only prints to stderr and never changes the command's exit code
- The layer is importable as a Go library (`message.Execute` / `Report` / `SendAll` / `notify.ParseRobots`), or piece by piece
- Tracks every command it starts in a local job registry: `message -ps` lists running/finished jobs, `message -status <id>` shows details, `message -kill <id>` stops a running background job
- Background mode: `message -d -- cmd` detaches the command, writes its output to a per-job log, and still sends the same notification
- Send a file directly: `message -file <path>` uploads a local file to every configured robot (WeCom and Discord natively; other channels are skipped with an explicit error) and exits
- @-mention reminders configured entirely in `MESSAGE_ROBOT` via a `@target` channel prefix (no new flag)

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
message -d [options] -- <command> [args...]
message [options] -file <path>
message -ps
message -status <job-id>
message -kill <job-id>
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
| `-d` | Run the command in a detached background worker and return immediately |
| `-ps` | List jobs started by `message` (foreground and background) |
| `-status <id>` | Show one job by id (the PID shown by `-ps`) |
| `-kill <id>` | Send SIGTERM to a running background job (started with `-d`) and its process group; on Windows the process tree is force-terminated |
| `-file <path>` | Upload a local file to the configured robots and exit. Does not run a command; WeCom and Discord upload directly, other channels are skipped with an explicit error |

### Environment variables

| Variable | Description |
| --- | --- |
| `MESSAGE_ROBOT` | **Required.** Robot credentials, formats below. When unset the command still runs, nothing is pushed |
| `MESSAGE_BODY` | Text shown after `Note:` in the footer at the very bottom of the message (after stdout/stderr), rendered as small muted text. When unset or blank it defaults to `This message was sent by message (https://github.com/taylor840326/message).` |
| `MESSAGE_STATE_DIR` | Directory for job records and daemon logs (default `~/.message`) |

`MESSAGE_ROBOT` accepts the following shapes; multiple channels are separated by commas and delivered concurrently:

```console
# 1) channel:token (recommended)
MESSAGE_ROBOT=wecom:<wecom-key>,feishu:<feishu-token>,dingtalk:<token>:<secret>,slack:<slack-webhook-url>,discord:<discord-webhook-url>

# 2) key=value pairs separated by semicolons
MESSAGE_ROBOT="wecom=<key>;feishu=<token>"

# 3) JSON
MESSAGE_ROBOT='{"wecom":"<key>","feishu":"<token>"}'

# 4) a full webhook URL (useful behind a gateway or proxy)
MESSAGE_ROBOT="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>"
MESSAGE_ROBOT="https://open.feishu.cn/open-apis/bot/v2/hook/<token>"
MESSAGE_ROBOT="https://oapi.dingtalk.com/robot/send?access_token=<token>"
MESSAGE_ROBOT="https://hooks.slack.com/services/T000/B000/XXXX"
MESSAGE_ROBOT="https://discord.com/api/webhooks/<id>/<token>"
```

Channel prefixes accept `wecom` / `wx` / `qywx` / `企业微信`, `feishu` / `lark` / `fs` / `飞书`, `dingtalk` / `ding` / `钉钉`, `slack`, `discord`. Slack and Discord require a full webhook URL (`slack:<url>`, `discord:<url>`, or the bare URL which is auto-detected). DingTalk accepts `<access-token>`, `<access-token>:<sign-secret>`, a full webhook URL, or `<full webhook URL>|<sign-secret>`; the optional signing secret enables the HMAC-SHA256 `timestamp`+`sign` query parameters. A bare token without a prefix is rejected on purpose: guessing the vendor could deliver to the wrong robot.

### @-mention reminders

Add a reminder list to a channel prefix with `@<target>[+<target>]`; no new CLI parameter is needed:

```console
$ MESSAGE_ROBOT='wecom@alice+13800138000:<key>,feishu@ou_xxx:<token>,dingtalk@13800138000:<token>:<secret>,slack@U012AB3CD:<webhook-url>,discord@123456789012345678:<webhook-url>' message -- ./deploy.sh
$ MESSAGE_ROBOT='{"wecom@alice":"<key>"}' message -- make -j8
```

| Channel | Accepted targets | Where the mention goes |
| --- | --- | --- |
| WeCom | member userid, Chinese mobile number, `all` | after the markdown report, one extra short `text` message with `mentioned_list` / `mentioned_mobile_list` |
| Feishu | `open_id` / `user_id`, `all` | `<at id=...></at>` at the start of the card body (and `<at user_id="...">` in the text fallback) |
| DingTalk | mobile number, userId, `all` | `at.atMobiles` / `at.atUserIds` / `at.isAtAll` plus `@target` tokens in the markdown |
| Slack | user ID such as `U012AB3CD`, `here`, `channel`, `everyone`, `all` | `<@U012AB3CD>` / `<!here>` / `<!channel>` at the start of the message |
| Discord | numeric user ID, `&roleID`, `here`, `everyone`, `all` | `content` with `<@ID>` / `<@&ID>` / `@here` plus `allowed_mentions` |

Mentions are attached to command-completion notifications (foreground and `-d`) only; `-file` ignores them. Invalid targets (for example a Slack username instead of a user ID) are rejected when `MESSAGE_ROBOT` is parsed, and `-dry-run` prints the mention list for each channel.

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

The `Note:` footer is always the last block and uses each channel's native small/muted style: WeCom gray comment font (`<font color="comment">`), a Feishu card `note` element, a Slack `context` block, a Discord embed footer, and a DingTalk quote. When `MESSAGE_BODY` is unset or blank, the default English footer text is shown instead.

When the command fails the title becomes `❌ Command failed (exit code N)` and the Feishu card header turns red; when the command is killed by a signal the title is `⚠️ Command interrupted (signal: killed)`. Slack uses its mrkdwn dialect (`*bold*`, inline-code command); Discord renders a coloured embed (green success / orange interrupted / red failure).

### Captured output

The command's stdout and stderr are streamed to the terminal unchanged and also captured for the notification. ANSI escape sequences are stripped from the captured copy; non-empty streams appear before the trailing `Note:` footer as separate code blocks:

````
stdout:
```
make: building...
...
```
stderr:
```
warning: ...
```
````

The whole report is capped at **4096 UTF-8 bytes** — the strictest single-message limit among the five channels (WeCom markdown). When the output is longer, the tail is kept with a `… [truncated]` marker, and `Command` / `Host` / `Note` are trimmed as needed so the message never exceeds the limit. Capture is always on and needs no flag; at most the last 64 KiB of each stream is held in memory. Because stdout/stderr go through pipes, programs that check for a TTY may disable colours or change buffering, and the terminal copy is streamed without rewriting.

### Exit codes

| Situation | Exit code |
| --- | --- |
| Command succeeded | `0` |
| Command failed | The command's own exit code |
| Command killed by a signal | `128 + signal` (SIGKILL → `137`) |
| Command cannot start (missing, not executable) | `127` |
| `message` usage error | `2` |
| Delivery failed | Unchanged; only a stderr line |
| `-d` background job started | `0` (parent returns as soon as the worker is spawned) |
| `-d` background job failed to spawn | `1` |
| `-ps` / `-status` failed or unknown job | `1` |
| `-kill` unknown job, non-running job, foreground job, or kill failure | `1` |
| `-file` delivered to at least one supporting channel with no supporting-channel failure | `0` |
| `-file` failed (a supporting channel failed, or no configured channel supports files) | `1` |

### Preview before sending

```console
$ MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="nightly build" message -dry-run -- sh -c 'echo hi; sleep 1'
```

### Background mode and job tracking

Use `-d` to run a non-interactive command in the background; the worker keeps the same options, rendering and delivery, while its stdout/stderr go to a per-job log file:

```console
$ MESSAGE_ROBOT=wecom:<key>,feishu:<token> message -d -- ./nightly.sh
message: started in background
  job: 83142
  log: /home/me/.message/logs/daemon-1797411588961835000.log
```

The parent prints the job id (the worker's PID) and log path and exits `0` immediately. The job's exit code and notification result are recorded in the job record and the log, not in the parent's exit code.

Every command started by `message`, foreground or background, is recorded under `~/.message/jobs/` (override with `MESSAGE_STATE_DIR`). Inspect them with:

```console
$ message -ps
PID    STATUS     EXIT  ELAPSED  COMMAND             LOG
83168  completed  0     0s       sh -c 'echo fg'     -
83142  running    -     1s       ./nightly.sh        /home/me/.message/logs/daemon-1797411588961835000.log

$ message -status 83142
```

A running record whose process has disappeared is shown as `stale`. Tracking covers only jobs started by `message` (not arbitrary OS processes), and daemon logs are not rotated — remove old files under `<state>/logs/` manually.

Stop a running background job with `-kill <id>` (the job id shown by `-ps`):

```console
$ message -kill 83142
message: sent termination signal to job 83142
```

On Unix the whole process group of the background worker receives SIGTERM, so the wrapped command and its children stop together while the worker still records the interrupted result and sends the normal notification. Foreground jobs and jobs that are already finished are rejected; `-kill` exits `1` for an unknown id, a non-running job or a kill failure.

### Sending a file

Use `-file <path>` to send a local file to every robot configured in `MESSAGE_ROBOT`; it is a file-only mode and does not run a command:

```console
$ MESSAGE_ROBOT=wecom:<key>,discord:<webhook-url> message -file ./report.pdf
message: delivered file report.pdf to WeCom
message: delivered file report.pdf to Discord
```

| Channel | Direct webhook file upload | Behaviour with `-file` |
| --- | --- | --- |
| WeCom | Yes (`upload_media` then `msgtype=file`) | Uploads the file (up to 20 MiB), then posts the media_id |
| Discord | Yes (multipart `files[0]` + `payload_json`) | Uploads the file to the channel webhook |
| Feishu | No (requires a bot token / drive APIs, not an incoming webhook) | Skipped; prints an explicit `file delivery skipped ... not supported` error |
| DingTalk | No (requires the robot's media upload credential, not available from the webhook alone) | Skipped with an explicit error |
| Slack | No (webhook incoming messages cannot attach files; bots need `files.upload`) | Skipped with an explicit error |

- The file must be a regular file (missing path / directory exits `1`).
- `-file` cannot be combined with `-d`, `-ps`, `-status`, `-kill` or command arguments (exit `2`).
- `-dry-run` prints, for each channel, `===== <Channel> file =====` with the file name and size (or `(unsupported)` plus the reason), forcing WeCom/Discord to be supported in the preview; nothing is uploaded.
- `-quiet` suppresses the per-channel delivered lines; `-timeout` applies per channel; failures and skipped channels are always printed to stderr.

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
| `message.Execute(argv)` / `ExecuteWith(...)` | Run and measure; returns a `Result` (exit code, signal, start/end, captured stdout/stderr) |
| `message.Report(res, note)` | Convert a `Result` into a `notify.Message` |
| `message.SendAll(endpoints, msg, timeout)` | Deliver concurrently to any number of channels; errors are index-aligned |
| `message.SendFiles(endpoints, file, timeout)` | Upload a `notify.File` concurrently; one error per endpoint, index-aligned |
| `message.PrintFileDryRun(w, endpoints, file)` | Render what `-file -dry-run` would send |
| `message.JoinCommand(argv)` | Rebuild a copy-pasteable command line |
| `message.Main(args, stdin, stdout, stderr)` | The full CLI behaviour, returning the exit code |

The `notify` package exposes `ParseRobots`, `Message.Text/Markdown/CardBody`, `Endpoint.Send` and `Endpoint.SendFile` (plus `SupportsFile` / `FileSupportError`); see [docs/02-design.md](docs/02-design.md) §11.

## Creating the robots

- WeCom: group chat → `...` in the top-right corner → Group Robot → Add → copy the `key` from the webhook URL.
- Feishu: group settings → Bots → Add Custom Bot → copy the last segment of the webhook URL (everything after `https://open.feishu.cn/open-apis/bot/v2/hook/`). If the bot enables signature verification, note that this tool does not sign requests: disable the signature in the bot settings, or use a custom bot that does not require it.
- DingTalk: group settings → Group Robot → Add → copy the webhook URL (and the signing secret if you enable "signature" security; keyword or IP security needs no extra configuration in `message`). Use `dingtalk:<access-token>:<sign-secret>` or `<url>|<sign-secret>` to enable signing.
- Slack: create an Incoming Webhook for the channel (Slack app → Incoming Webhooks → Add New Webhook to Workspace) and use the full URL with the `slack:` prefix or bare.
- Discord: channel settings → Integrations → Webhooks → Create Webhook, copy the webhook URL and use it with the `discord:` prefix or bare.

All channels are pure outbound HTTP POST notifications: `message` does not run a bot, receive callbacks or accept interactive commands.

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
