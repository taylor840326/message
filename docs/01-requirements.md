English | [简体中文](zh-CN/01-requirements.md)

# 01 · Requirements

## 1. Background

A large share of day-to-day operations work is "you only know the result once it's done": `make -j8`, `./deploy.sh prod`, cross-datacenter data syncs, multi-hour rebuilds. Nobody can stare at a terminal the whole time, which raises two problems:

- When the task finishes nobody knows, and a failure waits for the next person to walk back to their desk and notice;
- To find out how long a command actually took, on which machine it ran, and whether there were any notes at the time, you can only rely on memory.

`time(1)` answers "how long did this command take", but it only prints the duration to the terminal — if nobody is at the terminal, nothing happened.

So we need a thin shell wrapped around the command: **the command still runs normally, the output is still visible, the exit code is still propagated**; the only extra step is pushing the result to the group chat when it finishes.

## 2. Original requirements

The requirement as raised by the user (`m01141`), broken down line by line:

| # | Original requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R1 | Write a command-line tool in Go, named `message` | Single binary, cross-compilable, no runtime needed | `go build` produces an executable, `message --version` prints output |
| R2 | Mimic `time`, with the command and arguments following directly | `message -- make -j8`; everything after `--` is passed through | The child command's own `--version` / `-v` is not swallowed by `message` |
| R3 | After the command finishes, send a message to the specified WeCom group and the Feishu group | Both channels supported; configure both, or only one | With one channel configured only one is sent; with two, they are sent concurrently |
| R4 | Message body contains: ① the executed command and its arguments ② start time ③ finish time ④ Note | The Note value comes from the `MESSAGE_BODY` environment variable; when unset or blank it defaults to the English footer text (see R19), rendered as the last block of the message | All four fields present; when `MESSAGE_BODY` is unset the Note line shows the default text at the bottom instead of disappearing |
| R5 | WeCom and Feishu robot tokens are passed in through the `MESSAGE_ROBOT` environment variable | One variable carries two channels; channel and token must be distinguishable | `wecom:<key>,feishu:<token>` works; malformed forms produce an explicit error |
| R6 | Create the project, use version control, create a same-named repository on GitHub | Local git repository + remote | `git log` has commits, the remote main branch matches |
| R7 | Configure automatic builds on GitHub, triggered by every new tag | Tag `v*` triggers the workflow; not every push publishes a release | After pushing `v0.1.0`, Actions produces a Release |
| R8 | Support windows / linux / macOS, CPU architectures amd64 and arm64 | 3 × 2 = 6 artifacts | 6 archives + checksums on the Release page |

### 2.1 Additional requirements: standard project layout + a library others can import (this round)

Added in v0.2.0, without changing any semantics of R1–R8:

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R9 | `main.go` / `main_test.go` move into `cmd/message/`, organised per the common Go project layout | `cmd/*` only does process wiring (`os.Exit(run(...))`) and contains no business logic; the core code stays in the root package | No `main.go` in the repository root; `go build ./cmd/message` produces the binary; `cmd/message/main_test.go` covers CLI behaviour |
| R10 | The repository can be imported by other projects as a Go module, with every capability provided as an exported function | Drop `internal/` (the language forbids external imports); execution, rendering, parsing, pushing and the CLI entry point are all public | `go doc` lists `Execute/ExecuteWith/Report/SendAll/Notify/PrintDryRun/Main/Result`; an external module that `replace`s this repository compiles and calls them |
| R11 | English-first project: all code comments, runtime log/CLI text, debug output and git commit messages are English by default; README defaults to English with a language switcher and a Simplified Chinese mirror; design docs are published in English with a `docs/zh-CN/` mirror | English default serves the open-source audience; Chinese channel aliases (`企业微信`, `飞书`) are still accepted as input for MESSAGE_ROBOT compatibility | `git grep -n` over `*.go` finds no non-English comment (Chinese channel aliases excepted); `message -h`, `-version`, `-dry-run` and stderr diagnostics are English; commits are English; `README.md` is English and links `README.zh-CN.md`; `docs/zh-CN/` mirrors `docs/` |

