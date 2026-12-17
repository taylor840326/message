English | [简体中文](zh-CN/02-design.md)

# 02 · Implementation

This document answers "why is it implemented this way": the flow, key trade-offs, rendering and protocol details, and edge cases. For code locations see [03-architecture.md](03-architecture.md).

## 1. Overall flow

```
message [options] -- <command> [args...]
   │
   ├─1─ message.Main: parse our own options (up to the first non-option arg/`--`), the remaining argv goes to the child
   │
   ├─2─ message.ExecuteWith: exec the child with os.Pipe stdio; goroutines tee stdout/stderr to the caller's writers and to a tail capture (ANSI stripped)
   │       └─ also watches SIGINT/SIGTERM, forwarding them to the child; a second signal goes straight to SIGKILL
   │
   ├─3─ Result: wait for completion, compute the exit code: normal exit→ExitCode; killed by a signal→128+signal; start failure→127
   │
   ├─4─ message.Report → notify.Message: command line, start/finish time, duration, exit code, hostname, note
   │
   ├─5─ notify.ParseRobots: parse MESSAGE_ROBOT → []Endpoint (0 endpoints → silently skip)
   │
   └─6─ message.SendAll: push to each channel concurrently (independent timeouts), failures only go to stderr → finally exit with the child's exit code
```

Key point: **step 3 precedes step 6, and step 6 never affects the return value**. This way, whether or not the push succeeds, `message` is equivalent to "running that command directly" as far as the calling script is concerned.

All six steps are exported public functions (see §11); the CLI merely strings them together. Library callers can take just one segment — for example use only `Execute` for timing, or embed only `SendAll` in their own pipeline.

## 2. Key decisions and trade-offs

| # | Decision | Alternative | Why |
| --- | --- | --- | --- |
| D1 | A standalone Go binary, `message -- cmd` | shell function / `trap` wrapper | Cross-platform (Windows has no bash trap), distributable, no need for users to change their shell config; Go cross-compiles for 6 platforms at zero cost |
| D2 | Stdio goes through **pipes + tee** (R18) | inherit stdio directly (the v0.1–v0.7 behaviour) | R18 needs the command's stdout/stderr attached to the notification; pipes are cross-platform and zero-dependency. Trade-off: programs that inspect `isatty` may disable colours or change buffering; the terminal copy is still streamed byte-for-byte and the captured copy strips ANSI. A PTY/ConPTY would preserve `isatty` but is much more complex and merges stdout/stderr |
| D3 | Determine `Signaled()` via `ps.Sys().(syscall.WaitStatus)` for the exit code | just use `ee.ExitCode()` | `ExitCode()` returns -1 for "killed by a signal", cannot distinguish SIGKILL/SIGTERM, and has no 137/143 semantics; `WaitStatus` gives the real signal |
| D4 | Signal forwarding: forward SIGINT/SIGTERM to the child; a **second** signal goes straight to `Kill()` | forward without escalation / don't forward | The child usually receives Ctrl-C anyway within the same process group, but forwarding covers systemd, setsid and similar cases; escalating to SIGKILL prevents "the child ignores TERM so the wrapper hangs forever" |
| D5 | Multi-channel routing via goroutine + WaitGroup concurrency | sequential sending | The two group robots are unrelated; serial sending would double the total time; one slow/hung channel does not hold up the other |
| D6 | Each channel gets its own `context.WithTimeout` (default 10s) | one global timeout | One stuck channel must not eat another channel's budget; `http.Client` adds a separate 20s backstop |
| D7 | Push errors are aggregated, sorted and printed, without aborting | return on the first error | Users need to see "which channel, what reason" in one go; a stable log order makes comparison easy |
| D8 | Feishu: interactive card first, fall back to plain text on failure | card only / text only | Cards are far more readable than plain text; but some custom robots lack card permission (returning `code != 0`), and the fallback guarantees the message is not lost |
| D9 | `MESSAGE_ROBOT` supports four forms; a **bare token is a hard error** | only one form / guess the channel from a bare token | The four forms cover environment variables, `docker -e`, JSON configs and pasting a whole webhook; a bare token cannot determine the channel, and guessing wrong would "silently send to the wrong robot" — better to error |
| D10 | **Zero third-party dependencies at runtime** | use cobra / urfave-cli / a logging library | Fewer dependencies are easier to audit and easier to cross-compile (`CGO_ENABLED=0` static); this tool's needs are fully covered by the standard library's `flag` + `net/http` + `os/exec` |
| D11 | Use our own `flag.FlagSet`, stopping at the first non-option argument | fully parse every argument starting with `-` | Otherwise `message -- ls --version` would swallow `--version` as its own option (requirement I7) |
| D12 | Version injected via `-ldflags -X github.com/taylor840326/message.Version` | read git at runtime / generate version.go | Compile-time injection is zero-cost and reproducible; under `go run` it naturally falls back to `dev`; the version variable must be an **exported** package-level variable, otherwise external modules cannot override it at build time |
| D13 | The token is only ever assembled into a URL in memory, and every error path goes through `redactURL` | print errors verbatim | `*url.Error` splices the complete webhook (including the token) into the error string; once that reaches a log it is a credential leak (requirement I6) |
| D14 | Standard Go layout: entry point in `cmd/message/`, core logic in the root package `message` | a single-file `main.go` | By convention `cmd/*` only does process wiring (`os.Exit(run(...))`), leaving business logic in an importable package; a single-file main can neither be reused nor imported by other projects (requirements R9/R10) |
| D15 | `notify` moves from `internal/notify` to the public package `notify` | keep `internal/` | `internal/` is a language-level import ban, in direct conflict with "every function callable from outside"; moreover `notify.Endpoint` / `notify.Message` appear in the signatures of `SendAll`, `Notify` and `Main`, so making them public is the only self-consistent choice |
| D16 | Library functions accept explicit stdio (`io.Reader`/`io.Writer`) and return a `Result` | read/write `os.Stdout` directly | Lets callers and tests inject buffers; the CLI still passes `os.Stdin/os.Stdout/os.Stderr`, so terminal behaviour is unchanged (D2 is not broken) |

