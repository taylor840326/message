English | [简体中文](zh-CN/03-architecture.md)

# 03 · Architecture

This document answers "how the code is organized, how it is extended, and how it is shipped". For design trade-offs, see [02-design.md](02-design.md).

## 1. Component view

```
┌────────────────────────────────────────────────────────────────────────┐
│                    cmd/message (main, wiring only)                     │
│                       main() → os.Exit(run(...))                       │
│         run hands args and stdin/stdout/stderr to message.Main         │
└───────┬─────────────────────────────┬──────────────────────────────────┘
        │ os/exec (pipes + tee)       │ calls
        ▼                             ▼
┌───────────────────┐     ┌──────────────────────────────────────────────┐
│  wrapped command  │     │           notify (public library)            │
│    any program    │     │ ParseRobots → []Endpoint                     │
│  stdin; stdout/   │     │ Message.Text()/Markdown()/CardBody()         │
│ stderr → pipes →  │     │ Endpoint.Send(ctx)                           │
│ terminal + capture│     │                                              │
└───────────────────┘     └──────────┬───────────────────────┬───────────┘
                                     ▼                       ▼
        ┌───────────────┬───────────────┬───────────────┬───────────────┐
        ▼               ▼               ▼               ▼               ▼
    WeCom webhook   Feishu webhook  DingTalk webhook  Slack webhook  Discord webhook
    ?key=<key>      /hook/<token>   robot/send?...    /services/...  /api/webhooks/...
```

The two data flows meet in `message.Main`. `notify` knows nothing about "how the command was run", `message` knows nothing about "how the message is sent", and `cmd/message` knows nothing at all—it only hands the process's stdio and exit code to `message.Main`. This is the project's only layering.

The documentation follows the same English-first split: `docs/` holds the English documents (this file set) with the Chinese mirror under `docs/zh-CN/`, and the repository root pairs `README.md` (English) with `README.zh-CN.md` (Chinese).

## 2. Directory layout and responsibilities

```
message/
├── cmd/
│   └── message/
│       ├── main.go              # package main: main() → os.Exit(run(...)); run forwards to message.Main
│       └── main_test.go         # CLI-level tests: flag/help/--/exit code/dry-run
├── message.go                   # package message: Version, usageText, Main (CLI orchestration)
├── exec.go                      # Result, Execute/ExecuteWith, ExitStatus, Hostname, pipe capture
├── shell.go                     # JoinCommand, ShellQuote
├── send.go                      # Report, SendAll, SendFiles, Notify, PrintDryRun, PrintFileDryRun
├── jobs.go                      # Job registry (StateDir, SaveJob/ReadJob/ListJobs, stale detection)
├── proc_unix.go                 # ProcessAlive via kill(pid, 0), terminateJob via SIGTERM to process group
├── proc_windows.go              # ProcessAlive via OpenProcess + GetExitCodeProcess, terminateJob via taskkill /T /F
├── daemon.go                    # spawnDaemon, daemon child env markers
├── daemon_unix.go               # setsid attribute
├── daemon_windows.go            # detached process group / hidden window attributes
├── capture.go                   # stdout/stderr pipe capture, ANSI stripping, 64 KiB tail caps
├── capture_test.go              # capture, ANSI stripping, UTF-8 and tail tests
├── jobs_test.go                 # job registry unit tests
├── shell_test.go                # JoinCommand/ShellQuote unit tests
├── exec_test.go                 # executor: exit codes, start failure, empty argv
├── send_test.go                 # Report mapping, SendAll index alignment, dry-run rendering
├── notify/                      # public notification package (formerly internal/notify)
│   ├── notify.go                # model, rendering, config parsing, HTTP transport, redaction
│   ├── wecom.go                 # WeCom protocol (markdown message)
│   ├── feishu.go                # Feishu protocol (card + text fallback)
│   ├── dingtalk.go              # DingTalk markdown + optional HMAC-SHA256 signing
│   ├── slack.go                 # Slack mrkdwn incoming webhook
│   ├── discord.go               # Discord embed channel webhook + multipart file upload
│   ├── render.go                # shared renderer, 4096-byte budget, field fit, output blocks
│   ├── render_test.go           # output rendering/truncation and channel payload limit tests
│   ├── file.go                 # File, Endpoint.SendFile/SupportsFile/FileSupportError
│   ├── file_test.go            # file upload protocol/validation tests
│   ├── mentions_test.go        # @-mention parsing/validation/payload tests
│   └── notify_test.go           # httptest protocol tests for all five channels
├── go.mod                       # module github.com/taylor840326/message, go 1.22, zero dependencies
├── docs/                        # English documentation (this document set)
│   └── zh-CN/                   # Simplified Chinese mirror (same structure)
├── .github/workflows/
│   ├── ci.yml                   # gofmt + vet + test -race + build
│   └── release.yml              # tag v* → 6-platform build → Release
├── Makefile                     # check / build / dist / clean (build target ./cmd/message)
├── README.md                    # English README (default)
├── README.zh-CN.md              # Simplified Chinese README
└── LICENSE
```

