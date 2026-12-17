English | [简体中文](zh-CN/README.md)

# message documentation

`message` is a command wrapper modeled after `time(1)`: after the command finishes, it pushes the command and its arguments, the start time, the finish time, and a note to a group robot / webhook: WeCom, Feishu, DingTalk, Slack and/or Discord.

| Document | Contents | Who it is for |
| --- | --- | --- |
| [01-requirements.md](01-requirements.md) | Background, requirement-by-requirement breakdown, scope boundaries, non-goals, acceptance criteria | Anyone asking "what should be built, and what should not" |
| [02-design.md](02-design.md) | Overall flow, key technical decisions and trade-offs, message rendering, exit codes, edge cases | Anyone asking "why it is implemented this way" |
| [03-architecture.md](03-architecture.md) | Component split, package dependencies, data model, sequences, error and security models, build and release, extension points | Anyone changing the code or adding a new channel |

## One-page overview

```console
$ export MESSAGE_ROBOT="wecom:<key>,feishu:<token>"
$ export MESSAGE_BODY="daily build"          # optional; when omitted the default Note footer is shown
$ message -- make -j8
```

```
✅ Command completed
Command: `make -j8`
Started: 2026-12-14 12:00:00 +0800
Finished: 2026-12-14 12:03:20 +0800
Duration: 3m20s
Exit code: 0
Host: builder-01

Note: daily build
```

- The command's stdout/stderr still stream to the terminal unchanged, and their ANSI-stripped tails are attached to the notification as separate `stdout:` / `stderr:` blocks before the trailing `Note:` footer (whole message bounded to 4096 UTF-8 bytes, tail kept and marked `… [truncated]` when cut); `message` exits with the same code as the wrapped command
- A failed push is written only to stderr and never changes the exit code
- Supported channels: WeCom, Feishu, DingTalk (optional signing), Slack and Discord — all pure outbound HTTP POST notifications with zero third-party dependencies
- Zero third-party dependencies at runtime, a single binary; pushing a `v*` tag automatically publishes artifacts for 6 platforms
- The layout is `cmd/message` + the root package `message` + the public `notify` package, and it can be imported as a Go library (see README "Using as a library")
- Every command is tracked locally (`message -ps` / `-status <id>`), and `message -d -- cmd` runs a command detached with a per-job log; `message -kill <id>` stops a running background job
- `message -file <path>` sends a local file directly to configured robots (WeCom and Discord support webhook file upload; other channels are skipped with an explicit error)
