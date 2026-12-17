# 03 · 架构

[English](../03-architecture.md) | 简体中文

本文回答「代码怎么组织、怎么扩展、怎么发出去」。设计取舍见 [02-design.md](02-design.md)。

## 1. 组件视图

```
┌──────────────────────────────────────────────────────────────────────┐
│                     cmd/message（main，仅接线）                      │
│                      main() → os.Exit(run(...))                      │
│         run 把 args 与 stdin/stdout/stderr 交给 message.Main         │
└───────┬──────────────────────────┬───────────────────────────────────┘
        │ os/exec（管道 + tee）    │ 调用
        ▼                          ▼
┌───────────────┐        ┌──────────────────────────────────────────────┐
│ 被包装的命令   │        │              notify（公开库）                │
│ 任意程序       │        │  ParseRobots → []Endpoint                    │
│ stdin；stdout/ │        │  Message.Text()/Markdown()/CardBody()        │
│ stderr → 管道  │        │  Endpoint.Send(ctx)                          │
│ → 终端 + 捕获  │        │                                              │
└───────────────┘        └───────┬───────────────────────┬──────────────┘
                                 ▼                       ▼
   ┌──────────────┬──────────────┬──────────────┬──────────────┬──────────────┐
   ▼              ▼              ▼              ▼              ▼
企业微信 webhook 飞书 webhook  钉钉 webhook   Slack webhook  Discord webhook
 ?key=<key>     /hook/<token> robot/send?... /services/...  /api/webhooks/...
```

两条数据流在 `message.Main` 里交汇，`notify` 完全不知道「命令是怎么跑的」，`message` 也完全不知道「消息是怎么发出去的」，`cmd/message` 什么都不知道——它只把进程的 stdio 与退出码交给 `message.Main`。这是本项目的唯一分层。

## 2. 目录与职责

```
message/
├── cmd/
│   └── message/
│       ├── main.go              # package main：main() → os.Exit(run(...))，run 转发给 message.Main
│       └── main_test.go         # CLI 级测试：flag/help/--/退出码/dry-run
├── message.go                   # package message：Version、usageText、Main（CLI 编排）
├── exec.go                      # Result、Execute/ExecuteWith、ExitStatus、Hostname、管道捕获
├── shell.go                     # JoinCommand、ShellQuote
├── send.go                      # Report、SendAll、SendFiles、Notify、PrintDryRun、PrintFileDryRun
├── jobs.go                      # 任务登记表（StateDir、SaveJob/ReadJob/ListJobs、stale 检测）
├── proc_unix.go                 # ProcessAlive：kill(pid, 0)；terminateJob：向进程组发 SIGTERM
├── proc_windows.go              # ProcessAlive：OpenProcess + GetExitCodeProcess；terminateJob：taskkill /T /F
├── daemon.go                    # spawnDaemon、后台子进程环境标记
├── daemon_unix.go               # setsid 属性
├── daemon_windows.go            # detached 进程组 / 隐藏窗口属性
├── capture.go                   # stdout/stderr 管道捕获、ANSI 剥离、每流 64 KiB 尾部上限
├── capture_test.go              # 捕获、ANSI 剥离、UTF-8 与尾部测试
├── jobs_test.go                 # 任务登记表单测
├── shell_test.go                # JoinCommand/ShellQuote 单测
├── exec_test.go                 # 执行器：退出码、启动失败、空 argv
├── send_test.go                 # Report 映射、SendAll 下标对齐、dry-run 渲染
├── notify/                      # 公开通知包（原 internal/notify）
│   ├── notify.go                # 模型、渲染、配置解析、HTTP 传输、脱敏
│   ├── wecom.go                 # 企业微信协议（markdown 消息）
│   ├── feishu.go                # 飞书协议（卡片 + 文本回退）
│   ├── dingtalk.go              # 钉钉 markdown + 可选 HMAC-SHA256 加签
│   ├── slack.go                 # Slack mrkdwn Incoming Webhook
│   ├── discord.go               # Discord embed 频道 Webhook + multipart 文件上传
│   ├── render.go                # 共享渲染器、4096 字节预算、字段裁剪、输出代码块
│   ├── render_test.go           # 输出渲染/截断与各渠道 payload 上限测试
│   ├── file.go                  # File、Endpoint.SendFile/SupportsFile/FileSupportError
│   ├── file_test.go             # 文件上传协议/校验测试
│   ├── mentions_test.go         # @ 提醒解析/payload 测试
│   └── notify_test.go           # 五渠道 httptest 协议测试
├── go.mod                       # module github.com/taylor840326/message，go 1.22，零依赖
├── docs/                        # 英文主文档（本页的中文镜像在 docs/zh-CN/）
├── .github/workflows/
│   ├── ci.yml                   # gofmt + vet + test -race + build
│   └── release.yml              # tag v* → 6 平台构建 → Release
├── Makefile                     # check / build / dist / clean（build 目标为 ./cmd/message）
├── README.md                    # 英文首页，顶部语言切换
├── README.zh-CN.md              # 简体中文首页
└── LICENSE
```

