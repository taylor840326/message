# 02 · 实现方案

[English](../02-design.md) | 简体中文

本文回答「为什么这么实现」：流程、关键取舍、渲染与协议细节、边界情况。代码位置见 [03-architecture.md](03-architecture.md)。

## 1. 总体流程

```
message [选项] -- <命令> [参数...]
   │
   ├─1─ message.Main：解析自身选项（到第一个非选项参数/`--` 为止），剩余 argv 归子命令
   │
   ├─2─ message.ExecuteWith：用 os.Pipe 连接子进程 stdio；goroutine 把 stdout/stderr tee 给调用方 writer 与尾部捕获（剥离 ANSI）
   │       └─ 同时监听 SIGINT/SIGTERM，转发给子进程；二次信号直接 SIGKILL
   │
   ├─3─ Result：等待结束，计算退出码：正常退出→ExitCode；被信号杀→128+信号值；启动失败→127
   │
   ├─4─ message.Report → notify.Message：命令行、开始/完成时间、耗时、退出码、主机名、备注
   │
   ├─5─ notify.ParseRobots：解析 MESSAGE_ROBOT → []Endpoint（0 个则静默跳过）
   │
   └─6─ message.SendAll：并发推送到每个渠道（独立超时），失败只写 stderr → 最后以子命令退出码退出
```

关键点：**第 3 步先于第 6 步，且第 6 步永远不影响返回值**。这样无论推送是否成功，`message` 对上层脚本而言都等价于「直接跑那条命令」。

六个步骤都是导出的公共函数（见 §11），CLI 只是把它们串起来；库调用者可以只取其中一段，例如只用 `Execute` 计时、只把 `SendAll` 嵌进自己的流水线。

## 2. 关键决策与取舍

| # | 决策 | 备选方案 | 为什么 |
| --- | --- | --- | --- |
| D1 | 独立的 Go 二进制，`message -- cmd` | shell 函数 / `trap` 包装 | 跨平台（Windows 无 bash trap）、可分发、不依赖用户改 shell 配置；Go 交叉编译 6 平台零成本 |
| D2 | stdio 走**管道 + tee**（R18） | 直接继承 stdio（v0.1–v0.7 的行为） | R18 需要把命令的 stdout/stderr 附进通知；管道跨平台且零依赖。取舍：检测 `isatty` 的程序可能关闭颜色或改变缓冲；终端副本仍逐字节流式透传，捕获副本剥离 ANSI。PTY/ConPTY 能保留 `isatty`，但复杂度高且会合并 stdout/stderr |
| D3 | 退出码用 `ps.Sys().(syscall.WaitStatus)` 判定 `Signaled()` | 直接用 `ee.ExitCode()` | `ExitCode()` 对「被信号杀死」返回 -1，无法区分 SIGKILL/SIGTERM，也没有 137/143 语义；`WaitStatus` 能拿到真实信号 |
| D4 | 信号转发：SIGINT/SIGTERM 转给子进程，**第二次**信号直接 `Kill()` | 只转发不升级 / 不转发 | 子进程通常在同一个进程组里本来就能收到 Ctrl-C，转发覆盖 systemd、setsid 等场景；升级为 SIGKILL 防止「子进程忽略 TERM 导致包装器永远挂着」 |
| D5 | 多渠道路由用 goroutine + WaitGroup 并发 | 顺序发送 | 两个群机器人互不相关，串行会把总耗时变成两倍；单渠道慢/挂不拖累另一个 |
| D6 | 每个渠道独立 `context.WithTimeout`（默认 10s） | 全局一个超时 | 一个渠道卡住不应吃掉另一个渠道的预算；`http.Client` 另有 20s 兜底 |
| D7 | 推送错误聚合后排序输出，不中断 | 遇错即返回 | 用户需要一次看到「哪个渠道、什么原因」；日志顺序稳定便于比对 |
| D8 | 飞书「交互式卡片优先，失败回退纯文本」 | 只用卡片 / 只用文本 | 卡片可读性远好于纯文本；但部分自定义机器人没开卡片权限（返回 `code != 0`），回退保证消息不丢 |
| D9 | `MESSAGE_ROBOT` 支持四种写法，**裸 token 直接报错** | 只有一种写法 / 裸 token 猜渠道 | 四种写法覆盖环境变量、`docker -e`、JSON 配置、塞整条 webhook；裸 token 无法判断渠道，猜错会「静默发到错的机器人」——宁可报错 |
| D10 | 运行时**零第三方依赖** | 用 cobra / urfave-cli / 日志库 | 依赖越少越好审计、越好交叉编译（`CGO_ENABLED=0` 静态）；本工具的需求用标准库 `flag` + `net/http` + `os/exec` 完全覆盖 |
| D11 | 用自己的 `flag.FlagSet`，解析到第一个非选项参数就停 | 全量解析所有 `-` 开头的参数 | 否则 `message -- ls --version` 会把 `--version` 当成自己的选项吞掉（需求 I7） |
| D12 | 版本号用 `-ldflags -X github.com/taylor840326/message.Version` 注入 | 运行时读 git / 生成 version.go | 编译期注入零成本、可复现；`go run` 时自然回落为 `dev`；版本变量必须是**导出**的包级变量，否则外部模块无法在构建时覆写 |
| D13 | token 只在内存里拼 URL，错误路径统一走 `redactURL` | 原样打印错误 | `*url.Error` 会把完整 webhook（含 token）拼进错误串，一旦进日志就是凭证泄漏（需求 I6） |
| D14 | 标准 Go 布局：入口 `cmd/message/`，核心逻辑留根包 `message` | 单文件 `main.go` | `cmd/*` 按约定只做进程接线（`os.Exit(run(...))`），业务逻辑留在可 import 的包；单文件 main 既不能复用，也无法被别的项目引用（需求 R9/R10） |
| D15 | `notify` 从 `internal/notify` 移到公开包 `notify` | 保留 `internal/` | `internal/` 是语言层面的 import 禁令，与「所有函数可被外部调用」直接冲突；且 `notify.Endpoint` / `notify.Message` 出现在 `SendAll`、`Notify`、`Main` 的签名里，必须公开 |
| D16 | 库函数接收显式 stdio（`io.Reader`/`io.Writer`）并返回 `Result` | 直接读写 `os.Stdout` | 让调用方与测试可以注入缓冲；CLI 仍传 `os.Stdin/os.Stdout/os.Stderr`，终端行为不变（D2 不破） |