## 3. Argument parsing

```console
message [options] <command> [args...]
message [options] -- <command> [args...]
message [options] -file <path>
```

- `flag.FlagSet` stops parsing at the first non-option argument; everything after it (including `-x`) belongs to the child command;
- `--` is the explicit separator, for the case where the child's first argument should itself start with `-`;
- no command given, or an unknown option → print usage, exit code `2`;
- `-h` / `--help` → print usage, exit code `0`.

| Option | Default | Description |
| --- | --- | --- |
| `-dry-run` | false | Print what would be sent; do not send |
| `-quiet` | false | Suppress the "pushed xx" success message |
| `-timeout` | `10s` | Push timeout per channel |
| `-version` | false | Print `message <version>` |
| `-d` | false | Run the command in a detached background worker and return immediately |
| `-ps` | false | List jobs started by `message` (foreground and background) |
| `-status` | "" | Show one job by ID (the PID shown by `-ps`) |
| `-kill` | "" | Send SIGTERM to a running background job started with `-d` and its process group; rejects foreground/finished/unknown jobs |
| `-file` | "" | Upload a local file to the configured robots and exit; cannot be combined with `-d`/`-ps`/`-status` or command arguments |

## 4. Executor

The responsibility boundary of `ExecuteWith(argv, stdin, stdout, stderr)`: **it only runs and measures, it does not judge success/failure semantics**; `Execute(argv)` is the shorthand that inherits `os.Stdin/Stdout/Stderr`.

- `exec.Command(argv[0], argv[1:]...)`, with stdin using the reader passed by the caller (nil falls back to `os.Stdin`); stdout/stderr are connected to `os.Pipe()` and a goroutine per stream copies the pipe to both the caller's writer and a `captureWriter` (64 KiB tail buffer + ANSI stripper); a 200ms drain grace after `Wait` lets the last bytes reach both sides;
- empty argv → `ExitCode=127` directly + `message: no command specified` (no panic);
- start failure (`ENOENT`, `EACCES`) → return `ExitCode=127` immediately, with `message: cannot start "x": ...` printed to stderr;
- after a successful start, `signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)`, and a goroutine forwards the signals to `cmd.Process`; `defer close(done)` guarantees the goroutine exits when the function returns (safe for a library to call repeatedly, no leak);
- an `atomic.Bool` records whether a signal has already been forwarded once; the second one goes straight to `Kill()`;
- once `cmd.Wait()` returns, the exit code is uniformly derived through `ExitStatus(err, ps)`; the outcome goes into a `Result` (command line, host, start/end times, exit code, signal, captured `Stdout` / `Stderr`).

## 5. Message model and rendering

The shape of a message is determined by `notify.Message`:

```go
type Message struct {
	Command  string        // command line (shell quoting already restored)
	Host     string        // hostname, empty if unavailable
	Start    time.Time
	End      time.Time
	Duration time.Duration // End - Start
	ExitCode int
	Signal   string        // non-empty means interrupted by a signal
	Note     string        // MESSAGE_BODY value after `Note:`; empty falls back to DefaultNote
	Stdout   string        // captured stdout (ANSI stripped), may be empty
	Stderr   string        // captured stderr (ANSI stripped), may be empty
}
```

### 5.1 Field order (identical across all renderings)

| Order | Label | Value source | Truncation |
| --- | --- | --- | --- |
| 1 | Command | `JoinCommand(argv)` | 2000 runes, newline→space, backtick→single quote |
| 2 | Started | `Start`, `2006-01-02 15:04:05 -0700` | — |
| 3 | Finished | `End` | — |
| 4 | Duration | `Duration`; under 1s as `123ms`, otherwise `1.234s`/`3m20s` | — |
| 5 | Exit code | `ExitCode` | — |
| 6 | Host | `Hostname()`; the whole line is omitted if empty | 200 runes |
| 7 | `stdout:` section | `Message.Stdout`; omitted when empty; rendered as a fenced code block | whole-message 4096-byte budget, tail kept |
| 8 | `stderr:` section | `Message.Stderr`; omitted when empty; rendered as a fenced code block | whole-message 4096-byte budget, tail kept |
| 9 | `Note:` footer | Always last, after stdout/stderr; `MESSAGE_BODY` trimmed, or `DefaultNote` when unset/blank | 2000 runes, whole-message 4096-byte budget |

### 5.2 All renderings

All text-like renderings go through `notify/render.go` (`Message.renderWith`): the whole report is capped at **4096 UTF-8 bytes**, the strictest single-message limit among the five channels (WeCom markdown). Existing `Command`/`Host` fields are trimmed first, then the remaining budget is shared between the `stdout` and `stderr` sections, with the `Note:` footer rendered last and included in the budget; long output keeps its tail with a `… [truncated]` marker. Code fences grow longer than any backtick run in the body. Discord applies the same budget to `len(content) + 1 + embedTextLen(embed)` (the embed footer is counted).