Dependencies point strictly one way: `cmd/message` → `message` → `notify`; `notify` imports neither the upper layers nor any third-party package (standard library only). There is no `main.go` and no `internal/` at the repository root—these two facts are the structural prerequisite for being importable by external modules (requirements R9/R10).

## 3. Data model

```go
// package message (root package, importable)
type Result struct {                // outcome of one command execution
	Command  string
	Host     string
	Start    time.Time
	End      time.Time
	ExitCode int
	Signal   string
	Stdout   string // captured stdout tail (ANSI stripped, <= 64 KiB)
	Stderr   string // captured stderr tail (ANSI stripped, <= 64 KiB)
}
func (r Result) Duration() time.Duration
func (r Result) Succeeded() bool

// package notify (public notification package)
type Kind string                    // "wecom" | "feishu" | "dingtalk" | "slack" | "discord"
const (KindWeCom, KindFeishu, KindDingTalk, KindSlack, KindDiscord)

type Endpoint struct {              // one configured robot
	Kind     Kind
	Key      string   // robot key/token, or a full webhook URL
	Mentions []string // optional reminder targets from `<channel>@a+b:` prefixes
}

type File struct {                  // one local file to upload
	Path string
	Name string
	Size int64
}

func (e Endpoint) SupportsFile() bool
func (e Endpoint) FileSupportError() error
func (e Endpoint) SendFile(ctx context.Context, f File) error

type Message struct {               // complete result of one command execution
	Command  string
	Host     string
	Start    time.Time
	End      time.Time
	Duration time.Duration
	ExitCode int
	Signal   string
	Note     string
	Stdout   string
	Stderr   string
}
```

- Boundary between `Result` and `notify.Message`: `Result` is the "execution fact", `Message` is the "rendering input"; `Report(res, note)` performs one explicit conversion so the two packages never import each other.
- `Endpoint.Key` holds a bare key/token, a `token:secret` pair (DingTalk), or a full webhook URL, normalized by `webhookURL()`; DingTalk signing is applied in its own sender, and Slack/Discord require a full URL at parse time.
- `Endpoint.Mentions` holds normalized reminder targets parsed from `<channel>@<target>[+<target>]:<value>` (or the JSON key form). `ParseRobots` validates targets per channel via `normalizeMentionTarget`, rejects invalid values, and merges/de-duplicates mentions for duplicate channel+key fragments.
- `Message` is an immutable DTO: `Send` only reads it, and every rendering method (Text/Markdown/CardBody plus DingTalkMarkdown/SlackMarkdown/discordEmbed) derives from the same `fields()`, guaranteeing that all channels and dry-run see the same facts; every channel ends with the Note footer built from `noteLine()` (`MESSAGE_BODY`, or `DefaultNote` when unset/blank) in the channel's muted style (WeCom `<font color="comment">`, DingTalk markdown quote, Feishu `note` element, Slack `context` block, Discord embed `footer`, plain text otherwise).
- `Result.Stdout`/`Stderr` and `Message.Stdout`/`Stderr` carry the captured tails (at most 64 KiB per stream, ANSI escape sequences stripped, invalid UTF-8 replaced with U+FFFD). Every outgoing message renders non-empty streams as separate fenced `stdout:` / `stderr:` blocks: original line breaks, spaces and indentation are preserved, the tail is kept when truncation is needed, and `… [truncated]` marks any cut output. The Note footer always follows the output blocks and is the last section of the notification.
- Message size is bounded by one shared budget, `notify.MaxMessageBytes = 4096` UTF-8 bytes (the strictest channel limit, WeCom markdown). `notify/render.go` reserves room for the output blocks, fits/trims `Command`/`Host` and the trailing Note footer when necessary, splits the remaining budget between stdout and stderr so both tails survive, extends the backtick fence past any run of backticks in the output, and applies a final prefix-bytes guard so mention prefixes cannot push a message over budget. Discord shares the same budget between top-level mention content and the embed (`embedTextLen` <= 4096 - len(content) - 1). Messages are never split into multiple pushes.
- `File` is the file-upload counterpart: `Path` is required, `Name` defaults to `filepath.Base(Path)`, and `Size` is filled from `os.Stat` while validating that the path is a regular file. `SupportsFile()` is true only for WeCom and Discord; `FileSupportError()` returns the explicit reason for every other channel, and `SendFile` refuses unsupported endpoints without making a request.

Job registry (root package):