## 3. 参数解析

```console
message [选项] <命令> [参数...]
message [选项] -- <命令> [参数...]
message [选项] -file <路径>
```

- `flag.FlagSet` 遇到第一个非选项参数即停止解析，之后所有参数（包括 `-x`）都归子命令；
- `--` 作为显式分隔符，用于「子命令第一个参数就想以 `-` 开头」的情况；
- 没有给命令、或给了未知选项 → 打印 usage，退出码 `2`；
- `-h` / `--help` → 打印 usage，退出码 `0`。

| 选项 | 默认值 | 说明 |
| --- | --- | --- |
| `-dry-run` | false | 打印将要发送的内容，不发送 |
| `-quiet` | false | 不打印「已推送 xx」成功提示 |
| `-timeout` | `10s` | 每个渠道的推送超时 |
| `-version` | false | 打印 `message <version>` |
| `-d` | false | 在脱离终端的后台 worker 中运行命令并立即返回 |
| `-ps` | false | 列出 `message` 启动的任务（前台与后台） |
| `-status` | "" | 查看单个任务（id 为 `-ps` 显示的 PID） |
| `-kill` | "" | 向 `-d` 启动的运行中后台任务及其进程组发送 SIGTERM；拒绝前台/已结束/未知任务 |
| `-file` | "" | 把本地文件上传到已配置的机器人后退出；不能与 `-d`/`-ps`/`-status` 或命令参数同用 |

## 4. 执行器

`ExecuteWith(argv, stdin, stdout, stderr)` 的职责边界：**只负责跑和量，不负责判断成败语义**；`Execute(argv)` 是它继承 `os.Stdin/Stdout/Stderr` 的简写。

- `exec.Command(argv[0], argv[1:]...)`，stdin 用调用方传入的 reader（nil 回落 `os.Stdin`）；stdout/stderr 用 `os.Pipe()` 连接，每个流一个 goroutine 把管道内容同时写给调用方 writer 与 `captureWriter`（64 KiB 尾部缓冲 + ANSI 剥离）；`Wait` 后留 200ms drain 宽限，确保最后字节到达两侧；
- 空 argv → 直接 `ExitCode=127` + `message: no command specified`（不 panic）；
- 启动失败（`ENOENT`、`EACCES`）→ 立即返回 `ExitCode=127`，stderr 打印 `message: cannot start "x": ...`；
- 成功启动后 `signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)`，goroutine 把信号转给 `cmd.Process`；`defer close(done)` 保证函数返回时 goroutine 退出（库可反复调用，不泄漏）；
- 用 `atomic.Bool` 记录「是否已经转发过一次」，第二次直接 `Kill()`；
- `cmd.Wait()` 返回后统一走 `ExitStatus(err, ps)` 折算退出码；结果装进 `Result`（命令行、主机、起止时间、退出码、信号、捕获的 `Stdout` / `Stderr`）。

## 5. 消息模型与渲染

一条消息的形状由 `notify.Message` 决定：

```go
type Message struct {
	Command  string        // 命令行（已做 shell 引号还原）
	Host     string        // 主机名，取不到则为空
	Start    time.Time
	End      time.Time
	Duration time.Duration // End - Start
	ExitCode int
	Signal   string        // 非空表示被信号中断
	Note     string        // MESSAGE_BODY 在 `Note:` 后的值；为空时回退 DefaultNote
	Stdout   string        // 捕获的 stdout（已剥离 ANSI），可为空
	Stderr   string        // 捕获的 stderr（已剥离 ANSI），可为空
}
```

### 5.1 字段顺序（所有渲染一致）

| 顺序 | 标签 | 值来源 | 截断 |
| --- | --- | --- | --- |
| 1 | 命令 | `JoinCommand(argv)` | 2000 rune，换行→空格，反引号→单引号 |
| 2 | 开始 | `Start`，`2006-01-02 15:04:05 -0700` | — |
| 3 | 完成 | `End` | — |
| 4 | 耗时 | `Duration`；< 1s 用 `123ms`，否则 `1.234s`/`3m20s` | — |
| 5 | 退出码 | `ExitCode` | — |
| 6 | 主机 | `Hostname()`；为空则整行省略 | 200 rune |
| 7 | `stdout:` 区块 | `Message.Stdout`；为空则省略；渲染为围栏代码块 | 整条消息 4096 字节预算，保留尾部 |
| 8 | `stderr:` 区块 | `Message.Stderr`；为空则省略；渲染为围栏代码块 | 整条消息 4096 字节预算，保留尾部 |
| 9 | `Note:` footer | 始终位于最后（stdout/stderr 之后）；`MESSAGE_BODY` 去空白后使用，空/纯空白时用 `DefaultNote` | 2000 rune，计入整条消息 4096 字节预算 |

### 5.2 所有渲染

所有文本类渲染都经过 `notify/render.go`（`Message.renderWith`）：整条报告上限为 **4096 UTF-8 字节**，即五个渠道中单条消息最严格的限制（企业微信 markdown）。先裁剪 `Command`/`Host` 字段，再把剩余预算分给 `stdout` 与 `stderr` 区块，`Note:` footer 最后渲染并计入预算；超长输出保留尾部并加 `… [truncated]` 标记；正文含反引号时加长代码围栏。Discord 把同一预算用于 `len(content) + 1 + embedTextLen(embed)`（embed footer 也计入）。