| Rendering | Used where | Characteristics |
| --- | --- | --- |
| `Text()` | `-dry-run` output, Feishu text fallback | Plain text, the title on the first line, then `Label: value`; Note footer as the last plain-text line |
| `Markdown()` | WeCom group robot (`msgtype=markdown`) | Bold title on the first line; fields as `> ` quote blocks; the command value wrapped in backticks; Note footer in gray `<font color="comment">` |
| `CardBody()` | Feishu interactive card `div.lark_md` | Bold labels; no backticks (lark_md has a different inline-code syntax); the card sends the Note footer as a separate `note` element at the bottom |
| `DingTalkMarkdown()` | DingTalk group robot (`msgtype=markdown`) | Markdown without gray-font support; Note footer rendered as a `> ` quote line |
| `SlackMarkdown()` / Slack blocks | Slack incoming webhook | Slack mrkdwn: bold title `*...*`, `*Label*: value`, command wrapped in backticks; payload includes section blocks and a trailing `context` block for the Note footer |
| `discordEmbed()` | Discord channel webhook | Embed with title, coloured status bar (green/orange/red) and one field per message field; Note footer uses the embed `footer`; values capped so the embed (plus any top-level mention `content`) fits the 4096-byte budget |

The title (`Title()`) has three states:

| State | Text | Feishu card header colour |
| --- | --- | --- |
| Success | `✅ Command completed` | green |
| Interrupted by a signal | `⚠️ Command interrupted (signal: killed)` | orange |
| Failure | `❌ Command failed (exit code 7)` | red |

Command-line quote restoration: an argument containing only `[A-Za-z0-9_@%+=:,./-]` is emitted verbatim; otherwise it is wrapped in single quotes with any inner `'` turned into `'\''`, and the empty string becomes `''`. This way what the group sees is a command line that can be **copied, pasted and re-run directly**.

## 6. Configuration parsing (`MESSAGE_ROBOT`)

```
wecom:<key>                         single channel
wecom:<key>,feishu:<token>          comma/semicolon/whitespace/newline separated, may be mixed
dingtalk:<token>[:<secret>]         DingTalk access token, optional signing secret
slack:<full-webhook-url>            Slack incoming webhook (full URL required)
discord:<full-webhook-url>          Discord channel webhook (full URL required)
dingtalk:<full-webhook-url>|<secret>  DingTalk full URL with signing secret
wecom=<key>;feishu=<token>          equals form
{"wecom":"<key>","feishu":"<token>"} JSON form (keys parsed in lexicographic order, deterministic result)
https://qyapi.weixin.qq.com/...?key=xxx    full URL (channel determined by host)
https://open.feishu.cn/.../hook/xxx        full URL
https://oapi.dingtalk.com/robot/send?access_token=xxx  full URL
https://hooks.slack.com/services/...      full URL
https://discord.com/api/webhooks/...      full URL
```

Rules:

1. Empty value → return an empty list (the caller silently skips pushing);
2. Channel aliases: `wecom|wx|wxwork|qywx|weixin|work|workwechat|企业微信`, `feishu|lark|fs|飞书`, `dingtalk|ding|钉钉`, `slack`, `discord`;
3. Bare token (no separator / no `://`) → error, **never guess the channel**;
4. Empty key → error;
5. Same channel + same key (case-insensitive) → deduplicated, to avoid sending two duplicate messages;
6. The URL form is decided by host: containing `weixin.qq.com`/`qyapi.weixin` → WeCom; containing `feishu`/`larksuite` → Feishu; containing `dingtalk.com` → DingTalk; suffix `slack.com` → Slack; `discord.com` / `discordapp.com` → Discord;
7. Slack/Discord keys must be full `http://`/`https://` URLs; a prefixed fragment such as `slack:abc` is rejected;
8. DingTalk key forms: `token`, `token:secret`, full webhook URL, or `fullURL|secret`; with a secret the request appends `timestamp` (Unix milliseconds) and `sign = base64(HMAC-SHA256(secret, timestamp + "\n" + secret))`.

## 7. Pushing

```
errs := SendAll(endpoints, msg, 10s)   // goroutine concurrency, independent WithTimeout per channel
for i, ep := range endpoints:
    errs[i] == nil → stderr: "message: pushed WeCom" (silent with -quiet)
    errs[i] != nil → collect "WeCom(WeCom:****): reason"
print all errors after sorting them as strings
```

`SendAll` returns a `[]error` **aligned by index** with `endpoints`; it does not print and does not decide the format — "which failure belongs to which channel, and how to report it" is up to the caller (for the CLI, `Main`), so library callers can take over logging themselves.

- WeCom: only HTTP status 200 with `errcode == 0` counts as success, otherwise `errcode/errmsg` is surfaced;
- Feishu: only `code == 0 && StatusCode == 0` counts as success; a card failure automatically sends one more `msg_type=text`, and only both failing is an error (the error message carries the failure reasons of both the card and the text);
- DingTalk: posts `msgtype=markdown` (title capped at 64 runes); only HTTP 200 with `errcode == 0` counts as success, otherwise `errcode/errmsg` is surfaced; signing is applied when the key carries a secret;
- Slack: posts `{"text": SlackMarkdown()}` to the Incoming Webhook URL; only HTTP 200 with body `ok` counts as success;
- Discord: posts `{"embeds":[discordEmbed()]}` to the channel webhook; any 2xx (usually 204) counts as success, otherwise JSON `code/message` is surfaced;
- the HTTP client has a 20s backstop and reads at most 1 MiB of response body;
- every error path goes through `redactURL`: `?key=****`, `/hook/****`; `*url.Error` is unwrapped by `unwrapURLError` (the outer string contains the complete URL).

## 8. Exit codes