```go
type Job struct {
	ID       string     `json:"id"`        // decimal string of the worker PID
	PID      int        `json:"pid"`
	Command  string     `json:"command"`
	Start    time.Time  `json:"start"`
	End      *time.Time `json:"end,omitempty"`
	Status   string     `json:"status"`    // running | completed | failed | stale
	ExitCode *int       `json:"exit_code,omitempty"`
	Signal   string     `json:"signal,omitempty"`
	LogPath  string     `json:"log_path,omitempty"`
}
func (j Job) Duration() time.Duration
func StateDir() string
func SaveJob(j Job) error
func ReadJob(id string) (Job, error)
func ListJobs() ([]Job, error)
func ProcessAlive(pid int) bool
```

On-disk layout: `<StateDir>/jobs/<pid>.json` (atomic rename; directory `0700`, files `0600`) and `<StateDir>/logs/daemon-<unixnano>.log` for background jobs. `StateDir` is `$MESSAGE_STATE_DIR` or `~/.message`.

## 4. Key sequences

### 4.1 Normal execution

```
shell             message         child process       notify            webhook
  │ message -- make -j8 │
  ├────────────────────►│ exec.Start: os.Pipe for stdout and stderr
                        ├──────────────►│
  │ (one goroutine per stream tees raw bytes to the terminal writer and to the
  │  bounded ANSI-stripping capture)
                        │ Wait()        │
                        │◄─────────────┤ exit 0             │
                        ├ ParseRobots ─────────────────────►│
                        ├ Send (concurrent) ───────────────►│ POST ────────►│
                        │               │                   │◄──── 200 ok ──┤
  │◄─────── exit 0 ─────┤               │                   │               │
```

Stdout and stderr use separate `os.Pipe`s so the two streams remain distinguishable; the terminal still receives the raw output while each stream's captured tail (max 64 KiB, ANSI-stripped) is attached to the notification. After `Wait` the executor waits at most 200 ms for the pipe-copy goroutines to drain; capture failures are ignored and never alter the child's exit code. Because the child sees pipes rather than a TTY, `isatty`-sensitive programs may disable colors or change buffering.

### 4.2 Push failure

```
message ── Send ──► 404/timeout ──► collect errors ──► print to stderr ──► still exit <child exit code>
```

The push path has **no write access whatsoever** to the exit code: `SendAll` only returns errors in an index-aligned slice, and `Main` prints them and still does `return res.ExitCode`.

### 4.3 Background execution (`-d`)

```
shell            message (parent)        worker (same binary)         job log
  │ message -d -- cmd   │
  ├────────────────────►│ spawnDaemon
                        ├──── re-exec self with _MESSAGE_DAEMON=1 ──────────────►│
                        │     _MESSAGE_LOG_PATH=<log>, setsid/detached
                        │     stdin=/dev/null, stdout/stderr → log
  │◄─ job id + log path ┤                       │ write Job{running}
                        │                       ├ ExecuteWith(cmd) ──► child command
                        │                       │ update Job{completed/failed}
                        │                       ├ Report / SendAll / dry-run
  │◄─ exit 0 ───────────┤                       │◄──── exit code ───────────┤
                        │                       │ (worker exits)
```

In `-d` mode the parent does not run the command; it only spawns the worker and exits `0`. The worker's job record and log are the durable result.

### 4.4 Foreground job record

```
message (foreground): write Job{running} → ExecuteWith → update Job{completed|failed} → Report → SendAll → exit with the child's exit code
```

A job registry write failure is only printed to stderr; it neither blocks the command nor changes its exit code.

### 4.5 File sending (`-file`)

```
message -file path            notify.SendFiles                    webhook
  ├ ValidateFile (regular file)                                        │
  ├ ParseRobots (MESSAGE_ROBOT)                                        │
  ├ dry-run → PrintFileDryRun and exit 0/1 (no requests)               │
  └ SendFiles (concurrent, per-channel timeout context) ──────────────►│
        ├ SupportsFile? no → FileSupportError → skipped line           │
        ├ WeCom: upload_media (multipart `media`) → media_id → msgtype=file │
        └ Discord: multipart payload_json + files[0] → 2xx ok          │
  ◄─ index-aligned []error → delivered/skipped/failed lines → exit 0/1 │
```

`-file` is an exclusive mode handled before `-ps`/`-status`: it never starts a command or writes a job record. Exit code is `0` only when at least one supporting channel was delivered and no supporting channel failed; an unsupported-only configuration exits `1` with a skip line for each configured channel.

### 4.6 Killing a background job (`-kill`)