| 渲染 | 用在哪 | 特点 |
| --- | --- | --- |
| `Text()` | `-dry-run` 输出、飞书文本回退 | 纯文本，首行标题，之后 `标签：值`；Note footer 是最后一行纯文本 |
| `Markdown()` | 企业微信群机器人（`msgtype=markdown`） | 首行加粗标题；字段用 `> ` 引用块；命令值用反引号包住；Note footer 用灰色 `<font color="comment">` |
| `CardBody()` | 飞书交互式卡片 `div.lark_md` | 标签加粗；不用反引号（lark_md 行内代码语法不同）；Note footer 通过卡片底部独立 `note` 元素发送 |
| `DingTalkMarkdown()` | 钉钉群机器人（`msgtype=markdown`） | 钉钉 markdown 不支持灰色字体；Note footer 渲染为 `> ` 引用行 |
| `SlackMarkdown()` / Slack blocks | Slack Incoming Webhook | Slack mrkdwn：标题 `*...*` 加粗、`*标签*: 值`、命令用反引号包住；payload 包含 section blocks，并在最后追加 `context` block 作为 Note footer |
| `discordEmbed()` | Discord 频道 Webhook | embed 含标题、彩色状态条（绿/橙/红）和逐字段内容；Note footer 放在 embed `footer`；值裁剪保证 embed（含顶层 mention `content`）不超 4096 字节预算 |
| `discordEmbed()` | Discord 频道 Webhook | 彩色 embed（绿/橙/红状态色），每个消息字段对应一个 embed field，值与顶层 mention `content` 一起控制在 4096 字节预算内 |

标题（`Title()`）三态：

| 状态 | 文案 | 飞书卡片 header 颜色 |
| --- | --- | --- |
| 成功 | `✅ Command completed` | green |
| 被信号中断 | `⚠️ 命令被中断（signal: killed）` | orange |
| 失败 | `❌ Command failed (exit code 7)` | red |

命令行的引号还原：参数里只含 `[A-Za-z0-9_@%+=:,./-]` 原样输出，否则单引号包裹并把内部 `'` 转成 `'\''`，空串输出 `''`。这样群里看到的是**可以直接复制粘贴重跑**的命令行。

## 6. 配置解析（`MESSAGE_ROBOT`）

```
wecom:<key>                         单渠道
wecom:<key>,feishu:<token>          逗号/分号/空白/换行分隔，可混用
dingtalk:<token>[:<secret>]         钉钉 access token，可选加签 secret
slack:<完整 webhook URL>            Slack Incoming Webhook（必须是完整 URL）
discord:<完整 webhook URL>          Discord 频道 Webhook（必须是完整 URL）
dingtalk:<完整 webhook URL>|<secret>  钉钉完整 URL + 加签 secret
wecom=<key>;feishu=<token>          等号形式
{"wecom":"<key>","feishu":"<token>"} JSON 形式（键按字典序解析，结果确定）
https://qyapi.weixin.qq.com/...?key=xxx    完整 URL（按 host 判渠道）
https://open.feishu.cn/.../hook/xxx        完整 URL
https://oapi.dingtalk.com/robot/send?access_token=xxx  完整 URL
https://hooks.slack.com/services/...       完整 URL
https://discord.com/api/webhooks/...       完整 URL
```

规则：

1. 空值 → 返回空列表（调用方静默跳过推送）；
2. 渠道别名：`wecom|wx|wxwork|qywx|weixin|work|workwechat|企业微信`、`feishu|lark|fs|飞书`、`dingtalk|ding|钉钉`、`slack`、`discord`；
3. 裸 token（无分隔符/无 `://`）→ 报错，**不猜渠道**；
4. 空 key → 报错；
5. 同一渠道 + 同一 key（忽略大小写）→ 去重，避免重复发两条；
6. URL 形式按 host 判定：含 `weixin.qq.com`/`qyapi.weixin` → 企业微信；含 `feishu`/`larksuite` → 飞书；含 `dingtalk.com` → 钉钉；后缀 `slack.com` → Slack；`discord.com` / `discordapp.com` → Discord；
7. Slack/Discord 的 key 必须是完整 `http://`/`https://` URL，`slack:abc` 这类非 URL 前缀值会报错；
8. 钉钉 key 形态：`token`、`token:secret`、完整 webhook URL、`完整URL|secret`；带 secret 时在查询参数附加 `timestamp`（Unix 毫秒）与 `sign = base64(HMAC-SHA256(secret, timestamp + "\n" + secret))`。

## 7. 推送

```
errs := SendAll(endpoints, msg, 10s)   // goroutine 并发，每个渠道独立 WithTimeout
for i, ep := range endpoints:
    errs[i] == nil → stderr: "message: 已推送 企业微信"（-quiet 时静默）
    errs[i] != nil → 收集 "企业微信(企业微信:****): 原因"
按字符串排序后统一打印错误
```

`SendAll` 返回与 `endpoints` **下标对齐**的 `[]error`，它不打印、不决定格式——「哪条失败属于哪个渠道、怎么汇报」由调用方（CLI 是 `Main`）决定，库调用者可以自己接管日志。

- 企业微信：HTTP 状态 200 且 `errcode == 0` 才算成功，否则把 `errcode/errmsg` 带出来；
- 飞书：`code == 0 && StatusCode == 0` 才算成功；卡片失败会自动再发一次 `msg_type=text`，两次都失败才报错（错误信息同时带卡片与文本的失败原因）；
- 钉钉：发送 `msgtype=markdown`（title 上限 64 rune）；HTTP 200 且 `errcode == 0` 才算成功，否则输出 `errcode/errmsg`；配置带 secret 时自动附加签名参数；
- Slack：向 Incoming Webhook POST `{"text": SlackMarkdown()}`；只有 HTTP 200 且响应体为 `ok` 才算成功；
- Discord：向频道 Webhook POST `{"embeds":[discordEmbed()]}`；2xx（通常 204）即成功，否则输出 JSON `code/message`；
- HTTP 客户端 20s 兜底，响应体最多读 1 MiB；
- 所有报错路径都经过 `redactURL`：`?key=****`、`/hook/****`；`*url.Error` 被 `unwrapURLError` 剥掉外层（外层字符串含完整 URL）。

## 8. 退出码