### 2.2 Additional requirements: running-job visibility and background mode (this round)

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R12 | Detect programs that are currently running | Track every command started by `message` (foreground and background) in a local job registry; `message -ps` lists jobs with status/exit/elapsed, `message -status <id>` shows one (job id = child PID) | While a command runs `-ps` shows `running`; after it exits the record shows `completed`/`failed` with the exit code; a record whose PID is gone is reported `stale`; `-ps` / `-status` never start a command |
| R13 | Background (daemon) mode via `-d`, with the same effect as foreground | `-d` starts a detached worker process running the original command and returns immediately (exit 0); the worker keeps the foreground semantics: same options (`-dry-run`, `-quiet`, `-timeout`, `MESSAGE_BODY`, `MESSAGE_ROBOT`), same rendering, same concurrent delivery, same job record; its stdout/stderr go to a per-job log file under the state directory | `message -d -- cmd` returns immediately and prints the job id + log path; the log contains the command output and the notification payload; the job record ends in `failed` with the command's exit code when the command fails; `message -ps` shows the daemon job |

Constraints:

- **Behaviour semantics are unchanged**: CLI options, environment variables, the three renderings, exit-code mapping and push semantics are the same as v0.1.0; the layering is a move, not a rewrite. The user-visible wording is now English (R11), the only intentional change in this round.
- **Bump the minor version and publish v0.2.0**: the structural change alters the project layout and the exported surface (new referencable API), so per R7 tag `v0.2.0` and run the Release once; `Version` is still injected via `-ldflags`, defaulting to `dev`.
- **Language policy**: comments, logs, CLI text, debug output and commit messages are English from now on; the only remaining Chinese in code is the `MESSAGE_ROBOT` channel aliases (`企业微信`, `飞书`), kept so existing credentials keep working.
- **Re-cut of v0.2.0**: the v0.2.0 tag/Release is regenerated so that the English-first + documentation changes ship inside v0.2.0 (the previously published v0.2.0 Release is deleted and re-published from the new commit).
- **Scope of job tracking (R12)**: only commands started by `message` are tracked — this is a job registry, not a general-purpose process scanner; the record uses the child PID as id, so PID reuse can at worst mislabel a job's liveness (never hide an unrelated process).
- **Background mode is a thin wrapper (R13)**: `-d` only detaches the process (setsid on Unix, detached process group on Windows); it adds no scheduling, queueing, retries, auto-restart or log rotation. Job records and daemon logs live under `MESSAGE_STATE_DIR` (default `~/.message`) and can be removed manually.

### 2.3 Additional requirements: DingTalk, Slack and Discord channels

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R14 | Add DingTalk, Slack and Discord as notification channels | All five channels share the same `Message` model and concurrent delivery; DingTalk posts markdown and supports optional HMAC-SHA256 signing, Slack posts mrkdwn text to an incoming webhook, Discord posts a coloured embed to a channel webhook | `MESSAGE_ROBOT=dingtalk:<token>:<secret>,slack:<url>,discord:<url>` delivers concurrently; HTTP status / business error codes are reported; secrets stay redacted; `-dry-run` renders all configured channels |

Constraints:

- **Pure outbound notifications**: no bidirectional bots, no callback/receive endpoints, no interactive commands;
- **Zero third-party dependencies**: still standard library only;
- **Unified `MESSAGE_ROBOT` prefix configuration**: `dingtalk:` / `slack:` / `discord:` follow the same `channel:value` grammar as `wecom:` / `feishu:` (Slack and Discord values must be full webhook URLs; DingTalk accepts token / token:secret / full URL / URL|secret; bare webhook URLs are auto-detected by host).

### 2.4 Additional requirements: sending files from the CLI (this round)

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R15 | Add a parameter so `message` can send a file directly to the configured `MESSAGE_ROBOT` | `-file <path>` is a file-only mode: it does not run a command and uploads the file to every robot in `MESSAGE_ROBOT`. WeCom (20 MiB limit, `upload_media` + `msgtype=file`) and Discord (multipart `files[0]`) support direct webhook upload; Feishu, DingTalk and Slack webhooks cannot upload files, so those endpoints are skipped with an explicit stderr error instead of adding new credential configuration | `message -file /path/report.pdf` sends to supporting channels and prints `delivered`/`skipped`/`failed` per channel; `-dry-run` shows the file name/size per channel without uploading; exit `0` when at least one supporting channel succeeded and none failed, exit `1` when a supporting channel failed or none supports files; `-file` with `-d`/`-ps`/`-status` or command args exits `2`; missing file / directory exits `1` |

