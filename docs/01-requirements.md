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
| R4 | Message body contains: ① the executed command and its arguments ② start time ③ finish time ④ Note | The Note comes from the `MESSAGE_BODY` environment variable, empty if unset | All four fields present; when `MESSAGE_BODY` is unset the line stays empty instead of disappearing |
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

Constraints:

- **Behaviour semantics are unchanged**: CLI options, environment variables, the three renderings, exit-code mapping and push semantics are the same as v0.1.0; the layering is a move, not a rewrite. The user-visible wording is now English (R11), the only intentional change in this round.
- **Bump the minor version and publish v0.2.0**: the structural change alters the project layout and the exported surface (new referencable API), so per R7 tag `v0.2.0` and run the Release once; `Version` is still injected via `-ldflags`, defaulting to `dev`.
- **Language policy**: comments, logs, CLI text, debug output and commit messages are English from now on; the only remaining Chinese in code is the `MESSAGE_ROBOT` channel aliases (`企业微信`, `飞书`), kept so existing credentials keep working.
- **Re-cut of v0.2.0**: the v0.2.0 tag/Release is regenerated so that the English-first + documentation changes ship inside v0.2.0 (the previously published v0.2.0 Release is deleted and re-published from the new commit).

## 3. Implicit requirements (not written by the user, but a wrapper must have them)

These are the behavioural contracts of `time`-style tools; skipping them means breaking the user's script:

| # | Implicit requirement | Reason |
| --- | --- | --- |
| I1 | The child command's stdout/stderr are passed through verbatim — not captured, not rewritten, not buffered | Otherwise `message -- cmd \| grep x` breaks, and logs get garbled |
| I2 | `message`'s exit code must equal the wrapped command's exit code | Otherwise checks like `if message -- deploy; then` all become wrong |
| I3 | When the command is killed by a signal it must be distinguishable (`128+signal`), and stated in the message | OOM / timeout kills are routine in CI; `exit 137` and `exit 1` have different causes |
| I4 | A push failure must not affect the command's own exit code, nor hang the script | Robot outages (rate limiting, network) should not escalate into business failure; pushes need a timeout |
| I5 | Clear errors when the command does not exist / is not permitted | `message -- typo` must explain itself like a shell, instead of silently pushing an "exit code 1" |
| I6 | The token must not appear in logs, error messages, or any visible output outside of `ps` | `MESSAGE_ROBOT` holds credentials that can send messages directly |
| I7 | Argument parsing must not swallow the child command's arguments | In `message -- ls --version`, `--version` belongs to `ls` |

## 4. Non-goals

Explicitly out of scope, so that the thin shim does not grow into a platform:

- **No task scheduler**: no queueing, no retries, no daemon, no persisted task state;
- **No log collection**: nothing written to disk, command output is not uploaded (the Feishu text fallback does not carry the output either);
- **No multi-level notification strategy** (one message at the end only; no different groups for success vs failure);
- **No Feishu signature verification** (robots must have "signature verification" disabled, see README);
- **Does not take over shell semantics**: pipes, redirections and globs are not parsed — that is the shell's job, and `message` only receives the already-expanded argv.

## 5. Acceptance criteria

Every item below can be re-checked in the corresponding place in this repository (the "Verification record" section of `03-architecture.md` gives the commands and results):

- [x] `message -- sh -c 'exit 7'` exits with `7`
- [x] After `message -- sh -c 'exit 7'` the group receives a message titled `❌ Command failed (exit code 7)`
- [x] `message -- <nonexistent command>` exits `127` with a clear message on stderr
- [x] When `MESSAGE_BODY` is unset, the last line of the message is an empty `Note:`
- [x] With only `wecom` configured Feishu receives nothing; with only `feishu` configured WeCom receives nothing
- [x] With both configured they are sent concurrently, and a failure in one channel does not affect the other
- [x] `MESSAGE_ROBOT=garbage` reports an error and skips pushing; the command still runs normally and the exit code is unchanged
- [x] `-dry-run` prints the final rendering of both channels and makes no network requests
- [x] After pushing `v0.1.0` the Release page has 6 platform artifacts and `checksums.txt`, all checksums pass
- [x] The darwin-arm64 binary downloaded from the Release prints `message v0.1.0` for `--version`
- [x] The layout is `cmd/message/main.go` + root package `message`, and no `internal/` exists in the repository
- [x] An external module imports this repository via `replace` and can compile and call `Execute` / `Report` / `SendAll` / `notify.ParseRobots`