```
message -kill ID   → ReadJob + refreshJob
                     ├ unknown → exit 1
                     ├ status != running or no LogPath (foreground) → exit 1
                     └ terminateJob(pid): Unix kill(-pid, SIGTERM) [ESRCH → kill(pid, SIGTERM)]
                                          Windows taskkill /PID pid /T /F
                         → print sent line, exit 0 (no waiting)
worker receives SIGTERM → signal forwarder forwards to child → WaitStatus
                         → recordJobResult (failed, signal, 128+signal) → Report → SendAll
```

`-kill` never runs a command and is checked after `-file` (which rejects it as a conflicting flag). The signal is asynchronous: success means the signal was delivered, not that the job has already finished. Rejections are exit `1`; flag conflicts and positional arguments are exit `2`.

### 4.7 Output rendering and size budget

```
captured stdout/stderr (64 KiB tail, ANSI-free, valid UTF-8)
  → fields() + reserve 512 bytes for output blocks
  → render stdout/stderr as separate fenced blocks (tail kept when trimming)
  → append the Note footer (MESSAGE_BODY or DefaultNote) as the final section
  → if still > 4096 bytes: trim Command/Host and the Note footer, shrink output tails,
    mark every cut with "... [truncated]", apply final prefix-bytes guard
  → channel payload within 4096-byte unified budget (no message splitting)
```

`PrintDryRun` uses the same renderer, so dry-run and real pushes show the same output sections and truncation behavior.

## 5. Error model

| Layer | Error source | Handling | User visibility |
| --- | --- | --- | --- |
| Argument layer | flag parsing failure | usage + exit 2 | stderr |
| Start layer | command not found / no permission | exit 127 + clear message | stderr |
| Execution layer | exit code / signal | converted to a number, not printed | message body + exit code |
| Configuration layer | invalid `MESSAGE_ROBOT` | print, then skip pushing; exit code unchanged | stderr |
| Transport layer | HTTP non-200 / business errcode / timeout | aggregate, sort, and print; exit code unchanged | stderr |
| Rendering layer | JSON encoding failure | virtually impossible (plain structs); failure is counted as an error for that channel | stderr |
| Output capture layer | output over 64 KiB per stream / ANSI sequences / invalid UTF-8 / pipe read error | keep only the tail, strip ANSI sequences, replace invalid bytes with U+FFFD; capture errors are ignored | message body (captured tail) |
| Message size layer | rendered message would exceed the 4096-byte unified budget | reserve output room, fit Command/Host and the Note footer, keep both output tails, add the truncation marker, final prefix guard; never split into multiple messages | message body |
| Job registry layer | state directory unwritable / record write fails | print to stderr, command still runs; `-ps`/`-status` return `1` | stderr |
| Daemon layer | `-d` fails to spawn the worker | print `message: cannot start in background: ...`, exit `1` | stderr |
| File layer | missing path / directory / unset `MESSAGE_ROBOT` / `-file` flag conflict | print an explicit error and exit `1` (or `2` for flag conflicts); unsupported channels are skipped with a reason | stderr |
| File upload layer | upload HTTP/errcode error, file over 20 MiB (WeCom), unsupported channel | per-channel error/skip is printed; exit `1` if a supporting channel failed or none supports files | stderr |
| Job kill layer | unknown id / non-running or foreground job / signal delivery failure | print an explicit error and exit `1`; flag conflicts exit `2` | stderr |

Principle: **errors only degrade, never escalate**—an error at any layer never changes the semantics of the "wrapped command".

Language policy (English-first): code comments and all user-visible strings—the `usageText` help output, error messages, and the message labels—are written in English; `docs/*.md` is the canonical English documentation, and `docs/zh-CN/` is its translated mirror. The translation never becomes the source of truth, so new user-visible strings are added in English first.

## 6. Security model

| Asset | Risk | Countermeasure |
| --- | --- | --- |
| Robot token | appears in error logs, `-dry-run` output, process arguments | token is read only from environment variables (never argv); error strings always go through `redactURL`; `Endpoint.Redacted()` prints `WeCom:****`; `*url.Error` is unwrapped |
| GitHub Actions credentials | workflows are abused to rewrite a release | `ci.yml` is read-only; `release.yml` grants only `contents: write` and is triggered only by tags |
| Supply chain | dependency poisoning | zero third-party dependencies at runtime; CI uses only official actions (`actions/*`) and `softprops/action-gh-release` |
| Sending to the wrong robot | a bare token is mistaken for another channel | the parser rejects tokens without a channel prefix (design D9) |
| Wrong @-mention target | a username is pasted where an ID/mobile is required, or a malformed target silently pings nobody | targets are validated per channel at parse time (Slack/Discord ID forms, empty/whitespace rejection); invalid `MESSAGE_ROBOT` is reported and pushing is skipped |
| Job records and daemon logs | command lines, output, and notification content on disk | state directory `0700`, files `0600`; the token exists only in `MESSAGE_ROBOT` and is never written to job records or logs (the dry-run rendering itself contains no token) |
| File upload content | accidentally leaking file contents or webhook URLs into logs/output | `-dry-run` prints only the file name and size, never the content; upload error/skip lines use `Endpoint.Redacted()`; files are read only from the explicit `-file` path |
| Captured command output | secrets printed by the wrapped command end up in chat rooms; unbounded output could exhaust memory | capture is bounded (64 KiB per stream), ANSI-stripped and sanitized as UTF-8; only the last ~4096-byte budget is pushed; output is never written into job records; operators should avoid printing credentials to stdout/stderr |