| Scenario | Exit code | Source |
| --- | --- | --- |
| Command succeeds | `0` | `ExitCode` |
| Command fails | the command's exit code | `ExitCode` |
| Command killed by a signal | `128 + signal` | `WaitStatus.Signal()` |
| Command cannot start | `127` | `cmd.Start()` failure |
| `message` argument error / no command given | `2` | `flag` parse failure |
| `-h` | `0` | `flag.ErrHelp` |
| Invalid `MESSAGE_ROBOT` | the child's exit code | only prints the error, skips pushing |
| Push failure | the child's exit code | only prints the error |
| `-d` background job started | `0` | parent returns right after the worker is spawned |
| `-d` background job failed to spawn | `1` | error printed to stderr |
| `-ps` / `-status` success | `0` | table / detail printed |
| `-ps` / `-status` state read error, or unknown job id | `1` | error printed to stderr |
| `-kill` success (signal sent) | `0` | `message: sent termination signal to job <id>` |
| `-kill` unknown id, non-running job, foreground job, or kill failure | `1` | clear error printed to stderr |
| `-kill` with `-d`/`-ps`/`-status`/`-file` or command args | `2` | usage error printed to stderr |
| `-file` delivered (at least one supporting channel succeeded, no supporting channel failed) | `0` | `sendFileCommand` |
| `-file` failed (a supporting channel failed, or no configured channel supports files) | `1` | error printed to stderr |
| `-file` missing file / directory / unset `MESSAGE_ROBOT` | `1` | error printed to stderr |
| `-file` with `-d`/`-ps`/`-status`/`-kill` or command args | `2` | usage error printed to stderr |

## 9. Edge cases

| Case | Behaviour |
| --- | --- |
| Command output is huge | Streamed to the terminal and only the last 64 KiB per stream is buffered per capture; the notification keeps only what fits the 4096-byte budget (tail + truncation marker) |
| Command is an interactive TUI | stdout/stderr are pipes now, so programs that require a real terminal may behave differently; the terminal copy is streamed unchanged and the push happens after the command ends |
| User presses Ctrl-C | The child receives SIGINT; if it ignores it, the second Ctrl-C makes `message` send SIGKILL |
| The child calls `setpgid` and forms its own process group | The forwarding logic ensures it still receives the signal (this is the point of D4) |
| `MESSAGE_BODY` contains newlines | They enter the message as-is (multi-line note), truncated only when beyond 2000 runes |
| Command name contains spaces | Impossible: argv has already been split by the shell; `JoinCommand` only restores the display |
| Windows | The signal part degrades (there is no SIGTERM concept), while exit codes and exit capture work as usual; all three platforms share one code base |
| `-d` command is interactive | stdin is `/dev/null` and stdout/stderr go to the job log, so interactive prompts see EOF and TUIs do not render; use `-d` for non-interactive jobs |
| `-d` worker logs | Output is appended to a per-job log file and never rotated; remove old files under `<state>/logs/` manually |
| Job record whose process died | `-ps` / `-status` mark it `stale`; auto-restart and retry are out of scope |
| `-d` combined with `-ps` / `-status` | `-ps` / `-status` take precedence and print existing jobs; `-d` is ignored |
| `-file` with `-d` / `-ps` / `-status` / `-kill` / command args | Rejected with an explicit error and exit `2` (file mode is exclusive and cannot run a command) |
| `-kill` on a foreground job | Rejected: `message: job <id> is a foreground job; -kill only stops background jobs started with -d`, exit `1` |
| `-kill` on a finished or stale job | Rejected: `message: job <id> is not running (status: <status>)`, exit `1` |
| `-kill` on an unknown job | `message: job <id> not found`, exit `1` |
| `-file` on a missing path or a directory | Error on stderr and exit `1`; no network request |
| `-file` with unsupported channels | Feishu/DingTalk/Slack print `message: file delivery skipped <Channel>(<redacted>): ... not supported`, do not make requests, and do not count as delivered; a mixed configuration still succeeds if at least one supporting channel succeeds |
| `-file` for a WeCom file over 20 MiB | Rejected before upload with the 20 MiB limit error; considered a failure of that supporting channel |
| `-file -dry-run` | Prints the file name/size per supporting channel and the unsupported reason per other channel; no file content is read, no network request |
| Command output contains ANSI escapes / backticks / non-UTF-8 bytes | Terminal still receives the original bytes; captured copy strips complete ANSI sequences, preserves other text, converts invalid UTF-8 to U+FFFD when slicing, and protects code fences with a longer fence when backticks appear |
| Mention prefix plus long output | Slack/Feishu/DingTalk include mention tokens inside the 4096-byte render budget; Discord subtracts the top-level `content` length from its embed budget |

## 10. Test strategy