| 场景 | 退出码 | 来源 |
| --- | --- | --- |
| 命令成功 | `0` | `ExitCode` |
| 命令失败 | 命令的退出码 | `ExitCode` |
| 命令被信号杀死 | `128 + 信号值` | `WaitStatus.Signal()` |
| 命令无法启动 | `127` | `cmd.Start()` 失败 |
| `message` 参数错误 / 未给命令 | `2` | `flag` 解析失败 |
| `-h` | `0` | `flag.ErrHelp` |
| `MESSAGE_ROBOT` 非法 | 子命令退出码 | 只打印错误、跳过推送 |
| 推送失败 | 子命令退出码 | 只打印错误 |
| `-d` 后台任务启动成功 | `0` | 父进程在 worker 启动后立即返回 |
| `-d` 后台任务启动失败 | `1` | 错误打印到 stderr |
| `-ps` / `-status` 成功 | `0` | 打印表格 / 详情 |
| `-ps` / `-status` 读取状态失败或任务不存在 | `1` | 错误打印到 stderr |
| `-kill` 成功（已发信号） | `0` | 打印 `message: sent termination signal to job <id>` |
| `-kill` 未知 id、非运行中任务、前台任务或终止失败 | `1` | stderr 打印明确错误 |
| `-kill` 与 `-d`/`-ps`/`-status`/`-file` 或命令参数同用 | `2` | usage 错误打印到 stderr |
| `-file` 发送成功（至少一个支持渠道成功且无支持渠道失败） | `0` | `sendFileCommand` |
| `-file` 发送失败（支持渠道失败，或没有任何已配置渠道支持文件） | `1` | 错误打印到 stderr |
| `-file` 文件不存在/为目录/未设置 `MESSAGE_ROBOT` | `1` | 错误打印到 stderr |
| `-file` 与 `-d`/`-ps`/`-status`/`-kill` 或命令参数同用 | `2` | usage 错误打印到 stderr |

## 9. 边界情况

| 情况 | 行为 |
| --- | --- |
| 命令输出巨大 | 实时流向终端，每个流只在内存中缓存最后 64 KiB；通知只保留能装进 4096 字节预算的部分（尾部 + 截断标记） |
| 命令是交互式 TUI | stdout/stderr 现在是管道，依赖真实终端的程序行为可能不同；终端副本仍原样流式输出，推送在命令结束后进行 |
| 用户 Ctrl-C | 子进程收到 SIGINT；若忽略，第二次 Ctrl-C 由 `message` 发 SIGKILL |
| 子进程 `setpgid` 自成进程组 | 转发逻辑保证仍能收到信号（这是 D4 的意义） |
| `MESSAGE_BODY` 含换行 | 原样进入消息（多行备注），仅在超过 2000 rune 时截断 |
| 命令名含空格 | 不可能：argv 已经由 shell 切分；`JoinCommand` 只负责还原显示 |
| Windows | 信号部分退化（无 SIGTERM 概念），退出码与退出捕获照常；三平台共用一套代码 |
| `-d` 运行交互式命令 | stdin 为 `/dev/null`，stdout/stderr 写入任务日志，交互提示会读到 EOF、TUI 不会渲染；`-d` 只用于非交互任务 |
| `-d` 后台日志 | 输出持续追加到每任务日志文件，不做轮转；需要时手动清理 `<state>/logs/` 下的旧文件 |
| 进程已消失的任务记录 | `-ps` / `-status` 将其标记为 `stale`；不提供自动重启与重试 |
| `-d` 与 `-ps` / `-status` 同时出现 | `-ps` / `-status` 优先并打印已有任务，`-d` 被忽略 |
| `-file` 与 `-d` / `-ps` / `-status` / `-kill` / 命令参数同用 | 明确报错并退出 `2`（文件模式互斥，不能执行命令） |
| `-kill` 作用于前台任务 | 拒绝：`message: job <id> is a foreground job; -kill only stops background jobs started with -d`，退出 `1` |
| `-kill` 作用于已结束或 stale 任务 | 拒绝：`message: job <id> is not running (status: <status>)`，退出 `1` |
| `-kill` 作用于未知任务 | `message: job <id> not found`，退出 `1` |
| `-file` 路径不存在或为目录 | stderr 报错并退出 `1`；不产生网络请求 |
| `-file` 配置了不支持渠道 | 飞书/钉钉/Slack 打印 `message: file delivery skipped <Channel>(<redacted>): ... not supported`，不发请求、不计入成功；混合配置中只要支持渠道成功仍算成功 |
| `-file` 企业微信文件超过 20 MiB | 上传前拒绝并给出 20 MiB 上限错误；视为该支持渠道失败 |
| `-file -dry-run` | 支持渠道打印文件名/大小，其他渠道打印不支持原因；不读取文件内容、不产生网络请求 |
| 命令输出含 ANSI 转义 / 反引号 / 非法 UTF-8 字节 | 终端仍收到原始字节；捕获副本剥离完整 ANSI 序列、保留其他文本，切片时把非法 UTF-8 替换为 U+FFFD，正文含反引号时使用更长围栏 |
| 提醒前缀 + 超长输出 | Slack/飞书/钉钉把 mention token 纳入 4096 字节渲染预算；Discord 从 embed 预算中减去顶层 `content` 长度 |

## 10. 测试策略