## 7. Build and release architecture

```
        push main / PR                      push tag v*
        │                                   │
        ▼                                   ▼
┌───────────────────┐           ┌───────────────────────────┐
│ ci.yml            │           │ release.yml               │
│ gofmt (fail fast) │           │ matrix: 3 OS × 2 arch     │
│ go vet            │           │ CGO_ENABLED=0             │
│ go test -race     │           │ -trimpath -ldflags -s -w  │
│ go build          │           │ -X message.Version=…      │
└───────────────────┘           └───────┬───────────────────┘
                                        │ upload-artifact
                                        ▼
                                    ┌───────────────────────────┐
                                    │ release job               │
                                    │ download all artifacts    │
                                    │ sha256sum > checksums     │
                                    │ gh-release create Release │
                                    └───────────────────────────┘
```

Artifact naming: `message-<tag>-<os>-<arch>`; Windows gets `.zip`, everything else `.tar.gz`; the archive contains a single executable (with `.exe` on Windows).

Version injection chain: `git tag` → `GITHUB_REF_NAME` → `-X github.com/taylor840326/message.Version=v0.1.0` → `message --version` prints `message v0.1.0`. A local `make build` degrades to `git describe --tags --always --dirty`. The variable must be exported and live in the root package so that `cmd/message` and external libraries share the same value.

## 8. Extension points

Five channels (WeCom, Feishu, DingTalk, Slack, Discord) already exist; adding another (for example Telegram) touches a fixed set of five places (plus `SupportsFile`/`SendFile` in `notify/file.go` if the channel can upload files over its webhook):

1. `notify.go`: add a constant to `Kind`;
2. `notify.go`: branches in `normalizeKind` / `kindFromURL` / `webhookURL` / `kindName` / `Send` (and redaction if the key carries a URL secret);
3. add `notify/<vendor>.go`: implement `send<X>(ctx, Message) error` (and channel-specific rendering), following the convention "any non-200 response or non-zero business error code is an error";
4. `notify_test.go`: cover success, error-code paths, parsing and redaction with httptest;
5. README/docs: environment-variable format and protocol description.

Adding a message field: add the field to `Message` → insert it at the right position in `fields()` → all renderings pick it up automatically → add rendering unit tests. **Do not** assemble fields separately in `wecom.go`/`feishu.go`, or the three renderings will drift. The Note footer is intentionally not a `fields()` item: it goes through the trailing `renderFooter` path in `notify/render.go` so every style keeps it as the last section, and blank/unset notes fall back to `DefaultNote`.

Adding or changing a rendered section or size rule: extend the shared engine in `notify/render.go` (`renderWith`, `formatOutputSection`, field fitting) and cover it in `notify/render_test.go`; all notification styles and dry-run go through the same 4096-byte budget and truncation helpers.

Adding a CLI option: `fs.Bool/Duration` in `message.Main` (`cmd/message` only wires things up and holds no flags), and keep the behavior "stop at the first non-option argument" (design D11).

Adding a job field: add it to `Job` in `jobs.go` and (if `-status` should show it) update the formatting in `message.go`; keep the fixed header of `-ps`. Platform-specific process/daemon primitives live in build-tagged `proc_<os>.go` / `daemon_<os>.go`; a new platform must implement `ProcessAlive`, `terminateJob` and `daemonSysProcAttr`. `-kill` relies on the platform `terminateJob(pid)` primitive.

Adding @-mention support for a new channel: extend `normalizeMentionTarget` in `notify.go` for its accepted targets, render mentions in its `send<X>` payload (Feishu/DingTalk prepend/inline; Slack/Discord add content + allowed_mentions as appropriate), and add mention cases to `notify/mentions_test.go`.

The same English-first policy applies here: new code comments and user-visible strings are English, and the English `docs/*.md` page is updated before the `docs/zh-CN/` mirror.

## 9. Verification records

### 9.1 v0.1.0 (before release)