- `notify`: `httptest` stands up a fake webhook, asserting the request body (`msgtype`, markdown content, card header), the error-code branches, the Feishu card→text fallback (asserting two requests), DingTalk signing/timestamp/errcode, Slack `ok` assertion, Discord embed/2xx/error JSON, prefix parsing for all five channels, and that `Redacted` does not leak;
- root package `message`: `ExecuteWith`'s exit code/start failure/empty argv, `Report`'s field mapping, `SendAll`'s index alignment, `PrintDryRun`'s dual-channel rendering, the quoting cases of `JoinCommand/ShellQuote` (spaces, empty string, single quote, shell metacharacters);
- `cmd/message`: only tests the CLI wiring — `-version`, `-h`, no command, unknown option, arguments after `--` belonging to the child, exit-code passthrough, `-dry-run` output of the dual-channel rendering (buffers instead of real stdio, no network);
- captured output: `capture_test.go` covers ANSI stripping across writes, a stray ESC, the 64 KiB tail buffer and UTF-8-safe slicing; `exec_test.go` checks stdout/stderr are captured separately while the terminal writers still see the original bytes; `notify/render_test.go` covers code blocks, empty-stream omission, tail truncation, UTF-8 safety, fence escaping, the huge-prefix guard and all five channel payloads;
- CI runs `gofmt -l` + `go vet` + `go test -race`;
- end to end: `-dry-run` verifies rendering; real webhooks are for users to test themselves (the repository stores no token);
- importability: a temporary module `replace`s this repository, then after `go build` calls `Execute/Report/SendAll/notify.ParseRobots` (verifying that `internal/` is gone and the exported surface is sufficient);
- job kill: `cmd/message/main_test.go` builds the binary, starts `-d -dry-run -- sh -c 'echo kill-me; sleep 30; echo should-not-finish'`, waits for `kill-me` in the log, runs `-kill <id>`, and asserts `message: sent termination signal to job <id>`, the job record ends `failed` with signal `terminated` and exit code `143`, the worker process is gone, and the log has no output after the kill;
- job registry: `jobs_test.go` covers save/read/list round trip, invalid ids, missing records, empty state and stale detection (a dead PID from a short-lived `sh`);
- daemon mode: `cmd/message/main_test.go` builds the binary, runs `-d -dry-run -- sh -c 'echo daemon-hello; sleep 0.3; exit 5'`, asserts the parent returns immediately, the job record ends in `failed` with exit code `5`, the log contains the output and the dry-run payload, and `-ps` / `-status` report the job.
- file upload: `notify/file_test.go` covers the support matrix (WeCom/Discord yes; Feishu/DingTalk/Slack no), WeCom multipart `upload_media` + `msgtype=file` flow, upload `errcode` errors, the 20 MiB pre-upload rejection, Discord multipart `payload_json`/`files[0]` and error JSON, and missing/directory validation; `send_test.go` covers `SendFiles` index alignment and `PrintFileDryRun`; `cmd/message/main_test.go` covers `-file -dry-run`, unsupported-only failure, mixed WeCom+Slack delivery against `httptest`, missing file/directory, and rejected flag combinations.

## 11. Project layout and library extraction

### 11.1 Layout

```
message/
├── cmd/
│   └── message/
│       ├── main.go        # package main: main() → os.Exit(run(...)), run forwards to message.Main
│       └── main_test.go   # CLI-level tests (flag/help/--/exit code/dry-run)
├── message.go             # package message: Version, usageText, Main (CLI orchestration, -d/-ps/-status/-kill)
├── exec.go                # Result, Execute/ExecuteWith, ExitStatus, Hostname
├── capture.go             # OutputCaptureLimit, captureWriter, ansiStripper
├── shell.go               # JoinCommand, ShellQuote
├── send.go                # Report, SendAll, SendFiles, Notify, PrintDryRun, PrintFileDryRun
├── jobs.go                # Job registry: Job, StateDir, SaveJob/ReadJob/ListJobs, stale detection
├── proc_unix.go           # ProcessAlive via kill(pid, 0), terminateJob via SIGTERM to process group
├── proc_windows.go        # ProcessAlive via OpenProcess + GetExitCodeProcess, terminateJob via taskkill /T /F
├── daemon.go              # spawnDaemon, daemon child env markers
├── daemon_unix.go         # setsid process attribute
├── daemon_windows.go      # detached process group / hidden window attributes
├── capture_test.go        # Captured output / ANSI stripping tests
├── jobs_test.go           # Job registry unit tests
├── notify/                # public notification package: model/rendering/parsing/protocol (was internal/notify)
│   ├── notify.go           # model, ParseRobots, HTTP transport, redaction
│   ├── render.go           # unified 4096-byte renderer, output code blocks, field trimming
│   ├── render_test.go      # rendering and per-channel payload size tests
│   ├── wecom.go
│   ├── feishu.go
│   ├── dingtalk.go         # DingTalk markdown + optional HMAC-SHA256 signing
│   ├── slack.go            # Slack mrkdwn incoming webhook
│   ├── discord.go          # Discord embed channel webhook + multipart file upload
│   ├── file.go             # File, Endpoint.SendFile/SupportsFile/FileSupportError
│   ├── file_test.go        # file upload protocol/validation tests
│   └── notify_test.go
├── go.mod                 # module github.com/taylor840326/message
├── docs/
└── Makefile               # build/install/dist all point at ./cmd/message
```

Dependency direction: `cmd/message` → `message` → `notify`; none of them imports in the reverse direction. `notify` does not know how the command runs, `message` does not know how the message is sent, and `cmd` knows nothing — it just hands over the process.

### 11.2 Exported surface

