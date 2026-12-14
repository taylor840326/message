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
        │ os/exec (stdio inherited)   │ calls
        ▼                             ▼
┌───────────────────┐     ┌──────────────────────────────────────────────┐
│  wrapped command  │     │           notify (public library)            │
│    any program    │     │ ParseRobots → []Endpoint                     │
│   stdin/stdout/   │     │ Message.Text()/Markdown()/CardBody()         │
│ stderr → terminal │     │ Endpoint.Send(ctx)                           │
└───────────────────┘     └──────────┬───────────────────────┬───────────┘
                                     ▼                       ▼
                            ┌─────────────────┐     ┌─────────────────┐
                            │  WeCom webhook  │     │  Feishu webhook │
                            │    ?key=<key>   │     │  /hook/<token>  │
                            └─────────────────┘     └─────────────────┘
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
├── exec.go                      # Result, Execute/ExecuteWith, ExitStatus, Hostname
├── shell.go                     # JoinCommand, ShellQuote
├── send.go                      # Report, SendAll, Notify, PrintDryRun
├── shell_test.go                # JoinCommand/ShellQuote unit tests
├── exec_test.go                 # executor: exit codes, start failure, empty argv
├── send_test.go                 # Report mapping, SendAll index alignment, dry-run rendering
├── notify/                      # public notification package (formerly internal/notify)
│   ├── notify.go                # model, rendering, config parsing, HTTP transport, redaction
│   ├── wecom.go                 # WeCom protocol (markdown message)
│   ├── feishu.go                # Feishu protocol (card + text fallback)
│   └── notify_test.go           # httptest protocol tests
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
}
func (r Result) Duration() time.Duration
func (r Result) Succeeded() bool

// package notify (public notification package)
type Kind string                    // "wecom" | "feishu"
const (KindWeCom, KindFeishu)

type Endpoint struct {              // one configured robot
	Kind Kind
	Key  string                     // robot key/token, or a full webhook URL
}

type Message struct {               // complete result of one command execution
	Command  string
	Host     string
	Start    time.Time
	End      time.Time
	Duration time.Duration
	ExitCode int
	Signal   string
	Note     string
}
```

- Boundary between `Result` and `notify.Message`: `Result` is the "execution fact", `Message` is the "rendering input"; `Report(res, note)` performs one explicit conversion so the two packages never import each other.
- `Endpoint.Key` has two forms (bare key / full URL), normalized by `webhookURL()`, so upper layers do not need to distinguish them.
- `Message` is an immutable DTO: `Send` only reads it, and all three rendering methods derive from it, guaranteeing that "WeCom / Feishu / dry-run all see the same facts".

## 4. Key sequences

### 4.1 Normal execution

```
shell             message         child process       notify            webhook
  │ message -- make -j8 │
  ├────────────────────►│ exec.Start
                        ├──────────────►│
  │ (stdio inherited, output goes straight to the terminal)
                        │ Wait()        │
                        │◄─────────────┤ exit 0             │
                        ├ ParseRobots ─────────────────────►│
                        ├ Send (concurrent) ───────────────►│ POST ────────►│
                        │               │                   │◄──── 200 ok ──┤
  │◄─────── exit 0 ─────┤               │                   │               │
```

### 4.2 Push failure

```
message ── Send ──► 404/timeout ──► collect errors ──► print to stderr ──► still exit <child exit code>
```

The push path has **no write access whatsoever** to the exit code: `SendAll` only returns errors in an index-aligned slice, and `Main` prints them and still does `return res.ExitCode`.

## 5. Error model

| Layer | Error source | Handling | User visibility |
| --- | --- | --- | --- |
| Argument layer | flag parsing failure | usage + exit 2 | stderr |
| Start layer | command not found / no permission | exit 127 + clear message | stderr |
| Execution layer | exit code / signal | converted to a number, not printed | message body + exit code |
| Configuration layer | invalid `MESSAGE_ROBOT` | print, then skip pushing; exit code unchanged | stderr |
| Transport layer | HTTP non-200 / business errcode / timeout | aggregate, sort, and print; exit code unchanged | stderr |
| Rendering layer | JSON encoding failure | virtually impossible (plain structs); failure is counted as an error for that channel | stderr |

Principle: **errors only degrade, never escalate**—an error at any layer never changes the semantics of the "wrapped command".

Language policy (English-first): code comments and all user-visible strings—the `usageText` help output, error messages, and the message labels—are written in English; `docs/*.md` is the canonical English documentation, and `docs/zh-CN/` is its translated mirror. The translation never becomes the source of truth, so new user-visible strings are added in English first.

## 6. Security model

| Asset | Risk | Countermeasure |
| --- | --- | --- |
| Robot token | appears in error logs, `-dry-run` output, process arguments | token is read only from environment variables (never argv); error strings always go through `redactURL`; `Endpoint.Redacted()` prints `WeCom:****`; `*url.Error` is unwrapped |
| GitHub Actions credentials | workflows are abused to rewrite a release | `ci.yml` is read-only; `release.yml` grants only `contents: write` and is triggered only by tags |
| Supply chain | dependency poisoning | zero third-party dependencies at runtime; CI uses only official actions (`actions/*`) and `softprops/action-gh-release` |
| Sending to the wrong robot | a bare token is mistaken for another channel | the parser rejects tokens without a channel prefix (design D9) |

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

Adding a channel (for example DingTalk/Telegram) touches a fixed set of five places:

1. `notify.go`: add a constant to `Kind`;
2. `notify.go`: branches in `normalizeKind` / `kindFromURL` / `webhookURL` / `Name` / `Send`;
3. add `notify/<vendor>.go`: implement `send<X>(ctx, Message) error`, following the convention "any non-200 response or non-zero business error code is an error";
4. `notify_test.go`: cover both the success and error-code paths with httptest;
5. README/docs: environment-variable format and protocol description.

Adding a message field: add the field to `Message` → insert it at the right position in `fields()` → all three renderings pick it up automatically → add rendering unit tests. **Do not** assemble fields separately in `wecom.go`/`feishu.go`, or the three renderings will drift.

Adding a CLI option: `fs.Bool/Duration` in `message.Main` (`cmd/message` only wires things up and holds no flags), and keep the behavior "stop at the first non-option argument" (design D11).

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