- `notify`：`httptest` 起假 webhook，断言请求体（`msgtype`、markdown content、卡片 header）、错误码分支、飞书卡片→文本回退（断言两次请求）、钉钉加签/时间戳/errcode、Slack `ok` 校验、Discord embed/2xx/错误 JSON、五渠道前缀解析、`Redacted` 不泄露；
- 根包 `message`：`ExecuteWith` 的退出码/启动失败/空 argv、`Report` 的字段映射、`SendAll` 的下标对齐、`PrintDryRun` 的双渠道渲染、`JoinCommand/ShellQuote` 的引号用例（空格、空串、单引号、shell 元字符）；
- `cmd/message`：只测 CLI 接线——`-version`、`-h`、无命令、未知选项、`--` 之后的参数归子命令、退出码透传、`-dry-run` 输出双渠道渲染（用缓冲替代真实 stdio，不碰网络）；
- 捕获输出：`capture_test.go` 覆盖跨 Write 剥离 ANSI、残缺 ESC、64 KiB 尾部缓冲与 UTF-8 安全切片；`exec_test.go` 校验 stdout/stderr 分开捕获且终端 writer 仍收到原始字节；`notify/render_test.go` 覆盖代码块、空流省略、尾部截断、UTF-8 安全、围栏转义、超长 prefix 保护与五渠道 payload；
- CI 跑 `gofmt -l` + `go vet` + `go test -race`；
- 端到端：`-dry-run` 验证渲染；真实 webhook 由使用者自测（仓库不保存任何 token）；
- 可引用性：临时模块 `replace` 到本仓库，`go build` 后调用 `Execute/Report/SendAll/notify.ParseRobots`（验证 `internal/` 已消失、导出面够用）；
- 终止任务：`cmd/message/main_test.go` 构建二进制后启动 `-d -dry-run -- sh -c 'echo kill-me; sleep 30; echo should-not-finish'`，等日志出现 `kill-me` 后执行 `-kill <id>`，断言打印 `message: sent termination signal to job <id>`、记录最终 `failed` 且 signal 为 `terminated`、退出码 `143`、worker 进程消失、日志在终止后无新输出；
- 任务登记表：`jobs_test.go` 覆盖保存/读取/列出往返、非法 id、记录不存在、空状态与 stale 检测（用短命 `sh` 取得死 PID）；
- 后台模式：`cmd/message/main_test.go` 构建二进制后执行 `-d -dry-run -- sh -c 'echo daemon-hello; sleep 0.3; exit 5'`，断言父进程立即返回、任务记录最终为 `failed` 且退出码 `5`、日志包含命令输出与 dry-run 内容，且 `-ps` / `-status` 能查到该任务。
- 文件上传：`notify/file_test.go` 覆盖支持矩阵（企业微信/Discord 支持，飞书/钉钉/Slack 不支持）、企业微信 multipart `upload_media` + `msgtype=file` 流程、上传 `errcode` 错误、20 MiB 上传前拒绝、Discord multipart `payload_json`/`files[0]` 与错误 JSON、路径缺失/目录校验；`send_test.go` 覆盖 `SendFiles` 下标对齐与 `PrintFileDryRun`；`cmd/message/main_test.go` 覆盖 `-file -dry-run`、仅不支持渠道时失败、`httptest` 下企业微信+Slack 混合发送、文件缺失/目录与非法参数组合。

## 11. 项目结构与库化

### 11.1 布局

```
message/
├── cmd/
│   └── message/
│       ├── main.go        # package main：main() → os.Exit(run(...))，run 转发给 message.Main
│       └── main_test.go   # CLI 级测试（flag/help/--/退出码/dry-run）
├── message.go             # package message：Version、usageText、Main（CLI 编排、-d/-ps/-status/-kill）
├── exec.go                # Result、Execute/ExecuteWith、ExitStatus、Hostname
├── capture.go             # OutputCaptureLimit、captureWriter、ansiStripper
├── shell.go               # JoinCommand、ShellQuote
├── send.go                # Report、SendAll、SendFiles、Notify、PrintDryRun、PrintFileDryRun
├── jobs.go                # 任务登记表：Job、StateDir、SaveJob/ReadJob/ListJobs、stale 检测
├── proc_unix.go           # ProcessAlive：kill(pid, 0)；terminateJob：向进程组发 SIGTERM
├── proc_windows.go        # ProcessAlive：OpenProcess + GetExitCodeProcess；terminateJob：taskkill /T /F
├── daemon.go              # spawnDaemon、后台子进程环境标记
├── daemon_unix.go         # setsid 进程属性
├── daemon_windows.go      # detached 进程组 / 隐藏窗口属性
├── capture_test.go        # 捕获输出 / ANSI 剥离单测
├── jobs_test.go           # 任务登记表单测
├── notify/                # 公开通知包：模型/渲染/解析/协议（原 internal/notify）
│   ├── notify.go           # 模型、ParseRobots、HTTP 传输、脱敏
│   ├── render.go           # 统一 4096 字节渲染、输出代码块、字段裁剪
│   ├── render_test.go      # 渲染与各渠道 payload 长度单测
│   ├── wecom.go
│   ├── feishu.go
│   ├── dingtalk.go         # 钉钉 markdown + 可选 HMAC-SHA256 加签
│   ├── slack.go            # Slack mrkdwn Incoming Webhook
│   ├── discord.go          # Discord embed 频道 Webhook + multipart 文件上传
│   ├── file.go             # File、Endpoint.SendFile/SupportsFile/FileSupportError
│   ├── file_test.go        # 文件上传协议/校验测试
│   └── notify_test.go
├── go.mod                 # module github.com/taylor840326/message
├── docs/
└── Makefile               # build/install/dist 均指向 ./cmd/message
```

依赖方向：`cmd/message` → `message` → `notify`；反过来都不 import。`notify` 不知道命令怎么跑，`message` 不知道消息怎么发，`cmd` 什么都不知道——它只把进程交出去。

### 11.2 导出面