| Function / type | Purpose | Typical use |
| --- | --- | --- |
| `Version` | version string, overridden by `-ldflags -X` | `message --version` |
| `Execute(argv)` / `ExecuteWith(argv, stdin, stdout, stderr)` | execute, time and capture stdout/stderr, returning a `Result` | just "run + duration + exit code + captured output" |
| `Result` (`Duration()`, `Succeeded()`, `Stdout`, `Stderr`) | the outcome of one execution, including captured output | custom judgement/persistence |
| `ExitStatus(err, ps)` | fold a `Wait` error into an exit code and signal name | reuse the folding when reusing your own execution logic |
| `Hostname()` | hostname (empty when unavailable) | assembling self-check info |
| `JoinCommand(argv)` / `ShellQuote(s)` | restore a directly pasteable shell command line | logs, alert text |
| `Report(res, note)` | `Result` → `notify.Message` | assembling the message |
| `SendAll(endpoints, msg, timeout)` | concurrent push, returning an index-aligned `[]error` | embed into your own alerting chain |
| `Notify(argv, endpoints, note, timeout)` | `Execute` + `Report` + `SendAll` in one step | the least-effort library usage |
| `PrintDryRun(w, endpoints, msg)` | render what would be sent | preview |
| `SendFiles(endpoints, file, timeout)` | concurrent file upload, returning an index-aligned `[]error` | send a file from a Go caller |
| `PrintFileDryRun(w, endpoints, file)` | render what `-file -dry-run` would send | preview file sending |
| `notify.File` | local file descriptor (`Path`, `Name`, `Size`) | passing a file to `Endpoint.SendFile` |
| `Endpoint.SendFile(ctx, file)` / `SupportsFile()` / `FileSupportError()` | upload a file over the endpoint's webhook; report whether the channel can upload | channel-specific file delivery |
| `Main(args, stdin, stdout, stderr)` | the complete CLI, returning an exit code | wrapping main yourself |
| `notify.ParseRobots(env)` | `MESSAGE_ROBOT` → `[]Endpoint` | reusing configuration parsing |

### 11.3 Why it is cut this way

- **`cmd/` only wires**: Go's convention is to put the process entry point in `cmd/<binary>`; this way the binary name, the `go install` path and the CI build path are naturally determined, while the `main` package itself cannot be imported.
- **`internal/` must be dropped**: the visibility restriction of `internal` is enforced by the compiler, and an external module importing it simply fails to compile — in direct conflict with R10. `notify.Endpoint` also appears in the signatures of `SendAll`/`Notify`/`Main`, so making it public is the only self-consistent option.
- **`Version` lives in the root package and is exported**: `-X` can only override an existing string variable and the path must match the package import path; putting it in `cmd/message` makes it unoverridable from outside, while in the root package the CLI and the library share the same value.
- **The library layer does not print**: `SendAll` returns errors instead of printing, and `PrintDryRun` takes an `io.Writer` — a library should not decide where the caller's logs go. The CLI's behaviour (stderr wording, sorting) stays entirely in `Main`, so the terminal output is identical before and after the refactor.
- **The release pipeline is untouched**: `Makefile` / `release.yml` only change the build path (`./cmd/message`) and the `-X` path; artifact names, the six-platform matrix and the checksum logic are all unchanged; v0.2.0 is re-cut (the previous tag and Release are replaced) so the English-first changes ship inside v0.2.0.

### 11.4 Language policy

- **Code and runtime text are English**: comments, log lines, debug output and every user-facing string — the field labels `Command`, `Started`, `Finished`, `Duration`, `Exit code`, `Host`, `Note`, the three titles (`✅ Command completed`, `⚠️ Command interrupted (signal: killed)`, `❌ Command failed (exit code 7)`), usage text and error messages — are English both in code and in `-dry-run` output.
- **The `notify` package keeps the Chinese aliases only as accepted input**: `ParseRobots` still understands `企业微信`, `飞书` and `钉钉` inside `MESSAGE_ROBOT` because existing credentials and CI variables may already use them; they are parsed input, never emitted output.
- **Docs are English-primary with a mirror**: `docs/` is the English primary and `docs/zh-CN/` mirrors it file by file, each page opening with a `English | [简体中文](zh-CN/...)` language line.
- **README is English with a language selector**: `README.md` is English and links to the Simplified Chinese `README.zh-CN.md`.
- **Commits are English**: git commit messages are written in English as well, matching the language of the code they describe.

## 12. Job tracking and background mode (R12/R13)

### 12.1 Job registry

`message` records every command it executes in a local state directory:

- `StateDir()`: `$MESSAGE_STATE_DIR`, or `~/.message` (falling back to `<tmp>/message` when the home directory is unavailable).
- Records live at `<state>/jobs/<pid>.json`; daemon logs live at `<state>/logs/daemon-<unixnano>.log`.
- `Job` fields: `id` (child PID as a string), `pid`, `command` (shell-quoted display), `start`, `end` (omitted until finish), `status` (`running` | `completed` | `failed` | `stale`), `exit_code` (pointer, omitted until finish), `signal`, `log_path` (daemon jobs only).
- Writes are atomic: JSON to a temp file in the same directory, then `rename`; directories are `0700`, files `0600`.
- Lifecycle: write a `running` record **before** `ExecuteWith`; after `Wait` returns, update it with `end`, `exit_code`, `signal` and `completed`/`failed`; the existing report/push flow then runs unchanged.
- Liveness: `ProcessAlive(pid)` uses `kill(pid, 0)` on Unix (nil or `EPERM` means alive) and `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION)` + `GetExitCodeProcess` (`STILL_ACTIVE`) on Windows. `ListJobs` / `-status` mark a `running` record whose process is gone as `stale`.
- `ListJobs` orders running jobs first, then by `start` descending; `-ps` renders a `text/tabwriter` table with `PID STATUS EXIT ELAPSED COMMAND LOG`; `-status <id>` prints the record fields with RFC 3339 timestamps.

### 12.2 Background mode (`-d`)