依赖方向严格单向：`cmd/message` → `message` → `notify`；`notify` 不 import 上层，也不 import 任何第三方包（只有标准库）。根目录没有 `main.go`，也没有 `internal/`——这两点正是「可被外部模块 import」的结构前提（需求 R9/R10）。

## 3. 数据模型

```go
// package message（根包，可 import）
type Result struct {                // 一次命令执行的结果
	Command  string
	Host     string
	Start    time.Time
	End      time.Time
	ExitCode int
	Signal   string
	Stdout   string // 捕获的 stdout 尾部（已剥离 ANSI，<= 64 KiB）
	Stderr   string // 捕获的 stderr 尾部（已剥离 ANSI，<= 64 KiB）
}
func (r Result) Duration() time.Duration
func (r Result) Succeeded() bool

// package notify（公开通知包）
type Kind string                    // "wecom" | "feishu" | "dingtalk" | "slack" | "discord"
const (KindWeCom, KindFeishu, KindDingTalk, KindSlack, KindDiscord)

type Endpoint struct {              // 一个已配置的机器人
	Kind     Kind
	Key      string   // 机器人 key/token，或整条 webhook URL
	Mentions []string // 来自 `<channel>@a+b:` 前缀的可选提醒目标
}

type File struct {                  // 要上传的本地文件
	Path string
	Name string
	Size int64
}

func (e Endpoint) SupportsFile() bool
func (e Endpoint) FileSupportError() error
func (e Endpoint) SendFile(ctx context.Context, f File) error

type Message struct {               // 一次命令执行的完整结果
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

- `Result` 与 `notify.Message` 的边界：`Result` 是「执行事实」，`Message` 是「渲染输入」；`Report(res, note)` 做一次显式转换，避免两个包互相 import；
- `Endpoint.Key` 保存裸 key/token、`token:secret`（钉钉）或完整 webhook URL，由 `webhookURL()` 归一；钉钉加签在其发送器内处理，Slack/Discord 在解析时就要求完整 URL；
- `Endpoint.Mentions` 保存从 `<channel>@<target>[+<target>]:<value>`（或 JSON 键形式）解析并归一化的提醒目标；`ParseRobots` 通过 `normalizeMentionTarget` 按渠道校验目标、拒绝非法值，并对同一渠道+key 的重复片段合并去重提醒列表；
- `Message` 是不可变的 DTO：`Send` 只读，所有渲染方法（Text/Markdown/CardBody 以及 DingTalkMarkdown/SlackMarkdown/discordEmbed）都由同一个 `fields()` 派生，保证所有渠道与 dry-run 看到的是同一份事实；每个渠道都以由 `noteLine()` 生成的 Note footer 结束（`MESSAGE_BODY`，未设置或空白时回退到 `DefaultNote`），使用渠道的弱化样式（企业微信 `<font color="comment">`、钉钉 markdown 引用、飞书 `note` 元素、Slack `context` block、Discord embed `footer`，纯文本渠道为普通文本）。
- `Result.Stdout`/`Stderr` 与 `Message.Stdout`/`Stderr` 保存捕获尾部（每流最多 64 KiB，已剥离 ANSI 控制序列，非法 UTF-8 替换为 U+FFFD）。每条发出的消息把非空流渲染为独立的 `stdout:` / `stderr:` 围栏代码块：保留原有换行、空格与缩进，需要截断时保留尾部，并用 `… [truncated]` 标记被截部分。Note footer 始终位于输出代码块之后，是通知的最后一段。
- 消息大小统一受 `notify.MaxMessageBytes = 4096` UTF-8 字节约束（最严厉的渠道限制，企业微信 markdown）。`notify/render.go` 为输出代码块预留空间，必要时拟合/裁剪 `Command`/`Host` 与末尾 Note footer，把剩余预算在 stdout 与 stderr 之间分配以保留两边尾部，按输出中最长反引号连续段加长围栏，并用最终前缀字节守卫防止 mention 前缀撑破预算。Discord 在顶层 mention content 与 embed 之间共享同一预算（`embedTextLen` <= 4096 - len(content) - 1）。消息不会拆分成多条推送。
- `File` 是文件上传的对应模型：`Path` 必填，`Name` 缺省取 `filepath.Base(Path)`，`Size` 在 `os.Stat` 校验普通文件时填充。`SupportsFile()` 仅对企业微信与 Discord 为 true；`FileSupportError()` 给其他渠道返回明确原因，`SendFile` 对不支持的端点直接拒绝、不发请求。

任务登记表（根包）：

```go
type Job struct {
	ID       string     `json:"id"`        // 子进程 PID 的十进制字符串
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

状态布局：`<StateDir>/jobs/<pid>.json`（原子 rename，目录 `0700`、文件 `0600`）与后台任务的 `<StateDir>/logs/daemon-<unixnano>.log`。`StateDir` 为 `$MESSAGE_STATE_DIR` 或 `~/.message`。

## 4. 关键时序

### 4.1 正常执行

```
shell          message               子进程              notify             webhook
  │  message -- make -j8 │              │                  │                  │
  ├──────────────────────►│ exec.Start：stdout/stderr 各一个 os.Pipe
  │                       ├─────────────►│                  │                  │
  │  （每条流一个 goroutine，把原始字节 tee 到终端 writer 与有上限的
  │    ANSI 剥离捕获器）
  │                       │  Wait()      │                  │                  │
  │                       │◄─────────────┤ exit 0           │                  │
  │                       ├─ ParseRobots ────────────────►  │                  │
  │                       ├─ Send(并发) ──────────────────►│ POST ───────────►│
  │                       │              │                  │◄──── 200 ok ─────┤
  │◄────── exit 0 ────────┤              │                  │                  │
```

stdout 与 stderr 使用独立 `os.Pipe`，保证两条流可区分；终端仍收到原始输出，同时每条流的捕获尾部（最多 64 KiB、已剥离 ANSI）随通知附带。`Wait` 后执行器最多等待 200ms 让管道拷贝 goroutine 排空；捕获失败被忽略，绝不改变子命令退出码。由于子进程看到的是管道而非 TTY，依赖 `isatty` 的程序可能关闭颜色或改变缓冲行为。

### 4.2 推送失败

```
message ── Send ──► 404/timeout ──► 收集错误 ──► stderr 打印 ──► 仍然 exit <子命令退出码>
```

推送链路对退出码**没有任何写权限**：`SendAll` 只把错误返回到下标对齐的切片里，`Main` 打印后仍然 `return res.ExitCode`。

### 4.3 后台执行（`-d`）

```
shell            message（父进程）        worker（同一个二进制）         job log
  │ message -d -- cmd   │
  ├────────────────────►│ spawnDaemon
                        ├──── 以 _MESSAGE_DAEMON=1 重新 exec 自身 ──────────────►│
                        │     _MESSAGE_LOG_PATH=<log>、setsid/detached
                        │     stdin=/dev/null，stdout/stderr → log
  │◄─ job id + log path ┤                       │ 写 Job{running}
                        │                       ├ ExecuteWith(cmd) ──► 子命令
                        │                       │ 更新 Job{completed/failed}
                        │                       ├ Report / SendAll / dry-run
  │◄─ exit 0 ───────────┤                       │◄──── exit code ───────────┤
                        │                       │（worker 退出）
```

`-d` 模式下父进程不执行命令，只启动 worker 后退出 `0`；worker 的任务记录与日志才是持久结果。

### 4.4 前台任务记录

```
message（前台）：写 Job{running} → ExecuteWith → 更新 Job{completed|failed} → Report → SendAll → 以子命令退出码退出
```

任务登记失败（记录写不进去）只打印到 stderr，不阻塞命令执行，也不改变其退出码。

### 4.5 文件发送（`-file`）

```
message -file path            notify.SendFiles                    webhook
  ├ 校验普通文件                                                        │
  ├ ParseRobots（MESSAGE_ROBOT）                                        │
  ├ dry-run → PrintFileDryRun 后退出 0/1（不发请求）                    │
  └ SendFiles（并发，每渠道独立 timeout context） ─────────────────────►│
        ├ SupportsFile? 否 → FileSupportError → skipped 行              │
        ├ 企业微信：upload_media（multipart `media`）→ media_id → msgtype=file │
        └ Discord：multipart payload_json + files[0] → 2xx 即成功       │
  ◄─ 下标对齐 []error → delivered/skipped/failed 行 → 退出 0/1          │
```

`-file` 是互斥模式，在 `-ps`/`-status` 之前处理：不启动命令、不写任务记录。仅当至少一个支持渠道发送成功且无支持渠道失败时退出 `0`；仅配置了不支持渠道时退出 `1`，并为每个渠道打印跳过原因。

### 4.6 终止后台任务（`-kill`）

```
message -kill ID   → ReadJob + refreshJob
                     ├ 未知 → 退出 1
                     ├ 状态非 running 或无 LogPath（前台任务）→ 退出 1
                     └ terminateJob(pid)：Unix kill(-pid, SIGTERM) [ESRCH → kill(pid, SIGTERM)]
                                          Windows taskkill /PID pid /T /F
                         → 打印已发送提示，退出 0（不等待）
worker 收到 SIGTERM → 信号转发器转发给子进程 → WaitStatus
                         → recordJobResult（failed、signal、128+signal）→ Report → SendAll
```

`-kill` 不执行命令，在 `-file` 之后检查（`-file` 会将其视为冲突参数拒绝）。发信号是异步的：成功仅表示信号已发出，不表示任务已经结束。拒绝情况退出 `1`；参数冲突与位置参数退出 `2`。

### 4.7 输出渲染与大小预算

```
捕获的 stdout/stderr（64 KiB 尾部、无 ANSI、合法 UTF-8）
  → fields() + 为输出代码块预留 512 字节
  → stdout/stderr 渲染为独立围栏代码块（裁剪时保留尾部）
  → 追加 Note footer（MESSAGE_BODY 或 DefaultNote）作为最后一段
  → 仍超过 4096 字节：裁剪 Command/Host 与 Note footer、收缩输出尾部，
    每处裁剪标记 "... [truncated]"，最后执行前缀字节守卫
  → 渠道 payload 保持在 4096 字节统一预算内（不拆分消息）
```

`PrintDryRun` 使用同一渲染器，因此 dry-run 与真实推送展示相同的输出段落和截断行为。

## 5. 错误模型

| 层 | 错误来源 | 处理方式 | 对用户可见性 |
| --- | --- | --- | --- |
| 参数层 | flag 解析失败 | usage + exit 2 | stderr |
| 启动层 | 命令不存在/无权限 | exit 127 + 明确提示 | stderr |
| 执行层 | 退出码/信号 | 折算为数字，不打印 | 消息体 + 退出码 |
| 配置层 | `MESSAGE_ROBOT` 非法 | 打印后跳过推送，退出码不变 | stderr |
| 传输层 | HTTP 非 200 / 业务 errcode / 超时 | 聚合并排序打印，退出码不变 | stderr |
| 渲染层 | JSON 编码失败 | 基本不可能（纯结构体）；失败计入该渠道错误 | stderr |
| 输出捕获层 | 每流输出超 64 KiB / ANSI 控制序列 / 非法 UTF-8 / 管道读取错误 | 仅保留尾部、剥离 ANSI、非法字节替换为 U+FFFD；捕获错误忽略 | 消息体（捕获尾部） |
| 消息大小层 | 渲染后消息将超过 4096 字节统一预算 | 预留输出空间、拟合/裁剪 Command/Host 与 Note footer、保留两条输出尾部、加截断标记、最终前缀守卫；绝不拆成多条消息 | 消息体 |
| 任务登记层 | 状态目录不可写 / 记录写入失败 | 打印到 stderr，命令继续执行；`-ps`/`-status` 返回 `1` | stderr |
| 后台层 | `-d` 启动 worker 失败 | 打印 `message: cannot start in background: ...`，退出 `1` | stderr |
| 文件层 | 路径不存在/为目录/未设置 `MESSAGE_ROBOT`/`-file` 参数冲突 | 明确报错退出 `1`（参数冲突退出 `2`）；不支持渠道跳过并给出原因 | stderr |
| 文件上传层 | 上传 HTTP/errcode 错误、企业微信超 20 MiB、渠道不支持 | 逐渠道错误/跳过打印；支持渠道失败或没有任何支持渠道时退出 `1` | stderr |
| 任务终止层 | 未知 id / 非运行中或前台任务 / 发信号失败 | 打印明确错误并退出 `1`；参数冲突退出 `2` | stderr |

原则：**错误只降级，不升级**——任何一层出错都不会改变「被包装命令」的语义。

## 6. 安全模型

| 资产 | 风险 | 对策 |
| --- | --- | --- |
| 机器人 token | 出现在错误日志、`-dry-run` 输出、进程参数 | token 只从环境变量读（不进 argv）；错误串统一 `redactURL`；`Endpoint.Redacted()` 输出 `企业微信:****`；`*url.Error` 被剥壳 |
| GitHub Actions 凭证 | workflow 被滥用改写发布 | `ci.yml` 只读权限；`release.yml` 只给 `contents: write`，且仅 tag 触发 |
| 供应链 | 依赖投毒 | 运行时零第三方依赖；CI 只使用官方 action（`actions/*`）与 `softprops/action-gh-release` |
| 误发到错误机器人 | 裸 token 被猜成另一渠道 | 解析器拒绝无渠道前缀的 token（设计 D9） |
| @ 目标填错 | 把用户名当 ID/手机号粘贴，或格式错误导致提醒无人收到 | 解析阶段按渠道校验目标（Slack/Discord ID 形式、拒绝空值与空白）；`MESSAGE_ROBOT` 非法时报错并跳过推送 |
| 任务记录与后台日志 | 命令行、输出与通知内容落盘 | 状态目录 `0700`、文件 `0600`；token 只存在于 `MESSAGE_ROBOT`，不会写入任务记录或日志（dry-run 渲染的内容本身不含 token） |
| 上传文件内容 | 文件内容或 Webhook URL 误入日志/输出 | `-dry-run` 只打印文件名与大小、不打印内容；上传错误/跳过行经 `Endpoint.Redacted()`；只读取显式 `-file` 路径 |
| 捕获的命令输出 | 被包装命令打印的密钥进入聊天群；无上限输出可能耗尽内存 | 捕获有上限（每流 64 KiB），剥离 ANSI 并净化 UTF-8；仅推送最后约 4096 字节预算；输出不写入任务记录；操作者应避免向 stdout/stderr 打印凭据 |

## 7. 构建与发布架构

```
                 push main / PR                    push tag v*
                       │                                │
                       ▼                                ▼
              ┌─────────────────┐              ┌─────────────────────────┐
              │      ci.yml     │              │       release.yml       │
              │ gofmt (失败即停) │              │ matrix: 3 OS × 2 arch   │
              │ go vet          │              │  CGO_ENABLED=0            │
              │ go test -race   │              │  -trimpath -ldflags -s -w │
              │ go build        │              │  -X message.Version=…     │
              └─────────────────┘              └────────────┬────────────┘
                                                             │ upload-artifact
                                                             ▼
                                              ┌─────────────────────────┐
                                              │ release job             │
                                              │ download 全部 artifact   │
                                              │ sha256sum > checksums   │
                                              │ gh-release 创建 Release  │
                                              └─────────────────────────┘
```

产物命名：`message-<tag>-<os>-<arch>`；Windows 打 `.zip`，其余 `.tar.gz`；压缩包内是单个可执行文件（Windows 带 `.exe`）。

版本注入链路：`git tag` → `GITHUB_REF_NAME` → `-X github.com/taylor840326/message.Version=v0.1.0` → `message --version` 输出 `message v0.1.0`。本地 `make build` 时退化为 `git describe --tags --always --dirty`。变量必须导出且位于根包，`cmd/message` 与外部库才能共享同一个值。

## 8. 扩展点

新增一个渠道（仓库里已有企业微信/飞书/钉钉/Slack/Discord），改动面固定在五处（若该渠道的 Webhook 支持上传文件，还需同步 `notify/file.go` 的 `SupportsFile`/`SendFile`）：

1. `notify.go`：`Kind` 增加常量；
2. `notify.go`：`normalizeKind` / `kindFromURL` / `webhookURL` / `kindName` / `Send` 分支（key 带 URL secret 时同步更新脱敏）；
3. 新增 `notify/<vendor>.go`：实现 `send<X>(ctx, Message) error`（以及该渠道专用渲染），遵循「非 200 或业务错误码非 0 即报错」的约定；
4. `notify_test.go`：httptest 覆盖成功、错误码、解析与脱敏；
5. README/docs：环境变量写法与协议说明。

新增消息字段：在 `Message` 加字段 → `fields()` 插入位置 → 三种渲染自动生效 → 补渲染单测。**不要**在 `wecom.go`/`feishu.go` 里各自拼字段，否则三种渲染会漂移。Note footer 有意不作为 `fields()` 条目：它走 `notify/render.go` 末尾的 `renderFooter` 路径，确保所有样式都把它放在最后一段，且为空/空白时回退到 `DefaultNote`。

新增或修改渲染段落/大小规则：在 `notify/render.go` 的共享引擎（`renderWith`、`formatOutputSection`、字段拟合）中扩展，并在 `notify/render_test.go` 覆盖；所有通知样式与 dry-run 都走同一套 4096 字节预算和截断辅助函数。

新增 CLI 选项：`message.Main` 里 `fs.Bool/Duration`（`cmd/message` 只接线，不放 flag），注意保持「解析到第一个非选项参数即停止」的行为（设计 D11）。

新增任务字段：在 `jobs.go` 的 `Job` 加字段，并（若需在 `-status` 展示）同步 `message.go` 的格式化输出；`-ps` 保持固定表头。平台相关进程/后台原语放在带 build tag 的 `proc_<os>.go` / `daemon_<os>.go`，新增平台需要实现 `ProcessAlive`、`terminateJob` 与 `daemonSysProcAttr`。`-kill` 依赖平台 `terminateJob(pid)` 原语。

新增渠道的 @ 提醒支持：在 `notify.go` 的 `normalizeMentionTarget` 扩展其目标格式；在对应 `send<X>` payload 中渲染提醒（飞书/钉钉前置或内联；Slack/Discord 按需加 content 与 allowed_mentions）；并在 `notify/mentions_test.go` 补该渠道 case。

## 9. 验证记录

### 9.1 v0.1.0（发布前）

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| 格式 / 静态检查 / 单测 | `make check` | 全部通过 |
| 六平台交叉编译 | `make dist` | 6 个压缩包 + `checksums.txt` |
| 退出码透传 | `message -- sh -c 'exit 7'` | 退出码 `7` |
| 版本注入 | 下载 Release 的 darwin-arm64 包后执行 `./message-v0.1.0-darwin-arm64 --version` | `message v0.1.0` |
| CI | push main 触发的 Actions run | success |
| Release | push tag `v0.1.0` 触发的 Actions run | success，6 个产物 + checksums |
| 产物完整性 | `gh release download && sha256sum -c checksums.txt` | 6 个文件全部 `OK` |

### 9.2 结构调整 → v0.2.0

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| 格式 / 静态检查 / 单测 | `make check` | 3 个包全部通过 |
| 入口路径 | `go build -o bin/message ./cmd/message && ./bin/message -version` | `message <git describe>` |
| 行为不变 | `message -dry-run -- sh -c 'echo build-ok'` / `MESSAGE_ROBOT= message -- sh -c 'exit 7'` | 渲染逐字一致；退出码 `7` |
| 六平台交叉编译 | `make dist` | 6 个压缩包 + `checksums.txt` |
| 外部可引用 | 临时模块 `replace` 到本仓库，编译并调用 `Execute/Report/SendAll/notify.ParseRobots` | 编译、运行均通过 |
| 结构约束 | `ls internal` / `ls main.go` | 均不存在；`go doc .` 列出全部导出 API |

> 本节记录结构调整后的自检结果；v0.1.0 的发布记录仍以 9.1 为准，v0.2.0 的 Release 验证见 9.3。

### 9.3 v0.2.0（发布后）

| 检查项 | 命令 / run | 结果 |
| --- | --- | --- |
| CI | push main 触发 run `49218768495` | success（cache 恢复告警为无害噪声：零依赖无 `go.sum`） |
| Release | push tag `v0.2.0` 触发 run `49218773419` | success，6 个产物 + `checksums.txt` |
| 产物完整性 | `gh release download v0.2.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全部 `OK` |
| 版本注入 | `./message-v0.2.0-darwin-arm64 --version` | `message v0.2.0` |
| 行为不变 | 发布二进制 `-dry-run`（企业微信/飞书双渠道渲染）；`-- sh -c 'exit 7'` | 渲染结构与 v0.1.0 一致（该次发布文案仍为中文，9.4 重打后改为英文）；退出码 `7` |

### 9.4 v0.2.0（重打，英文优先）

| 检查项 | 命令 / run | 结果 |
| --- | --- | --- |
| CI | 英文优先改动 push main 触发的 run `49219771252` | success（cache 恢复告警为无害噪声：零依赖无 `go.sum`） |
| Release | 删除旧 tag/Release 后重新发布 `v0.2.0` 的 run `49219919387` | success，6 个产物 + `checksums.txt` |
| 产物完整性 | `gh release download v0.2.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全部 `OK` |
| 版本注入 | 发布二进制 `-version` | `message v0.2.0` |
| 英文输出 | 发布二进制 `-dry-run` / `-h`；`-- sh -c 'exit 7'` | 全英文渲染（双渠道）；退出码 `7` |

### 9.5 任务跟踪与后台模式（本地验证，尚未发布）

| 检查项 | 命令 | 结果 |
| --- | --- | --- |
| 格式 / 静态检查 / 单测 | `make check` | 3 个包全部通过（含新增 `jobs_test.go` 与后台 CLI 测试） |
| 交叉编译 | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | 通过（Unix 与 Windows 进程/后台实现均能编译） |
| 前台任务记录 | `MESSAGE_STATE_DIR=<tmp> message -dry-run -quiet -- sh -c 'echo fg'` 后执行 `-ps` | `completed`、退出码 0、记录命令行、日志 `-` |
| 后台模式 | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY=demo message -d -dry-run -- sh -c 'echo hi-from-daemon; sleep 2; exit 3'` | 父进程立即返回并打印任务 id + 日志路径；`-ps` 立即显示 `running`，2 秒后显示 `failed`/`3`/`2s`；日志包含命令输出与完整英文 dry-run 渲染；`-status` 结束时显示 failed/退出码 3/结束时间 |
| stale 检测 | 单测 `TestListJobsMarksStale`（用 `sh -c exit 0` 取得的死 PID） | 记录变为 `stale`，`Duration()` 为 0 |

### 9.6 v0.3.0（任务跟踪与后台模式）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main 触发 run `49760017345` | success |
| Release | push tag `v0.3.0` 触发 run `49760025327` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.3.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.3.0-darwin-arm64 -version` | `message v0.3.0` |
| 任务跟踪 + `-d` | `MESSAGE_STATE_DIR=<tmp> ./message-v0.3.0-darwin-arm64 -dry-run -quiet -- sh -c 'echo fg'` 后 `-ps`；`-d -dry-run -- sh -c 'echo bg; sleep 0.5; exit 4'` 后 `-ps` | 前台记录 `completed`/0；后台记录先 `running`，随后 `failed`/4 且带日志路径；日志含输出 |

### 9.7 钉钉 / Slack / Discord 渠道（本地验证，尚未发布）

| 检查 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / 静态检查 / 单测 | `make check` | 3 个包全绿（新增钉钉/Slack/Discord 协议、解析、脱敏、加签与 dry-run 测试） |
| 交叉编译 | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | 通过（未新增平台相关代码） |
| dry-run 渲染 | `MESSAGE_ROBOT=dingtalk:demo:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T message -dry-run -- sh -c 'echo ok'` | 三个渠道均渲染纯文本，钉钉与 Slack 带 markdown 段，未打印 secret |

### 9.8 v0.4.0（钉钉 / Slack / Discord 渠道）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `6212ea5` 触发 run `49761955440` | success |
| Release | push tag `v0.4.0` 触发 run `49761962787` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.4.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.4.0-darwin-arm64 -version` | `message v0.4.0` |
| 新渠道渲染 | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=dingtalk:demo:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T ./message-v0.4.0-darwin-arm64 -dry-run -- sh -c 'echo ok'` | 钉钉/Slack/Discord 纯文本及钉钉/Slack markdown 均渲染，未打印 secret |

### 9.9 文件发送（`-file`，本地验证，尚未发布）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / vet / 单测 / race | `go build ./... && go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | 3 个包全部通过（含 `notify/file_test.go` 与文件模式 CLI 测试） |
| 交叉编译 | `GOOS=linux GOARCH=amd64 go build ./...` / `GOOS=windows GOARCH=amd64 go build ./...` | 通过 |
| dry-run（混合渠道） | `MESSAGE_ROBOT='wecom:demo,feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T' message -dry-run -file report.txt` | 企业微信/Discord 打印 `File: report.txt` 与 `Size: 6 bytes`；飞书/钉钉/Slack 打印 `(unsupported)` 与原因；退出 `0`；未打印 secret |
| dry-run（仅不支持渠道） | `MESSAGE_ROBOT='feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S' message -dry-run -file report.txt` | 三个渠道均跳过并给出原因，退出 `1` |
| 参数冲突 | `-file report.txt -d -- true` / `-file report.txt -ps` | 打印 `message: -file cannot be combined with -d, -ps or -status`，退出 `2` |
| 文件缺失/目录 | `-file /tmp/no-such-file` / `-file /tmp` | stderr 明确报错，退出 `1` |

### 9.10 v0.5.0（文件发送 `-file`）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `d14919a` 触发 run `49764110311` | success |
| Release | push tag `v0.5.0` 触发 run `49764102909` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.5.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.5.0-darwin-arm64 -version` | `message v0.5.0` |
| 文件 dry-run | `MESSAGE_ROBOT='wecom:demo,feishu:tok,dingtalk:tok:sec,slack:https://hooks.slack.com/services/T/B/S,discord:https://discord.com/api/webhooks/1/T' ./message-v0.5.0-darwin-arm64 -dry-run -file report.txt` | 企业微信/Discord 显示 `File: report.txt` + `Size: 6 bytes`；其余显示 `(unsupported)` 与原因；退出 `0`；未打印 secret |
| 仅不支持渠道 | `MESSAGE_ROBOT='feishu:tok' ./message-v0.5.0-darwin-arm64 -dry-run -file report.txt` | 跳过并给出原因，退出 `1` |

### 9.11 通过 `MESSAGE_ROBOT` 的 @ 提醒人（v0.6.0 发布前本地验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / vet / 单测 / race | `go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | 3 个包全通过（含 `notify/mentions_test.go` 的解析/校验/payload 与 dry-run 提醒渲染测试） |
| 交叉编译 | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | 通过 |
| 提醒 dry-run | `MESSAGE_ROBOT='wecom@alice+13800138000:key,feishu@ou_xxx:tok,dingtalk@13800138000+u2:dt:sec,slack@U012AB3CD:https://hooks.slack.com/services/T/B/S,discord@123456789012345678:https://discord.com/api/webhooks/1/T' message -dry-run -- sh -c 'echo hi; exit 0'` | 每个渠道打印 `mentions: ...`；企业微信显示额外 `mention reminder` 预览；未打印 secret |
| 非法目标 | `wecom@:abc`、`feishu@bad!id:tok`、`slack@alice:<url>`、`discord@notanid:<url>` | 解析阶段明确报错（单测也覆盖） |


### 9.12 v0.6.0（发布验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `807c4f9` 触发 run `49777922729` | success |
| Release | push tag `v0.6.0` 触发 run `49777933582` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.6.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.6.0-darwin-arm64 -version` | `message v0.6.0` |
| 提醒 dry-run 冒烟 | `MESSAGE_ROBOT='wecom@alice:key,feishu:tok,dingtalk@13800138000:tok:sec,slack@U012AB3CD:https://hooks.slack.com/services/T/B/S,discord@123456789012345678:https://discord.com/api/webhooks/1/T' ./message-v0.6.0-darwin-arm64 -dry-run -- sh -c 'echo release-check; exit 7'` | 4 个配置提醒的渠道打印 `mentions:` 行，企业微信显示提醒预览，未打印 secret，退出码 `7` |

### 9.13 `-kill` 终止后台任务（v0.7.0 发布前本地验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / vet / 单测 / race | `go test ./... && go vet ./... && go test -race ./... && gofmt -l .` | 3 个包全通过，含新增 `-kill` CLI 测试与 `TestKillDaemon` |
| 交叉编译 | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | 通过 |
| 终止运行中后台任务 | `TestKillDaemon`：`message -d -dry-run -- sh -c 'echo kill-me; sleep 30; echo should-not-finish'`，等日志出现 `kill-me` 后 `message -kill <job>` | 打印 `message: sent termination signal to job <job>`；记录最终 `failed`、signal `terminated`、退出码 `143`；worker 退出，命令未继续执行 |
| 拒绝情况 | `-kill 999999` / `-kill <已完成 id>` / `-kill <前台 id>` / `-kill 123 -d` / `-kill 123 -- echo hi` | 未知/非运行中/前台退出 `1` 并明确报错；参数冲突退出 `2` |

### 9.14 v0.7.0（发布验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `02750b0` 触发 run `49778919936` | success |
| Release | push tag `v0.7.0` 触发 run `49778929051` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.7.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.7.0-darwin-arm64 -version` | `message v0.7.0` |
| `-kill` 冒烟 | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo ./message-v0.7.0-darwin-arm64 -d -dry-run -- sh -c 'echo kill-smoke; sleep 20; echo after'` 后 `-kill <job>` | 打印 `message: sent termination signal to job <job>`；`-status` 显示 `failed`、退出码 `143`、signal `terminated`；`-kill 999999` 打印 `not found` 并退出 `1` |

### 9.15 通知中附带捕获的 stdout/stderr（R18，下一版本发布前本地验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / vet / race 测试 | `gofmt -l . && go vet ./... && go test -race ./...` | `gofmt` 无输出；vet 通过；3 个包全通过，含新增捕获/渲染测试（ANSI 剥离、64 KiB 尾部上限、UTF-8 边界、反引号围栏、五渠道长字段与提醒下的 4096 字节预算、Discord embed 预算） |
| 交叉编译 | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | 通过 |
| dry-run E2E | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo message -dry-run -- sh -c 'printf "out line 1\n  indented\n"; printf "err line\033[31m red\033[0m\n" >&2; exit 7'` | 退出码 `7`；独立 `stdout:` / `stderr:` 围栏代码块保留缩进；ANSI 颜色被剥离（`err line red`）；dry-run 退出码不变 |

### 9.16 v0.8.0（发布验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `6569363` 触发 run `50028668754` | success |
| Release | push tag `v0.8.0` 触发 run `50028677108` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.8.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK` |
| 版本注入 | `./message-v0.8.0-darwin-arm64 -version` | `message v0.8.0` |
| 捕获输出 dry-run 冒烟 | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo ./message-v0.8.0-darwin-arm64 -dry-run -- sh -c 'printf "release-out\n  keep-indent\n"; printf "release-err\n" >&2; exit 7'` | 退出码 `7`；独立 `stdout:` / `stderr:` 代码块，缩进保留 |

### 9.17 通过 MESSAGE_BODY 控制 Note footer（R19，下一版本发布前本地验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| 格式 / vet / 单测 / race | `gofmt -l . && go vet ./... && go test ./... && go test -race ./...` | `gofmt` 无输出；vet 通过；3 个包全通过，含新增默认/自定义 Note footer、渠道 footer 样式与 Slack block 测试 |
| 交叉编译 | `GOOS=linux go build ./...` / `GOOS=windows go build ./...` | 通过 |
| dry-run E2E（默认） | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo message -dry-run -- sh -c 'echo "out line"; echo "err line" >&2'` | stdout/stderr 代码块之后，最后一行是 `Note: This message was sent by message (https://github.com/taylor840326/message).`；企业微信 markdown 以 `<font color="comment">Note: …</font>` 结尾 |
| dry-run E2E（自定义） | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="nightly build" message -dry-run -- sh -c 'echo hi'` | stdout 代码块之后，最后一行是 `Note: nightly build` |
### 9.18 v0.9.0（发布验证）

| 检查项 | 命令 / 运行 | 结果 |
| --- | --- | --- |
| CI | push main `b54ec12` 触发 run `50082865202` | success |
| Release | push tag `v0.9.0` 触发 run `50082873121` | success，6 个产物 + `checksums.txt` |
| 产物校验 | `gh release download v0.9.0 --repo taylor840326/message` 后 `shasum -a 256 -c checksums.txt` | 6 个文件全 `OK`（linux-arm64 因资产 CDN 临时 EOF 重试后成功） |
| 版本注入 | `./message-v0.9.0-darwin-arm64 -version` | `message v0.9.0` |
| Note footer dry-run 冒烟 | `MESSAGE_STATE_DIR=<tmp> MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="" ./message-v0.9.0-darwin-arm64 -dry-run -- sh -c 'echo "out line"; echo "err line" >&2'` 与 `MESSAGE_BODY="nightly build"` | 默认 Note footer 位于最后：`<font color="comment">Note: This message was sent by message (https://github.com/taylor840326/message).</font>`；自定义内容在 stdout 代码块之后渲染 `<font color="comment">Note: nightly build</font>` |
| Release notes | `gh release view v0.9.0` | 自动生成的 "What's Changed" 含 `b54ec12`，Full Changelog 为 `v0.8.0...v0.9.0` |