| 函数 / 类型 | 作用 | 典型用法 |
| --- | --- | --- |
| `Version` | 版本字符串，`-ldflags -X` 覆写 | `message --version` |
| `Execute(argv)` / `ExecuteWith(argv, stdin, stdout, stderr)` | 执行、计时并捕获 stdout/stderr，返回 `Result` | 只要「跑 + 耗时 + 退出码 + 捕获输出」 |
| `Result`（`Duration()`、`Succeeded()`、`Stdout`、`Stderr`） | 一次执行的结果，含捕获输出 | 自定义判断/落库 |
| `ExitStatus(err, ps)` | 把 `Wait` 错误折算成退出码与信号名 | 复用自己的执行逻辑时复用折算 |
| `Hostname()` | 主机名（取不到返回空） | 拼自检信息 |
| `JoinCommand(argv)` / `ShellQuote(s)` | 还原可直接粘贴的 shell 命令行 | 日志、告警文案 |
| `Report(res, note)` | `Result` → `notify.Message` | 组装消息 |
| `SendAll(endpoints, msg, timeout)` | 并发推送，返回下标对齐的 `[]error` | 嵌进自己的告警链路 |
| `Notify(argv, endpoints, note, timeout)` | `Execute` + `Report` + `SendAll` 一步到位 | 最省事的库用法 |
| `PrintDryRun(w, endpoints, msg)` | 渲染将要发送的内容 | 预览 |
| `SendFiles(endpoints, file, timeout)` | 并发上传文件，返回下标对齐的 `[]error` | Go 调用方发送文件 |
| `PrintFileDryRun(w, endpoints, file)` | 渲染 `-file -dry-run` 将要发送的内容 | 文件发送预览 |
| `notify.File` | 本地文件描述（`Path`、`Name`、`Size`） | 传给 `Endpoint.SendFile` |
| `Endpoint.SendFile(ctx, file)` / `SupportsFile()` / `FileSupportError()` | 通过端点 Webhook 上传文件；报告渠道是否支持 | 渠道文件发送 |
| `Main(args, stdin, stdout, stderr)` | 完整 CLI，返回退出码 | 自己包一层 main |
| `notify.ParseRobots(env)` | `MESSAGE_ROBOT` → `[]Endpoint` | 复用配置解析 |

### 11.3 为什么这么切

- **`cmd/` 只接线**：Go 的约定是 `cmd/<binary>` 放进程入口；这样二进制名、`go install` 路径、CI 构建路径都自然确定，而 `main` 包本身不可被 import。
- **`internal/` 必须去掉**：`internal` 的可见性限制由编译器强制执行，外部模块 import 会直接编译失败——与 R10 冲突。`notify.Endpoint` 又出现在 `SendAll`/`Notify`/`Main` 的签名里，公开是唯一自洽的选择。
- **`Version` 放根包且导出**：`-X` 只能覆写已存在的字符串变量，路径必须与包导入路径一致；放在 `cmd/message` 里外部无法覆写，放在根包则 CLI 与库共用同一个值。
- **库层不打印**：`SendAll` 返回错误而不打印，`PrintDryRun` 接收 `io.Writer`——库不该替调用方决定日志去哪。CLI 的行为（stderr 文案、排序）完全留在 `Main` 里，因此重构前后终端输出逐字一致。
- **不动发布链路**：`Makefile` / `release.yml` 只改构建路径（`./cmd/message`）与 `-X` 路径，产物名、六平台矩阵、校验和逻辑均不变；v0.2.0 重打（删除旧 tag/Release 后重新发布），让英文优先改动落在 v0.2.0 内。

### 11.4 语言策略

- **代码与运行时文案英文**：注释、日志、debug 输出、所有用户可见字符串（字段标签 `Command` / `Started` / `Finished` / `Duration` / `Exit code` / `Host` / `Note`，三种标题 `✅ Command completed`、`⚠️ Command interrupted (signal: killed)`、`❌ Command failed (exit code 7)`，usage 与错误信息）全部英文，`-dry-run` 输出同样如此。
- **`notify` 只把中文别名当输入**：`ParseRobots` 仍识别 `MESSAGE_ROBOT` 里的 `企业微信` / `飞书` / `钉钉`，因为既有凭证和 CI 变量可能已在用；它们是解析输入，从不作为输出。
- **文档英文为主、中文镜像**：`docs/` 为英文主版本，`docs/zh-CN/` 逐文件镜像，每页顶部有 `English | 简体中文` 语言行。
- **README 英文 + 语言选择**：`README.md` 为英文并链接简体中文 `README.zh-CN.md`。
- **提交信息英文**：git 提交信息同样用英文，与代码语言一致。

## 12. 任务跟踪与后台模式（R12/R13）

### 12.1 任务登记表

`message` 把每个执行过的命令登记到本地状态目录：

- `StateDir()`：`$MESSAGE_STATE_DIR`，否则 `~/.message`（取不到用户目录时回落到 `<tmp>/message`）。
- 记录位于 `<state>/jobs/<pid>.json`；后台日志位于 `<state>/logs/daemon-<unixnano>.log`。
- `Job` 字段：`id`（子进程 PID 字符串）、`pid`、`command`（shell 引号还原后的显示）、`start`、`end`（结束前省略）、`status`（`running` | `completed` | `failed` | `stale`）、`exit_code`（指针，结束前省略）、`signal`、`log_path`（仅后台任务）。
- 写入是原子的：JSON 先写同目录临时文件再 `rename`；目录 `0700`，文件 `0600`。
- 生命周期：`ExecuteWith` **之前**写 `running` 记录；`Wait` 返回后用 `end`、`exit_code`、`signal` 与 `completed`/`failed` 更新；之后的渲染与推送流程不变。
- 存活判定：`ProcessAlive(pid)` 在 Unix 用 `kill(pid, 0)`（nil 或 `EPERM` 视为存活），Windows 用 `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION)` + `GetExitCodeProcess`（`STILL_ACTIVE`）。`ListJobs` / `-status` 会把进程已不存在的 `running` 记录标记为 `stale`。
- `ListJobs` 排序为 running 优先、`start` 倒序；`-ps` 用 `text/tabwriter` 输出 `PID STATUS EXIT ELAPSED COMMAND LOG` 表；`-status <id>` 输出记录字段（时间用 RFC 3339）。

### 12.2 后台模式（`-d`）