| Check | Command | Result |
| --- | --- | --- |
| Formatting / static checks / unit tests | `make check` | all pass |
| Six-platform cross-compile | `make dist` | 6 archives + `checksums.txt` |
| Exit-code passthrough | `message -- sh -c 'exit 7'` | exit code `7` |
| Version injection | download the darwin-arm64 archive from the Release, then run `./message-v0.1.0-darwin-arm64 --version` | `message v0.1.0` |
| CI | Actions run triggered by push to main | success |
| Release | Actions run triggered by pushing tag `v0.1.0` | success, 6 artifacts + checksums |
| Artifact integrity | `gh release download && sha256sum -c checksums.txt` | all 6 files `OK` |

### 9.2 Structural adjustment → v0.2.0

| Check | Command | Result |
| --- | --- | --- |
| Formatting / static checks / unit tests | `make check` | all 3 packages pass |
| Entry path | `go build -o bin/message ./cmd/message && ./bin/message -version` | `message <git describe>` |
| Behavior unchanged | `message -dry-run -- sh -c 'echo build-ok'` / `MESSAGE_ROBOT= message -- sh -c 'exit 7'` | rendering identical in structure and wording to v0.1.0 at that time (the wording switched to English in the re-cut, see 9.4); exit code `7` |
| Six-platform cross-compile | `make dist` | 6 archives + `checksums.txt` |
| Externally importable | temporary module `replace`d to this repository, compiled and called `Execute/Report/SendAll/notify.ParseRobots` | compiles and runs |
| Structural constraints | `ls internal` / `ls main.go` | neither exists; `go doc .` lists every exported API |

> This section records the self-checks after the structural adjustment; the v0.1.0 release record in 9.1 still stands, and the v0.2.0 Release verification is in 9.3.

### 9.3 v0.2.0 (after release)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main triggered run `49218768495` | success (cache restore warning is harmless noise: zero dependencies, no `go.sum`) |
| Release | push tag `v0.2.0` triggered run `49218773419` | success, 6 artifacts + `checksums.txt` |
| Artifact integrity | `gh release download v0.2.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.2.0-darwin-arm64 --version` | `message v0.2.0` |
| Behavior unchanged | release binary `-dry-run` (dual-channel WeCom/Feishu rendering); `-- sh -c 'exit 7'` | rendering identical to v0.1.0 at that time (English since the re-cut, see 9.4); exit code `7` |

### 9.4 v0.2.0 (re-cut, English-first)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main triggered run `49219771252` | success (cache restore warning is harmless noise: zero dependencies, no `go.sum`) |
| Release | deleted the previous tag/Release, then pushed the new `v0.2.0`: run `49219919387` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.2.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Public output | `./message-v0.2.0-darwin-arm64 -version` / `-dry-run` / `-- sh -c 'exit 7'` | `message v0.2.0`; dry-run renders English text for both channels; exit code `7` |

### 9.5 Job tracking and daemon mode (local verification, no release yet)

| Check | Command / run | Result |
| --- | --- | --- |
| Format / static analysis / unit tests | `make check` | all 3 packages pass (including the new `jobs_test.go` and background CLI test) |
| Cross-compile | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | pass (Unix and Windows process/daemon implementations compile) |
| Foreground job record | `MESSAGE_STATE_DIR=<tmp> message -dry-run -quiet -- sh -c 'echo fg'` then `-ps` | `completed`, exit code 0, command recorded, log `-` |
| Background mode | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY=demo message -d -dry-run -- sh -c 'echo hi-from-daemon; sleep 2; exit 3'` | parent returns immediately and prints job id + log path; `-ps` immediately shows `running`, 2 s later `failed`/`3`/`2s`; the log contains the command output and the full English dry-run rendering; `-status` at the end shows failed/exit code 3/end time |
| Stale detection | unit test `TestListJobsMarksStale` (dead PID from `sh -c exit 0`) | record becomes `stale`, `Duration()` is 0 |

### 9.6 v0.3.0 (job tracking and daemon mode)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main triggered run `49760017345` | success |
| Release | push tag `v0.3.0` triggered run `49760025327` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.3.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.3.0-darwin-arm64 -version` | `message v0.3.0` |
| Job tracking + `-d` | `MESSAGE_STATE_DIR=<tmp> ./message-v0.3.0-darwin-arm64 -dry-run -quiet -- sh -c 'echo fg'` then `-ps`; `-d -dry-run -- sh -c 'echo bg; sleep 0.5; exit 4'` then `-ps` | foreground record `completed`/0; background record first `running`, later `failed`/4 with log path; log contains output |

### 9.7 DingTalk / Slack / Discord channels (local verification, no release yet)