- `message -d [options] -- cmd ...` runs the same executable again with the message options rebuilt by `childArgsFor` (`-dry-run`, `-quiet`, `-timeout <d>`, `--`, original argv) and two environment markers: `_MESSAGE_DAEMON=1` and `_MESSAGE_LOG_PATH=<log>`.
- `spawnDaemon` creates the log file, sets stdin to the null device, points stdout/stderr at the log, starts the child with a detached process attribute (`setsid` on Unix; `CREATE_NEW_PROCESS_GROUP|DETACHED_PROCESS|CREATE_NO_WINDOW` + hidden window on Windows) and returns the child PID as job id. The parent prints the job id and log path and exits `0`; a spawn failure prints `message: cannot start in background: ...` and exits `1`.
- The worker detects the marker, uses `_MESSAGE_LOG_PATH` as the job's log path, and otherwise follows the exact foreground path: record → execute → record result → render → deliver (or dry-run). The worker's exit code is captured in the job record and job log, and its notification is identical to foreground.
- `-ps` / `-status` are handled before the daemon branch, so they never spawn a worker.

### 12.3 Trade-offs

- **PID as job id** keeps `-ps` and the log path human-readable with no extra files, at the cost of PID-reuse ambiguity on long-idle records (mitigated by the liveness check, not eliminated);
- **Re-exec instead of `fork`** keeps the implementation portable (no unsafe fork in a Go runtime) and guarantees the daemon inherits the same binary and option parsing;
- **Log file, no pipe** means the worker never blocks on a dead terminal and survives the parent exiting, but logs grow without rotation;
- **State directory override** (`MESSAGE_STATE_DIR`) keeps tests and multiple users isolated from the real home directory.

### 12.4 Killing background jobs (`-kill`, R17)

`message -kill <id>` reads the job record, refreshes stale state, and only accepts a `running` job that has a `LogPath` (i.e. started with `-d`). It then calls `terminateJob(job.PID)` and prints `message: sent termination signal to job <id>` without waiting for the job to finish:

- **Unix**: `syscall.Kill(-pid, syscall.SIGTERM)` signals the whole process group (background workers are session leaders via `setsid`), falling back to `kill(pid, SIGTERM)` on `ESRCH`. The wrapped command and its children stop together, avoiding orphaned grandchildren; the worker's own SIGTERM handler still runs because it is part of the group, so it records the interrupted result (`failed`, signal `terminated`, exit code `128+15`) and sends the normal notification.
- **Windows**: `taskkill /PID <pid> /T /F` force-terminates the worker and its child tree; the worker may not record a final state, in which case the job later shows up as `stale`.
- **Rejections**: unknown id (`not found`), non-running (`is not running (status: ...)`), and foreground jobs (`is a foreground job; -kill only stops background jobs started with -d`) all exit `1`; flag conflicts with `-d`/`-ps`/`-status`/`-file` or positional args are usage errors (exit `2`).

## 13. File sending (`-file`, R15)

### 13.1 Capability matrix

| Channel | Webhook file upload | Why |
| --- | --- | --- |
| WeCom | Yes | `upload_media?type=file` (multipart field `media`) returns a `media_id`; a second POST sends `{"msgtype":"file","file":{"media_id":...}}`. Files are limited to 20 MiB. |
| Discord | Yes | One multipart POST with `payload_json={}` and the file part `files[0]`; any 2xx succeeds, otherwise JSON `code`/`message` is surfaced. |
| Feishu | No | Incoming webhooks cannot upload files (the bot API / drive requires a tenant token). |
| DingTalk | No | Custom webhook robots cannot upload media without the robot's media credentials. |
| Slack | No | Incoming webhooks cannot attach files; file upload requires a bot token and `files.upload`. |

The matrix is deliberately encoded in `Endpoint.SupportsFile()` / `FileSupportError()`: adding a channel changes one switch and its sender file.

### 13.2 CLI behaviour

- `message -file <path>` is a file-only mode: it calls `sendFileCommand` after version handling and before `-ps`/`-status`; it never starts a command or registers a job.
- Validation: `os.Stat` must find a regular file (`message: cannot read file: ...` / `message: <path> is a directory`, exit `1`); `MESSAGE_ROBOT` must parse and be non-empty (exit `1`); `-d`/`-ps`/`-status` or any positional argument → usage error, exit `2`.
- `-dry-run`: `PrintFileDryRun` prints `===== <Channel> file =====` with `File: <name>` and `Size: <n> bytes` for supporting channels, and `===== <Channel> file (unsupported) =====` with the reason for the others; it does not open the file or make requests. If at least one configured channel supports files the exit code is `0`, otherwise `1`.
- Delivery: `SendFiles` calls `Endpoint.SendFile` for every endpoint concurrently, with an independent `-timeout` context each, and returns an index-aligned `[]error`. The CLI prints `message: delivered file <name> to <Channel>` for successes (silent with `-quiet`), `message: file delivery skipped <Channel>(<redacted>): ...` for unsupported channels, and `message: file delivery failed <Channel>(<redacted>): ...` for failures, sorted within each group.
- Exit code: `0` when at least one supporting channel succeeded and no supporting channel failed; `1` when a supporting channel failed or no configured channel supports files. Skipped unsupported channels alone do not make the command succeed.
- Secrets stay out of output: all failure/skip lines go through `Endpoint.Redacted()`; the dry-run prints only the channel name, file name and size.

### 13.3 Trade-offs

- **Reuse existing `MESSAGE_ROBOT`** instead of adding upload credentials: keeps configuration and the security model unchanged; users whose channels cannot upload get an explicit skip line instead of a silent drop.
- **Separate `SendFile` path** instead of overloading `Send(ctx, Message)`: message delivery and file upload are different protocols (multipart vs JSON) and different exit semantics (file mode has no wrapped command). Sharing `Endpoint`, `File` and the concurrent `SendFiles` pattern keeps both paths simple.
- **WeCom pre-upload size check** avoids sending an upload the API would reject anyway and gives a clear `20 MiB` message; Discord relies on the server's response and surfaces its JSON error.
- **No directory/archive handling**: the user passes the exact file; packaging is the caller's job.