Constraints:

- **Pure outbound notifications**: still no bidirectional bots, callbacks or inbound messages;
- **Zero third-party dependencies**: standard library only;
- **Reuse `MESSAGE_ROBOT`**: no new robot/credential configuration or target filter; unsupported channels are skipped with an explicit error;
- **File limits**: WeCom files up to 20 MiB; Discord follows the webhook upload limit; no directory, archive or multi-file upload in this round.

### 2.5 Additional requirements: @-mention reminders through `MESSAGE_ROBOT` (this round)

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R16 | Add @-mention reminders without adding a new CLI parameter, configured in `MESSAGE_ROBOT` | Every channel prefix accepts `<channel>@<target>[+<target>]` (also as a JSON key); targets: WeCom userid, Chinese mobile number or `all`; Feishu `open_id`/`user_id` or `all`; DingTalk mobile number, userId or `all`; Slack user ID or `here`/`channel`/`everyone`/`all`; Discord numeric user ID, `&roleID` or `here`/`everyone`/`all`. Reminders are sent only with command-completion notifications (foreground and `-d`), not with `-file`. Per-channel delivery: WeCom sends the markdown report and then one extra short `text` message carrying `mentioned_list` / `mentioned_mobile_list`; Feishu prepends `<at>` tags to the card body and text fallback; DingTalk sets the `at` object and `@target` tokens; Slack prepends `<@ID>` / `<!here>` / `<!channel>`; Discord adds top-level `content` plus `allowed_mentions` | `MESSAGE_ROBOT='wecom@alice+13800138000:<key>'` parses and `-dry-run` prints the mention list; malformed targets (empty list, whitespace, invalid Slack/Discord IDs) are rejected at parse time; all five channels' payloads are covered by httptest unit tests |
| R17 | Add a parameter to kill a background `message` job (`-ps`/`-status` already exist) | `message -kill <id>` terminates a running background job started with `-d` (id = worker PID shown by `-ps`): on Unix SIGTERM is sent to the worker's process group so the worker and the wrapped command/children stop together; on Windows the process tree is terminated with `taskkill /T /F`; the worker still records the interrupted result and sends the normal notification; foreground jobs, finished jobs and unknown ids are rejected with exit `1`; `-kill` combined with `-d`/`-ps`/`-status`/`-file` or command arguments is a usage error (exit `2`) | `message -kill <id>` prints `message: sent termination signal to job <id>` and exits `0`; the job record ends `failed` with the interruption signal/exit code; `-ps` then shows the finished job; unknown/non-running/foreground jobs exit `1` with a clear error |

Constraints:

- **Reuse `MESSAGE_ROBOT`**: no new CLI parameter or credential variable; the extended prefix is still outbound-only;
- **Zero third-party dependencies**: standard library only (no mention library).

### 2.6 Additional requirements: capturing stdout/stderr into notifications (this round)

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R18 | Capture the command's stdout and stderr, preserve the original text formatting as far as possible, include both streams in the pushed message, and find the strictest message-size limit across all supported channels so that long output never makes the channel reject the message | Capture is on by default with no new flag: stdout and stderr are teed through pipes to the terminal and to an in-memory tail buffer (last 64 KiB per stream); ANSI escape sequences are stripped from the captured copy, while newlines/spaces/indentation/characters are preserved. Non-empty streams are rendered as separate labelled fenced code blocks (`stdout:` / `stderr:`) after the existing fields. The whole report is rendered within **4096 UTF-8 bytes** (the smallest single-message limit among WeCom 4096-byte markdown, Feishu text, DingTalk markdown, Slack text and Discord embed); when over the limit the output keeps its tail with a `… [truncated]` marker, and existing `Command`/`Host`/`Note` fields are head-trimmed as needed. No splitting into multiple messages | `message -- sh -c 'echo out; echo err >&2'` pushes a message containing separate `stdout` and `stderr` code blocks; terminal output is still streamed; ANSI sequences are stripped only from the captured copy; overlong output keeps its tail and every channel payload stays within 4096 UTF-8 bytes; unit tests cover ANSI stripping, tail truncation, UTF-8 safety, fence escaping and all five channel payloads |