| Check | Command / run | Result |
| --- | --- | --- |
| Format / static analysis / unit tests | `make check` | all 3 packages pass (new DingTalk/Slack/Discord protocol, parse, redaction, signing and dry-run tests) |
| Cross-compile | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | pass (no platform-specific code added) |
| Draft rendering | `MESSAGE_ROBOT=dingtalk:demo:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T message -dry-run -- sh -c 'echo ok'` | renders plain text for all three, markdown sections for DingTalk and Slack, no secret printed |

### 9.8 v0.4.0 (DingTalk / Slack / Discord channels)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `6212ea5` triggered run `49761955440` | success |
| Release | push tag `v0.4.0` triggered run `49761962787` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.4.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.4.0-darwin-arm64 -version` | `message v0.4.0` |
| New-channel rendering | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=dingtalk:demo:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T ./message-v0.4.0-darwin-arm64 -dry-run -- sh -c 'echo ok'` | DingTalk/Slack/Discord plain text plus DingTalk and Slack markdown rendered; no secret printed |

### 9.9 File sending (`-file`, local verification, not released yet)

| Check | Command / run | Result |
| --- | --- | --- |
| Format / vet / unit tests / race | `go build ./... && go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | all 3 packages pass (including `notify/file_test.go` and file-mode CLI tests) |
| Cross-compile | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | pass |
| Dry-run (mixed channels) | `MESSAGE_ROBOT='wecom:demo,feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T' message -dry-run -file report.txt` | WeCom/Discord print `File: report.txt` + `Size: 6 bytes`; Feishu/DingTalk/Slack print `(unsupported)` with reason; exit `0`; no secret printed |
| Dry-run (unsupported only) | `MESSAGE_ROBOT='feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S' message -dry-run -file report.txt` | all three skipped with reasons, exit `1` |
| Flag conflicts | `-file report.txt -d -- true` / `-file report.txt -ps` | `message: -file cannot be combined with -d, -ps or -status`, exit `2` |
| Missing file / directory | `-file /tmp/no-such-file` / `-file /tmp` | explicit error on stderr, exit `1` |

### 9.10 v0.5.0 (file sending, `-file`)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `d14919a` triggered run `49764110311` | success |
| Release | push tag `v0.5.0` triggered run `49764102909` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.5.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.5.0-darwin-arm64 -version` | `message v0.5.0` |
| File dry-run | `MESSAGE_ROBOT='wecom:demo,feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T' ./message-v0.5.0-darwin-arm64 -dry-run -file report.txt` | WeCom/Discord show `File: report.txt` + `Size: 6 bytes`; others show `(unsupported)` with reason; exit `0`; no secret printed |
| Unsupported-only | `MESSAGE_ROBOT='feishu:tok' ./message-v0.5.0-darwin-arm64 -dry-run -file report.txt` | skipped with reason, exit `1` |

### 9.11 @-mention reminders through `MESSAGE_ROBOT` (local verification before v0.6.0)

| Check | Command / run | Result |
| --- | --- | --- |
| Format / vet / unit tests / race | `go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | all 3 packages pass (including `notify/mentions_test.go` parsing/validation/payload tests and dry-run mention rendering) |
| Cross-compile | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | pass |
| Mention dry-run | `MESSAGE_ROBOT='wecom@alice+13800138000:key,feishu@ou_xxx:tok,dingtalk@13800138000+u2:dt:sec,slack@U012AB3CD:https://hooks.slack.com/services/T/B/S,discord@123456789012345678:https://discord.com/api/webhooks/1/T' message -dry-run -- sh -c 'echo hi; exit 0'` | each channel prints `mentions: ...`; WeCom shows the extra `mention reminder` preview; no secret printed |
| Invalid targets | `wecom@:abc`, `feishu@bad!id:tok`, `slack@alice:<url>`, `discord@notanid:<url>` | rejected with explicit errors at parse time (also covered by unit tests) |


### 9.12 v0.6.0 (release verification)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `807c4f9` triggered run `49777922729` | success |
| Release | push tag `v0.6.0` triggered run `49777933582` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.6.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.6.0-darwin-arm64 -version` | `message v0.6.0` |
| Mention dry-run smoke | `MESSAGE_ROBOT='wecom@alice:key,feishu:tok,dingtalk@13800138000:tok:sec,slack@U012AB3CD:https://hooks.slack.com/services/T/B/S,discord@123456789012345678:https://discord.com/api/webhooks/1/T' ./message-v0.6.0-darwin-arm64 -dry-run -- sh -c 'echo release-check; exit 7'` | prints 4 `mentions:` lines for the configured channels, WeCom shows the reminder preview, no secret printed, exit `7` |

### 9.13 `-kill` background job termination (local verification before v0.7.0)