- `message -d [选项] -- cmd ...` 重新执行同一个可执行文件，由 `childArgsFor` 重建 message 选项（`-dry-run`、`-quiet`、`-timeout <d>`、`--`、原始 argv）并附加两个环境标记：`_MESSAGE_DAEMON=1`、`_MESSAGE_LOG_PATH=<log>`。
- `spawnDaemon` 创建日志文件，stdin 指向空设备，stdout/stderr 指向日志，以脱离终端的进程属性启动子进程（Unix 为 `setsid`；Windows 为 `CREATE_NEW_PROCESS_GROUP|DETACHED_PROCESS|CREATE_NO_WINDOW` 且隐藏窗口），把子进程 PID 作为任务 id 返回。父进程打印任务 id 与日志路径后退出 `0`；启动失败打印 `message: cannot start in background: ...` 并退出 `1`。
- worker 识别到标记后，用 `_MESSAGE_LOG_PATH` 作为任务的日志路径，其余完全走前台路径：写记录 → 执行 → 更新记录 → 渲染 → 推送（或 dry-run）。worker 的退出码记录在任务记录与日志中，通知效果与前台一致。
- `-ps` / `-status` 在后台分支之前处理，因此绝不会启动 worker。

### 12.3 取舍

- **用 PID 作任务 id**：`-ps` 与日志路径保持人类可读、无需额外映射文件；代价是长时间空闲记录可能有 PID 复用歧义（存活检查能缓解但不能消除）；
- **重新执行自身而非 `fork`**：保持可移植（Go 运行时不做不安全 fork），并保证后台进程继承同一二进制与相同参数解析；
- **日志文件而非管道**：worker 不会因终端消失而阻塞，也不依赖父进程存活，但日志会持续增长、不轮转；
- **状态目录可覆盖**（`MESSAGE_STATE_DIR`）：让测试和多用户彼此的记录与真实 home 目录隔离。

### 12.4 终止后台任务（`-kill`，R17）

`message -kill <id>` 读取任务记录、刷新 stale 状态，只接受 `running` 且 `LogPath` 非空（即 `-d` 启动）的任务。随后调用 `terminateJob(job.PID)` 并立即打印 `message: sent termination signal to job <id>`，不等待任务结束：

- **Unix**：`syscall.Kill(-pid, syscall.SIGTERM)` 向整个进程组发信号（后台 worker 通过 `setsid` 成为会话首进程），`ESRCH` 时回退 `kill(pid, SIGTERM)`。被包装的命令及其子进程一起停止，避免孙进程成为孤儿；worker 自身也在进程组中，其 SIGTERM handler 仍会执行，因此记录被中断结果（`failed`、signal `terminated`、退出码 `128+15`）并正常发送通知。
- **Windows**：`taskkill /PID <pid> /T /F` 强制终止 worker 及其子进程树；worker 可能来不及写最终状态，之后该任务会显示为 `stale`。
- **拒绝情况**：未知 id（`not found`）、非运行中（`is not running (status: ...)`）与前台任务（`is a foreground job; -kill only stops background jobs started with -d`）均退出 `1`；与 `-d`/`-ps`/`-status`/`-file` 或位置参数冲突是 usage 错误（退出 `2`）。

## 13. 文件发送（`-file`，R15）

### 13.1 能力矩阵

| 渠道 | Webhook 文件上传 | 原因 |
| --- | --- | --- |
| 企业微信 | 支持 | `upload_media?type=file`（multipart 字段 `media`）返回 `media_id`，再 POST `{"msgtype":"file","file":{"media_id":...}}`；文件上限 20 MiB。 |
| Discord | 支持 | 一次 multipart POST：`payload_json={}` + 文件字段 `files[0]`；2xx 成功，否则输出 JSON `code`/`message`。 |
| 飞书 | 不支持 | Incoming Webhook 不能上传文件（需要 bot API / 云盘，依赖 tenant token）。 |
| 钉钉 | 不支持 | 自定义 Webhook 机器人没有媒体上传凭证。 |
| Slack | 不支持 | Incoming Webhook 不能带附件；上传文件需要 bot token 与 `files.upload`。 |

该矩阵由 `Endpoint.SupportsFile()` / `FileSupportError()` 显式编码：新增渠道只改一个 switch 与对应发送文件。

### 13.2 CLI 行为

- `message -file <路径>` 是仅发文件模式：在 version 处理之后、`-ps`/`-status` 之前调用 `sendFileCommand`；不执行命令、不登记任务。
- 校验：`os.Stat` 必须是普通文件（缺失 `message: cannot read file: ...` / 目录 `message: <path> is a directory`，退出 `1`）；`MESSAGE_ROBOT` 必须能解析且非空（退出 `1`）；与 `-d`/`-ps`/`-status` 或任何位置参数同用 → usage 错误，退出 `2`。
- `-dry-run`：`PrintFileDryRun` 对支持渠道打印 `===== <Channel> file =====`、`File: <name>`、`Size: <n> bytes`；其他渠道打印 `===== <Channel> file (unsupported) =====` 与原因；不打开文件、不发请求。至少一个已配置渠道支持文件时退出 `0`，否则 `1`。
- 发送：`SendFiles` 并发调用所有端点的 `Endpoint.SendFile`，每个渠道使用独立 `-timeout` context，返回下标对齐的 `[]error`。CLI 对成功打印 `message: delivered file <name> to <Channel>`（`-quiet` 静默）、对不支持渠道打印 `message: file delivery skipped <Channel>(<redacted>): ...`、对失败打印 `message: file delivery failed <Channel>(<redacted>): ...`，各组内排序后输出。
- 退出码：至少一个支持渠道成功且无支持渠道失败为 `0`；支持渠道失败或没有任何已配置渠道支持文件为 `1`。仅跳过的非支持渠道不会让命令成功。
- 不泄露凭证：失败/跳过行均经 `Endpoint.Redacted()`；dry-run 只打印渠道名、文件名与大小。

### 13.3 取舍

- **复用现有 `MESSAGE_ROBOT`** 而不是新增上传凭证：配置与安全模型不变；不支持上传的渠道得到明确跳过提示，而不是静默丢弃。
- **独立的 `SendFile` 链路** 而不是复用 `Send(ctx, Message)`：消息推送与文件上传协议不同（multipart vs JSON），退出语义也不同（文件模式没有被包装命令）。共享 `Endpoint`、`File` 与并发 `SendFiles` 模式让两条链路都保持简单。
- **企业微信上传前大小检查**：避免发送必然被接口拒绝的上传，并给出明确的 `20 MiB` 错误；Discord 依赖服务端响应并输出其 JSON 错误。
- **不处理目录/压缩包**：用户传入具体文件；打包由调用方负责。