## 14. @-mention reminders (R16)

### 14.1 Syntax and parsing

- Each channel prefix may carry a reminder list: `<channel>@<target>[+<target>]` before the `:` or `=` separator, for example `wecom@alice+13800138000:<key>`, `feishu@ou_xxx:<token>`, `dingtalk@13800138000:<token>:<secret>`, `slack@U012AB3CD:<url>`, `discord@123456789012345678:<url>`, or JSON `{"wecom@alice":"<key>"}`. `Endpoint.Mentions []string` stores the normalized targets.
- Parsing splits the prefix on the first `@` and the targets on `+`; duplicates are removed within an endpoint, and multiple fragments for the same channel+key merge and de-duplicate their mention lists.
- Target validation: WeCom/DingTalk accept `all` or any non-empty token without whitespace/control characters (WeCom Chinese 11-digit mobile numbers go to `mentioned_mobile_list`); Feishu accepts `all` or `[A-Za-z0-9_-]+` (open_id/user_id); Slack accepts `all`/`here`/`channel`/`everyone` or a user ID matching `^[A-Z][A-Z0-9]*$`; Discord accepts `all`/`here`/`everyone`, a numeric user ID, or `&` followed by a numeric role ID. Invalid targets reject the whole `MESSAGE_ROBOT` value.
- `all` normalizes to `all`; each channel sender maps it to its own all-notification form.

### 14.2 Per-channel rendering

| Channel | Payload change |
| --- | --- |
| WeCom | Markdown message first; when mentions are configured, a second `msgtype=text` message is posted with `Reminder: <title>` in `content`, user IDs/`@all` in `mentioned_list`, and Chinese mobile numbers in `mentioned_mobile_list`. |
| Feishu | Card `lark_md` body is prefixed with `<at id=target></at>` (`all` → `<at id=all></at>`); the text fallback is prefixed with `<at user_id="target">name</at>` (`all` displays `All`). |
| DingTalk | Markdown `text` gets a trailing `\n\n@target @all` line, and the payload's top-level `at` object carries `atMobiles`, `atUserIds`, `isAtAll`. |
| Slack | The message text is prefixed with mention tokens (`all`/`channel` → `<!channel>`, `here`/`everyone` → `<!here>`/`<!everyone>`, user ID → `<@ID>`) and rendered within the shared 4096-byte budget. |
| Discord | Top-level `content` gets `<@ID>`, `<@&role>`, `@here` or `@everyone`; `allowed_mentions` restricts parsing to the configured users/roles/`everyone`; embeds are unchanged. |

- Mentions are applied only to command-completion notifications, including `-d` background jobs; `-file` ignores them.
- `-dry-run` prints a `mentions: a, b` line per endpoint and, for WeCom, a preview of the extra reminder text; no network requests are made and no secret is printed.
- Trade-offs: reusing the prefix keeps configuration and the zero-dependency rule; WeCom needs a second message because its markdown payload has no mention fields (if the markdown succeeds but the reminder text fails, the channel reports failure); Discord uses `content` because mentions inside embeds do not notify; target validation is intentionally strict for Slack/Discord to catch usernames pasted where IDs are required.

## 15. Captured stdout/stderr (R18)

- **Capture path**: `ExecuteWith` connects stdout/stderr to OS pipes and copies each through a goroutine to an `io.MultiWriter` — the caller's terminal writer (original bytes, no rewrite) and a `captureWriter` (ANSI stripper + 64 KiB tail ring). `Result.Stdout`/`Result.Stderr` are exposed; `Report` copies them into `notify.Message`.
- **Format preservation**: the captured text keeps bytes/newlines/spaces/indentation; only complete ANSI control sequences are stripped from the captured copy (the terminal copy is untouched). Missing stream content is omitted from the notification (no empty `stdout:`/`stderr:` block); both present streams are rendered as separate fenced code blocks before the trailing `Note:` footer.
- **Single-message cap**: channel limits differ — WeCom markdown is 4096 UTF-8 bytes, Feishu interactive cards/messages, DingTalk markdown, Slack text and Discord embeds have their own limits. Rendering uniformly targets **4096 UTF-8 bytes** for the whole message (the strictest), subtracting mention prefixes and Discord `content`. Long output keeps the tail + `… [truncated]`, and `Command`/`Host`/`Note` may be trimmed first. No multi-message splitting.
- **Tests**: `capture_test.go`, `exec_test.go`, `send_test.go`, `notify/render_test.go`.

## 16. Note footer via `MESSAGE_BODY` (R19)

- **Input and default**: `MESSAGE_BODY` is the value after `Note:`; when unset/whitespace-only it falls back to `DefaultNote = "This message was sent by message (https://github.com/taylor840326/message)."`. The value is `strings.TrimSpace`-trimmed, capped at 2000 runes and included in the 4096-byte whole-message budget.
- **Position**: the footer is always the last block, after captured `stdout`/`stderr` sections. It is one line/block inside the same notification, never a separate push.
- **Channel-native muted rendering**: WeCom markdown wraps the line in `<font color="comment">` (gray); Feishu cards split the footer into a trailing `note` element (`plain_text`); Slack sends the body as section blocks and appends a `context` block (top-level `text` remains the fallback); Discord puts the line in embed `footer.text`; DingTalk renders a `> Note:` quote because its markdown has no font color; plain text keeps `Note: ...`.
- **Trimming**: when over budget, `Command`/`Host`/`Note` are trimmed (ellipsis) before the output tail; if even the footer must shrink, it is head-trimmed and never violates the 4096-byte cap.