| Check | Command / run | Result |
| --- | --- | --- |
| Format / vet / unit tests / race | `go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | all 3 packages pass, including the new `-kill` CLI tests and `TestKillDaemon` |
| Cross-compile | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | pass |
| Kill a running background job | `TestKillDaemon`: `message -d -dry-run -- sh -c 'echo kill-me; sleep 30; echo should-not-finish'`, wait for `kill-me`, then `message -kill <job>` | prints `message: sent termination signal to job <job>`, record ends `failed` with signal `terminated` and exit code `143`, worker exits, command does not continue |
| Rejections | `-kill 999999` / `-kill <completed id>` / `-kill <foreground id>` / `-kill 123 -d` / `-kill 123 -- echo hi` | exit `1` with explicit error for unknown/non-running/foreground, exit `2` for flag conflicts |

### 9.14 v0.7.0 (release verification)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `02750b0` triggered run `49778919936` | success |
| Release | push tag `v0.7.0` triggered run `49778929051` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.7.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.7.0-darwin-arm64 -version` | `message v0.7.0` |
| Kill smoke | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo ./message-v0.7.0-darwin-arm64 -d -dry-run -- sh -c 'echo kill-smoke; sleep 20; echo after'` then `-kill <job>` | prints `message: sent termination signal to job <job>`; `-status` shows `failed`, exit code `143`, signal `terminated`; `-kill 999999` prints `not found` and exits `1` |

### 9.15 Captured stdout/stderr in notifications (R18, local verification before next release)

| Check | Command / run | Result |
| --- | --- | --- |
| Formatting / vet / race tests | `gofmt -l . && go vet ./... && go test -race ./...` | `gofmt` clean; vet pass; all 3 packages pass, including new capture/render tests (ANSI stripping, 64 KiB tail caps, UTF-8 boundaries, backtick fences, 4096-byte budget with long fields and mentions across all five channels, Discord embed budget) |
| Cross-compile | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | pass |
| Dry-run E2E | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo message -dry-run -- sh -c 'printf "out line 1\n  indented\n"; printf "err line\033[31m red\033[0m\n" >&2; exit 7'` | exit `7`; separate `stdout:` / `stderr:` fenced blocks preserving indentation; ANSI color stripped (`err line red`); dry-run exit code unchanged |

### 9.16 v0.8.0 (release verification)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `6569363` triggered run `50028668754` | success |
| Release | push tag `v0.8.0` triggered run `50028677108` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.8.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` |
| Version injection | `./message-v0.8.0-darwin-arm64 -version` | `message v0.8.0` |
| Captured-output dry-run smoke | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo ./message-v0.8.0-darwin-arm64 -dry-run -- sh -c 'printf "release-out\n  keep-indent\n"; printf "release-err\n" >&2; exit 7'` | exit `7`; separate `stdout:` / `stderr:` blocks, indentation preserved |

### 9.17 Note footer via MESSAGE_BODY (R19, local verification before next release)

| Check | Command / run | Result |
| --- | --- | --- |
| Formatting / vet / unit tests / race | `gofmt -l . && go vet ./... && go test ./... && go test -race ./...` | `gofmt` clean; vet pass; all 3 packages pass, including the new default/custom Note footer, channel footer style, and Slack block tests |
| Cross-compile | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | pass |
| Dry-run E2E (default note) | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo message -dry-run -- sh -c 'echo "out line"; echo "err line" >&2'` | stdout/stderr blocks rendered, then `Note: This message was sent by message (https://github.com/taylor840326/message).` as the last line; WeCom markdown ends with `<font color="comment">Note: …</font>` |
| Dry-run E2E (custom note) | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="nightly build" message -dry-run -- sh -c 'echo hi'` | stdout block rendered, then `Note: nightly build` as the last line |
### 9.18 v0.9.0 (release verification)

| Check | Command / run | Result |
| --- | --- | --- |
| CI | push main `b54ec12` triggered run `50082865202` | success |
| Release | push tag `v0.9.0` triggered run `50082873121` | success, 6 artifacts + `checksums.txt` |
| Asset checksums | `gh release download v0.9.0 --repo taylor840326/message` then `shasum -a 256 -c checksums.txt` | all 6 files `OK` (linux-arm64 needed a retry after a transient EOF from the asset CDN) |
| Version injection | `./message-v0.9.0-darwin-arm64 -version` | `message v0.9.0` |
| Note footer dry-run smoke | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="" ./message-v0.9.0-darwin-arm64 -dry-run -- sh -c 'echo "out line"; echo "err line" >&2'` and `MESSAGE_BODY="nightly build"` | default Note footer rendered last as `<font color="comment">Note: This message was sent by message (https://github.com/taylor840326/message).</font>`; custom note renders `<font color="comment">Note: nightly build</font>` after the stdout block |
| Release notes | `gh release view v0.9.0` | auto-generated "What's Changed" includes `b54ec12` and Full Changelog `v0.8.0...v0.9.0` |