## 14. @ 提醒人（R16）

### 14.1 语法与解析

- 每个渠道前缀都可以在 `:` 或 `=` 分隔符前携带提醒列表：`<channel>@<target>[+<target>]`，例如 `wecom@alice+13800138000:<key>`、`feishu@ou_xxx:<token>`、`dingtalk@13800138000:<token>:<secret>`、`slack@U012AB3CD:<url>`、`discord@123456789012345678:<url>`，JSON 也支持 `{"wecom@alice":"<key>"}`。`Endpoint.Mentions []string` 保存归一化后的目标。
- 解析时按第一个 `@` 拆前缀、按 `+` 拆目标；同一端点内去重；同一渠道+同一 key 的多个片段合并并去重提醒列表。
- 目标校验：企业微信/钉钉接受 `all` 或不含空白/控制字符的非空 token（企业微信 11 位中国手机号走 `mentioned_mobile_list`）；飞书接受 `all` 或 `[A-Za-z0-9_-]+`（open_id/user_id）；Slack 接受 `all`/`here`/`channel`/`everyone` 或匹配 `^[A-Z][A-Z0-9]*$` 的用户 ID；Discord 接受 `all`/`here`/`everyone`、纯数字用户 ID 或 `&` 后跟纯数字角色 ID。非法目标会让整个 `MESSAGE_ROBOT` 解析失败。
- `all` 统一归一为 `all`，各渠道发送器映射为各自的全员提醒形式。

### 14.2 各渠道渲染

| 渠道 | payload 变化 |
| --- | --- |
| 企业微信 | 先发 markdown 报告；配置提醒时再发一条 `msgtype=text` 消息：`content` 为 `Reminder: <title>`，`mentioned_list` 放 userid/`@all`，`mentioned_mobile_list` 放中国手机号。 |
| 飞书 | 卡片 `lark_md` 正文前加 `<at id=target></at>`（`all` → `<at id=all></at>`）；文本回退前加 `<at user_id="target">name</at>`（`all` 显示 `All`）。 |
| 钉钉 | markdown `text` 末尾追加 `\n\n@target @all`，顶层 `at` 对象携带 `atMobiles`、`atUserIds`、`isAtAll`。 |
| Slack | 消息文本前加 mention token（`all`/`channel` → `<!channel>`，`here`/`everyone` → `<!here>`/`<!everyone>`，用户 ID → `<@ID>`），在统一 4096 字节预算内渲染。 |
| Discord | 顶层 `content` 放 `<@ID>`、`<@&role>`、`@here` 或 `@everyone`；`allowed_mentions` 只解析配置的用户/角色/`everyone`；embeds 不变。 |

- 提醒仅用于命令完成通知，包括 `-d` 后台任务；`-file` 忽略提醒。
- `-dry-run` 逐端点打印 `mentions: a, b`，企业微信额外预览提醒文本；不发网络请求、不打印 secret。
- 取舍：复用前缀保持配置方式与零依赖；企业微信 markdown 没有 mention 字段因此需要第二条消息（若 markdown 成功但提醒文本失败，该渠道按失败上报）；Discord 必须用 `content` 因为 embed 内 mention 不会通知；Slack/Discord 的严格校验用于提前发现「把用户名当 ID」之类的配置错误。

## 15. 捕获 stdout/stderr（R18）

- **捕获路径**：`ExecuteWith` 将 stdout/stderr 接到 OS 管道，每个流一个 goroutine 拷贝到 `io.MultiWriter`——调用方的终端 writer（原始字节、不改写）与 `captureWriter`（ANSI 剥离 + 64 KiB 尾部环形缓冲）。暴露 `Result.Stdout`/`Result.Stderr`；`Report` 复制进 `notify.Message`。
- **格式保留**：捕获文本保留字节/换行/空格/缩进；只有捕获副本剥离完整 ANSI 控制序列（终端副本不动）。缺失的流不进通知（不渲染空的 `stdout:`/`stderr:` 块）；两个流都存在时以独立围栏代码块渲染在末尾 `Note:` footer 之前。
- **单条消息上限**：各渠道限制不同——企业微信 markdown 为 4096 UTF-8 字节，飞书卡片/消息、钉钉 markdown、Slack 文本与 Discord embed 各有上限。渲染统一以 **4096 UTF-8 字节**为整条消息上限（最严格者），扣除 mention 前缀与 Discord `content`。超长输出保留尾部 + `… [truncated]`，并优先裁剪 `Command`/`Host`/`Note`。不拆成多条消息。
- **测试**：`capture_test.go`、`exec_test.go`、`send_test.go`、`notify/render_test.go`。

## 16. 通过 `MESSAGE_BODY` 渲染 Note footer（R19）

- **输入与默认值**：`MESSAGE_BODY` 即 `Note:` 后的值；未设置或纯空白时回退到 `DefaultNote = "This message was sent by message (https://github.com/taylor840326/message)."`。值会 `strings.TrimSpace` 去空白、限制 2000 rune，并计入 4096 字节整条消息预算。
- **位置**：footer 始终是最后一个区块，位于捕获的 `stdout`/`stderr` 之后；它是同一条通知中的一个块，不单独推送。
- **各渠道原生弱化样式**：企业微信 markdown 用 `<font color="comment">` 包住（灰色）；飞书卡片把 footer 拆为底部 `note` 元素（`plain_text`）；Slack 正文走 section blocks，末尾追加 `context` block（顶层 `text` 仍作回退）；Discord 放进 embed `footer.text`；钉钉用 `> Note:` 引用行（其 markdown 不支持字体颜色）；纯文本保留 `Note: ...`。
- **裁剪**：超预算时先裁剪 `Command`/`Host`/`Note`（省略号），再收缩输出尾部；若 footer 仍须缩小则头部截断，绝不突破 4096 字节上限。