Constraints:

- **Pipe + tee, not PTY**: stdio goes through pipes; programs that inspect `isatty` may disable colours or change buffering, which is accepted for cross-platform simplicity and zero dependencies;
- **Terminal output is not rewritten**: only the captured copy strips ANSI and applies truncation; the terminal still receives the original bytes;
- **Single-message budget**: the 4096-byte cap is a hard limit for the whole notification; the output may be shortened to fit and is never split across messages;
- **Output is untrusted text**: captured output is arbitrary command text and can contain secrets, so it is sent to the configured robots and rendered inside safe code fences.

### 2.7 Additional requirements: Note footer via MESSAGE_BODY (this round)

| # | Additional requirement | Interpretation | Acceptance point |
| --- | --- | --- | --- |
| R19 | Make `MESSAGE_BODY` control the value after `Note:` and move the Note line to the very bottom of the message as small muted footer text; when `MESSAGE_BODY` is empty show a default English text | The Note footer is rendered after stdout/stderr, always as the last block. A non-blank `MESSAGE_BODY` is the text after `Note:`; an empty/whitespace-only `MESSAGE_BODY` uses `This message was sent by message (https://github.com/taylor840326/message).` The footer counts inside the existing 4096-byte whole-message budget and is trimmed only when necessary. Channel-native muted rendering: WeCom gray `<font color="comment">`, Feishu card `note` element, Slack `context` block, Discord embed `footer`, DingTalk quote line | `-dry-run` and all five channel payloads place exactly one `Note:` line last, after any stdout/stderr blocks; default text appears when `MESSAGE_BODY` is unset/blank; unit tests cover default/custom note, footer position, each channel's footer form, and the 4096-byte budget |

Constraints:

- **No new CLI flag or environment variable**: `MESSAGE_BODY` remains the only input; the footer is part of the same single message, never a separate push;
- **Backward-compatible parsing**: existing `MESSAGE_BODY` values keep working and appear as the Note value (now as the trailing footer);
- **Budget unchanged**: the 4096 UTF-8 byte limit and tail-truncation rules still apply; long metadata is trimmed before the footer is dropped.

## 3. Implicit requirements (not written by the user, but a wrapper must have them)

These are the behavioural contracts of `time`-style tools; skipping them means breaking the user's script:

| # | Implicit requirement | Reason |
| --- | --- | --- |
| I1 | The child command's stdout/stderr are streamed through to the terminal verbatim — not rewritten or buffered for the terminal copy; a separate captured copy (ANSI stripped, last 64 KiB) is attached to the notification as described in R18 | Otherwise `message -- cmd \| grep x` breaks, and logs get garbled |
| I2 | `message`'s exit code must equal the wrapped command's exit code | Otherwise checks like `if message -- deploy; then` all become wrong |
| I3 | When the command is killed by a signal it must be distinguishable (`128+signal`), and stated in the message | OOM / timeout kills are routine in CI; `exit 137` and `exit 1` have different causes |
| I4 | A push failure must not affect the command's own exit code, nor hang the script | Robot outages (rate limiting, network) should not escalate into business failure; pushes need a timeout |
| I5 | Clear errors when the command does not exist / is not permitted | `message -- typo` must explain itself like a shell, instead of silently pushing an "exit code 1" |
| I6 | The token must not appear in logs, error messages, or any visible output outside of `ps` | `MESSAGE_ROBOT` holds credentials that can send messages directly |
| I7 | Argument parsing must not swallow the child command's arguments | In `message -- ls --version`, `--version` belongs to `ls` |

## 4. Non-goals

Explicitly out of scope, so that the thin shim does not grow into a platform:

- **No task scheduler**: no queueing, no retries, no auto-restart, no dependency graph; `-d` starts one background job and records it, nothing more;
- **No general-purpose process scanner / no log collection or upload**: job tracking covers only commands started by `message`; daemon output is written to a local per-job log file (never uploaded or rotated), and only the captured stdout/stderr tails (R18) are embedded in completion notifications;
- **No multi-level notification strategy** (one message at the end only; no different groups for success vs failure);
- **No Feishu signature verification** (robots must have "signature verification" disabled, see README); DingTalk signing is supported, but Slack/Discord interactive bots, callbacks and inbound messages are out of scope;
- **Does not take over shell semantics**: pipes, redirections and globs are not parsed — that is the shell's job, and `message` only receives the already-expanded argv.
- **No supervising or scanning arbitrary processes**: `-kill` only signals background jobs started by `message` with `-d`; there is no auto-restart or process supervision;
- **No bot-token / cloud-drive file delivery**: file upload only uses what the existing webhooks support; Feishu/DingTalk/Slack files requiring bot tokens, media credentials or drive APIs are out of scope, as are directories, archives and multiple files.

## 5. Acceptance criteria

Every item below can be re-checked in the corresponding place in this repository (the "Verification record" section of `03-architecture.md` gives the commands and results):

- [x] `message -- sh -c 'exit 7'` exits with `7`
- [x] After `message -- sh -c 'exit 7'` the group receives a message titled `❌ Command failed (exit code 7)`
- [x] `message -- <nonexistent command>` exits `127` with a clear message on stderr
- [x] When `MESSAGE_BODY` is unset or blank, the last block of the message is the default `Note:` footer; Note always follows stdout/stderr
- [x] With only `wecom` configured Feishu receives nothing; with only `feishu` configured WeCom receives nothing
- [x] With both configured they are sent concurrently, and a failure in one channel does not affect the other
- [x] `MESSAGE_ROBOT=garbage` reports an error and skips pushing; the command still runs normally and the exit code is unchanged
- [x] `-dry-run` prints the final rendering of both channels and makes no network requests
- [x] DingTalk, Slack and Discord endpoints are parsed from `MESSAGE_ROBOT` prefixes; DingTalk signing adds `timestamp` + HMAC-SHA256 `sign`; Slack/Discord require full URLs
- [x] Unit tests cover DingTalk/Slack/Discord success, protocol errors, redaction, and `-dry-run` rendering
- [x] After pushing `v0.1.0` the Release page has 6 platform artifacts and `checksums.txt`, all checksums pass
- [x] The darwin-arm64 binary downloaded from the Release prints `message v0.1.0` for `--version`
- [x] The layout is `cmd/message/main.go` + root package `message`, and no `internal/` exists in the repository
- [x] An external module imports this repository via `replace` and can compile and call `Execute` / `Report` / `SendAll` / `notify.ParseRobots`
- [ ] `message -file <path>` uploads to WeCom and Discord, skips Feishu/DingTalk/Slack with an explicit error, and returns `0`/`1` per the R15 exit rules
- [ ] `-file -dry-run` prints the file name/size for supporting channels and the unsupported reason for others, without network requests or secrets
- [ ] `MESSAGE_ROBOT='wecom@alice+13800138000:<key>'` and equivalent prefixes for Feishu/DingTalk/Slack/Discord parse into mention targets, and `-dry-run` lists them
- [ ] Malformed mention targets are rejected when `MESSAGE_ROBOT` is parsed
- [ ] Each channel's mention payload (WeCom extra text, Feishu `<at>`, DingTalk `at`, Slack mention tokens, Discord `content` + `allowed_mentions`) is covered by unit tests
- [ ] `message -kill <id>` terminates a running background job, the record ends `failed` with the interruption signal, and unknown/non-running/foreground jobs are rejected with exit `1`

- [x] `message -- sh -c 'echo out; echo err >&2'` pushes separate `stdout` and `stderr` code blocks while still streaming both streams to the terminal
- [x] ANSI escape sequences are stripped from the captured copy only; newlines, spaces, indentation and characters are preserved
- [x] Overlong stdout/stderr keeps the tail with a truncation marker and every channel payload stays within 4096 UTF-8 bytes
- [x] Captured output is covered by unit tests for ANSI stripping, tail capture, truncation, UTF-8 safety, fence escaping and all five channels
- [x] The `Note:` footer is always last, uses each channel's native muted style, and falls back to the default English text when `MESSAGE_BODY` is unset/blank
