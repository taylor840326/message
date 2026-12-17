# 01 · 需求

[English](../01-requirements.md) | 简体中文

## 1. 背景

日常运维里大量任务是「跑完才知道结果」的：`make -j8`、`./deploy.sh prod`、跨机房的数据同步、几个小时的重建任务。人不可能一直盯着终端，于是出现两个问题：

- 任务跑完了没人知道，失败也要等下一个回到工位的人发现；
- 想知道一条命令到底跑了多久、在哪台机器上跑的、当时有没有附加说明，只能靠记忆。

`time(1)` 解决了「这条命令花了多久」，但只把耗时打在终端上，人不在终端前就什么都没发生。

所以需要一个「套在命令外面的薄壳」：**命令照常跑、输出照常看、退出码照常传递**，唯一多出来的一步是——跑完把结果推送到群里。

## 2. 原始需求

用户提出的需求（`m01141`），逐条拆解如下：

| # | 原始要求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R1 | 用 Go 写一个命令行工具，名字 `message` | 单二进制、可交叉编译、无需运行时 | `go build` 产出可执行文件，`message --version` 有输出 |
| R2 | 模仿 `time`，后面直接跟要执行的命令和参数 | `message -- make -j8`，`--` 之后全部透传 | 子命令自己的 `--version` / `-v` 不被 `message` 吃掉 |
| R3 | 命令执行完成后给指定的企业微信群和飞书群发消息 | 两个渠道都要支持，可同时配、可只配一个 | 配一个渠道只发一个；配两个并发发送 |
| R4 | 消息体包含：① 执行的命令及参数 ② 开始时间 ③ 完成时间 ④ 特殊说明 | 特殊说明值来自环境变量 `MESSAGE_BODY`；未设置或为空白时使用默认英文文案（见 R19），作为消息最后一个区块渲染 | 四条字段都在；`MESSAGE_BODY` 未设置时在底部显示默认 `Note:` 文案而不是消失 |
| R5 | 微信和飞书的机器人 token 通过 `MESSAGE_ROBOT` 环境变量传入 | 一个变量装两个渠道，需要区分渠道与 token | `wecom:<key>,feishu:<token>` 可用；非法写法有明确报错 |
| R6 | 创建项目、使用版本控制、在 GitHub 建同名仓库 | 本地 git 仓库 + 远端 | `git log` 有提交，远端 main 分支一致 |
| R7 | GitHub 上配置自动编译，每次打新 tag 触发 | tag `v*` 触发 workflow，不是每次 push 都发版 | 推 `v0.1.0` 后 Actions 产出 Release |
| R8 | 支持 windows / linux / macOS，CPU 架构 amd64 与 arm64 | 3 × 2 = 6 个产物 | Release 页面 6 个压缩包 + 校验和 |

### 2.1 追加需求：标准项目结构 + 可被引用的库（本轮）

v0.2.0 追加，不改变 R1–R8 的任何语义：

| # | 追加要求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R9 | `main.go` / `main_test.go` 移入 `cmd/message/`，按通用 Go 项目布局组织 | `cmd/*` 只做进程接线（`os.Exit(run(...))`），不含业务逻辑；核心代码留在根包 | 根目录不再有 `main.go`；`go build ./cmd/message` 产出二进制；`cmd/message/main_test.go` 覆盖 CLI 行为 |
| R10 | 仓库可作为 Go module 被其他项目 import，所有能力以导出函数提供 | 去掉 `internal/`（语言层面禁止外部 import）；执行、渲染、解析、推送、CLI 入口全部公开 | `go doc` 列出 `Execute/ExecuteWith/Report/SendAll/Notify/PrintDryRun/Main/Result`；外部模块 `replace` 后能编译并调用 |
| R11 | 项目默认全英文：代码注释、运行时日志/CLI 文案、debug 输出、git 提交信息默认英文；README 默认英文并带语言切换与简体中文镜像；设计文档以英文为主，`docs/zh-CN/` 为镜像 | 英文默认面向开源读者；`MESSAGE_ROBOT` 仍接受中文渠道别名以兼容旧配置 | `git grep -n` 扫描 `*.go` 无中文注释（渠道别名除外）；`message -h`、`-version`、`-dry-run` 与 stderr 提示均为英文；提交信息为英文；`README.md` 为英文并链接 `README.zh-CN.md`；`docs/zh-CN/` 与 `docs/` 一一对应 |

### 2.2 补充需求：运行中程序侦测与后台运行（本轮）

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R12 | 能否侦测正在运行的程序 | 在本地任务登记表中跟踪 `message` 启动的每个命令（前台与后台）；`message -ps` 列出任务状态/退出码/耗时，`message -status <id>` 查看单个任务（任务 id = 子进程 PID） | 命令运行中 `-ps` 显示 `running`；结束后记录为 `completed`/`failed` 并带退出码；进程已不存在的 running 记录显示为 `stale`；`-ps` / `-status` 不会启动任何命令 |
| R13 | 支持通过 `-d` 以 daemon 形式后台运行，效果与前台一致 | `-d` 启动一个脱离终端的 worker 进程执行原命令并立即返回（退出码 0）；worker 保持前台语义：相同选项（`-dry-run`、`-quiet`、`-timeout`、`MESSAGE_BODY`、`MESSAGE_ROBOT`）、相同渲染、相同并发推送、相同任务记录；stdout/stderr 写入状态目录下每任务日志文件 | `message -d -- cmd` 立即返回并打印任务 id 与日志路径；日志包含命令输出与通知内容；命令失败时任务记录以对应退出码记为 `failed`；`message -ps` 能看到后台任务 |

约束：

- **行为语义不变**：CLI 选项、环境变量、三种渲染、退出码映射、推送语义与 v0.1.0 相同；分层只是搬家，不是重写。用户可见文案按 R11 改为英文，这是本轮唯一有意的行为变化。
- **按 minor 升版并发布 v0.2.0**：结构调整改变了项目布局与导出面（新增可引用 API），按 R7 打 `v0.2.0` tag 走一遍 Release；`Version` 仍由 `-ldflags` 注入，默认 `dev`。
- **语言策略**：注释、日志、CLI 文案、debug 输出、提交信息此后一律英文；代码里唯一保留的中文是 `MESSAGE_ROBOT` 的渠道别名（`企业微信`、`飞书`），保证旧凭证继续可用。
- **v0.2.0 重打**：删除已发布的 v0.2.0 tag 与 Release，把「英文优先 + 文档」改动重新打进 v0.2.0 再发布（re-cut），不新增 v0.3.0。
- **任务跟踪范围（R12）**：只跟踪 `message` 自己启动的命令，这是任务登记表，不是通用进程扫描器；记录用子进程 PID 作 id，PID 复用最多影响存活判定，不会把无关进程显示成任务。
- **后台模式是薄封装（R13）**：`-d` 只负责脱离进程（Unix 用 setsid，Windows 用 detached 进程组），不做调度、排队、重试、自动重启或日志轮转。任务记录与后台日志位于 `MESSAGE_STATE_DIR`（默认 `~/.message`），可手动清理。

### 2.3 补充需求：钉钉、Slack 与 Discord 渠道

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R14 | 纳入钉钉、Slack、Discord 通知渠道 | 五个渠道共用同一 `Message` 模型与并发推送；钉钉发 markdown 并支持可选 HMAC-SHA256 加签，Slack 发 mrkdwn 文本到 Incoming Webhook，Discord 发彩色 embed 到频道 Webhook | `MESSAGE_ROBOT=dingtalk:<token>:<secret>,slack:<url>,discord:<url>` 可并发发送；HTTP 状态与业务错误码会报错；token/secret 不泄露；`-dry-run` 渲染所有已配置渠道 |

约束：

- **纯出站通知**：不做双向 Bot、不接收回调消息、不接受交互命令；
- **保持零第三方依赖**：仍只用标准库；
- **统一 `MESSAGE_ROBOT` 前缀配置**：`dingtalk:` / `slack:` / `discord:` 与 `wecom:` / `feishu:` 使用相同的 `channel:value` 语法（Slack/Discord 的 value 必须是完整 Webhook URL；钉钉支持 token / token:secret / 完整 URL / URL|secret；裸 URL 按 host 自动识别）。

### 2.4 补充需求：通过命令行直接发送文件（本轮）

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R15 | 增加一个参数，让 `message` 可以把文件直接发送到已配置的 `MESSAGE_ROBOT` | `-file <路径>` 是仅发文件模式：不执行命令，把文件上传到 `MESSAGE_ROBOT` 中的全部机器人。企业微信（上限 20 MiB，`upload_media` 后发 `msgtype=file`）与 Discord（multipart `files[0]`）支持 Webhook 直传文件；飞书、钉钉、Slack 的 Webhook 不支持上传文件，这些端点会跳过并向 stderr 打印明确错误，不新增凭证配置 | `message -file /path/report.pdf` 向支持渠道发送，并逐渠道打印 `delivered`/`skipped`/`failed`；`-dry-run` 展示各渠道文件名/大小且不上传；至少一个支持渠道成功且无支持渠道失败退出 `0`，支持渠道失败或没有任何支持渠道退出 `1`；`-file` 与 `-d`/`-ps`/`-status` 或命令参数同时使用退出 `2`；文件不存在/为目录退出 `1` |

约束：

- **纯出站通知**：仍然不做双向 Bot、回调或入站消息；
- **保持零第三方依赖**：只使用标准库；
- **复用 `MESSAGE_ROBOT`**：不新增机器人/凭证配置或目标筛选；不支持的渠道跳过并打印明确错误；
- **文件大小限制**：企业微信文件上限 20 MiB；Discord 遵循其 Webhook 上传限制；本轮不发送目录、压缩包或多文件。

## 3. 隐含需求（用户没写，但一个「包装器」必须有）

这些是 `time` 类工具的行为约定，不做就等于把用户的脚本弄坏：

| # | 隐含要求 | 原因 |
| --- | --- | --- |
| I1 | 子命令的 stdout/stderr 实时原样透传到终端——终端副本不改写、不整段缓冲；另有一份捕获副本（剥离 ANSI、保留最后 64 KiB）按 R18 附在通知中 | 否则 `message -- cmd \| grep x` 会失效，日志也会错乱 |
| I2 | `message` 的退出码必须等于被包装命令的退出码 | 否则 `if message -- deploy; then` 这类判断全部失真 |
| I3 | 命令被信号杀掉时要能区分（`128+信号值`），并在消息里说明 | CI 里 OOM / 超时被杀是常态，`exit 137` 与 `exit 1` 原因不同 |
| I4 | 推送失败不能影响命令本身的退出码，也不能让脚本挂住 | 群机器人故障（限流、网络）不应升级为业务失败；推送要有超时 |
| I5 | 命令不存在 / 无权限时给出清晰错误 | `message -- typo` 要像 shell 一样说明白，而不是静默推送一条「退出码 1」 |
| I6 | token 不得进入日志、错误信息、`ps` 之外的任何可见输出 | `MESSAGE_ROBOT` 里是可直接发消息的凭证 |
| I7 | 参数解析不能吞掉子命令的参数 | `message -- ls --version` 里 `--version` 属于 `ls` |

## 4. 非目标

明确不做，避免把薄壳做成平台：

- **不做任务调度器**：不排队、不重试、不自动重启、不做依赖编排；`-d` 只启动一个后台任务并登记它；
- **不做通用进程扫描 / 不做日志采集上传**：任务跟踪仅覆盖 `message` 启动的命令；后台输出只写入本地每任务日志文件（不上传、不轮转），通知里只嵌入 R18 捕获的 stdout/stderr 尾部；
- **不做多级通知策略**（只在结束时发一条，不区分成功/失败发不同群）；
- **不做飞书签名校验**（要求机器人关闭「签名校验」，见 README）；钉钉加签已支持，但 Slack/Discord 的交互式 Bot、回调与入站消息不在范围内；
- **不接管 shell 语义**：不解析管道、重定向、通配符——那是 shell 的事，`message` 只接收已经展开的 argv。
- **不做任意进程的监管或扫描**：`-kill` 只向 `message` 通过 `-d` 启动的后台任务发信号，不提供自动重启或进程托管；
- **不做基于 Bot token / 云盘的文件发送**：文件上传只使用现有 Webhook 的能力；飞书/钉钉/Slack 需要 bot token、媒体凭证或云盘 API 的文件发送不在范围内，目录、压缩包与多文件也不在范围内。

### 2.5 补充需求：通过 `MESSAGE_ROBOT` 增加 @ 提醒人（本轮）

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R16 | 不增加新参数，在 `MESSAGE_ROBOT` 上增加 @ 提醒人功能 | 每个渠道前缀支持 `<channel>@<target>[+<target>]`（JSON 键同样支持）；目标：企业微信 userid、中国手机号或 `all`；飞书 `open_id`/`user_id` 或 `all`；钉钉手机号、userId 或 `all`；Slack 用户 ID 或 `here`/`channel`/`everyone`/`all`；Discord 纯数字用户 ID、`&roleID` 或 `here`/`everyone`/`all`。提醒仅随命令完成通知发送（前台与 `-d`），`-file` 不使用。各渠道发送方式：企业微信在 markdown 报告后另发一条短 `text` 消息携带 `mentioned_list` / `mentioned_mobile_list`；飞书在卡片正文与文本回退前加 `<at>` 标签；钉钉设置 `at` 对象并在 markdown 中加 `@target`；Slack 前置 `<@ID>` / `<!here>` / `<!channel>`；Discord 增加顶层 `content` 与 `allowed_mentions` | `MESSAGE_ROBOT='wecom@alice+13800138000:<key>'` 可解析且 `-dry-run` 打印提醒列表；非法目标（空列表、空白、非法 Slack/Discord ID）在解析时报错；五渠道 payload 均有 httptest 单测 |
| R17 | 新增参数用于终止后台运行的 `message` 任务（已有 `-ps`/`-status`） | `message -kill <id>` 终止 `-d` 启动的运行中后台任务（id 为 `-ps` 显示的 worker PID）：Unix 向 worker 进程组发送 SIGTERM，worker 与被包装的命令/子进程一起停止；Windows 用 `taskkill /T /F` 终止进程树；worker 仍记录被中断的结果并正常发送通知；前台任务、已结束任务与未知 id 以退出码 `1` 拒绝；`-kill` 与 `-d`/`-ps`/`-status`/`-file` 或命令参数同用是 usage 错误（退出 `2`） | `message -kill <id>` 打印 `message: sent termination signal to job <id>` 并退出 `0`；任务记录以 `failed` 结束并带中断信号/退出码；随后 `-ps` 能看到该已结束任务；未知/非运行中/前台任务退出 `1` 并给出明确错误 |

约束：

- **复用 `MESSAGE_ROBOT`**：不新增命令行参数或凭证变量；扩展前缀仍保持纯出站；
- **零第三方依赖**：只用标准库（不引入提醒库）。

### 2.6 补充需求：把 stdout/stderr 捕获进推送消息（本轮）

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R18 | 捕获程序的标准输出和标准错误，尽可能保留原信息的输出格式，并把两个流输出到推送消息中；确认每个渠道对推送消息的最大限制，取所有渠道约束中的最小值作为输出内容的统一标准，防止消息被渠道拒收 | 默认开启捕获，不新增参数：stdout/stderr 经管道同时 tee 到终端与内存尾部缓冲（每个流保留最后 64 KiB）；捕获副本剥离 ANSI 转义序列，但保留换行、空格、缩进和字符内容。非空流在既有字段之后分别渲染为带标签的代码块（`stdout:` / `stderr:`）。整条报告控制在 **4096 UTF-8 字节**内（企业微信 markdown 4096 字节、飞书、钉钉、Slack、Discord 单条消息限制中的最小值）；超限时输出保留尾部并加 `… [truncated]` 标记，必要时同时裁剪 `Command`/`Host`/`Note` 字段。不拆分成多条消息 | `message -- sh -c 'echo out; echo err >&2'` 推送的消息包含独立的 `stdout` 与 `stderr` 代码块，终端仍实时输出；ANSI 只从捕获副本剥离；超长输出保留尾部且所有渠道 payload 不超过 4096 UTF-8 字节；单测覆盖 ANSI 剥离、尾部截断、UTF-8 安全、围栏转义与五渠道 payload |

约束：

- **管道 + tee，不用 PTY**：stdio 通过管道转发；检测 `isatty` 的程序可能关闭颜色或改变缓冲，这是为跨平台简单与零依赖接受的取舍；
- **不改写终端输出**：只有捕获副本做 ANSI 剥离和截断，终端仍收到原始字节；
- **单条消息预算**：4096 字节是整条通知的硬上限；输出可被裁剪以适配，但绝不拆成多条消息；
- **输出是不可信文本**：捕获输出是任意命令文本，可能包含敏感信息，会发送到已配置的机器人，并渲染在安全的代码围栏内。

### 2.7 补充需求：通过 MESSAGE_BODY 渲染 Note footer（本轮）

| # | 补充需求 | 解读 | 验收点 |
| --- | --- | --- | --- |
| R19 | 让 `MESSAGE_BODY` 控制 `Note:` 后面的值，并把 Note 行放到消息最底部作为小号灰色 footer；`MESSAGE_BODY` 为空时显示默认英文文案 | Note footer 在 stdout/stderr 之后渲染，始终是最后一个区块。非空 `MESSAGE_BODY` 即 `Note:` 后的文本；为空或纯空白时使用 `This message was sent by message (https://github.com/taylor840326/message).`。footer 计入既有 4096 字节整条消息预算，仅在必要时裁剪。各渠道原生弱化样式：企业微信灰色 `<font color="comment">`、飞书卡片 `note` 元素、Slack `context` block、Discord embed `footer`、钉钉引用行 | `-dry-run` 与五个渠道 payload 都只有一条 `Note:` 行且位于最后（stdout/stderr 之后）；`MESSAGE_BODY` 未设置/空白时显示默认文案；单测覆盖默认/自定义 Note、footer 位置、各渠道 footer 形态与 4096 字节预算 |

约束：

- **不新增命令行参数或环境变量**：`MESSAGE_BODY` 仍是唯一输入；footer 属于同一条消息，不单独推送；
- **解析向后兼容**：既有 `MESSAGE_BODY` 值继续生效并作为 Note 值显示（现在位于末尾 footer）；
- **预算不变**：4096 UTF-8 字节上限与尾部截断规则仍然生效；长元数据优先裁剪，再考虑 footer。

## 5. 验收标准

以下每一项都在本仓库的对应位置可复核（`docs/03-architecture.md` 的「验证记录」一节给了命令与结果）：

- [x] `message -- sh -c 'exit 7'` 的退出码是 `7`
- [x] `message -- sh -c 'exit 7'` 之后群里收到标题为「❌ Command failed (exit code 7)」的消息
- [x] `message -- <不存在的命令>` 退出码 `127`，stderr 有明确提示
- [x] `MESSAGE_BODY` 未设置或为空白时，消息最后一个区块是默认的 `Note:` footer；Note 始终位于 stdout/stderr 之后
- [x] 只配 `wecom` 时飞书收不到；只配 `feishu` 时企业微信收不到
- [x] 两个都配时并发发送，单渠道失败不影响另一渠道
- [x] `MESSAGE_ROBOT=garbage` 时报错并跳过推送，命令仍正常执行、退出码不变
- [x] `-dry-run` 打印两种渠道的最终渲染结果且不产生网络请求
- [x] `MESSAGE_ROBOT` 前缀可解析钉钉、Slack、Discord；钉钉加签会附加 `timestamp` 与 HMAC-SHA256 `sign`；Slack/Discord 必须填完整 URL
- [x] 单测覆盖钉钉/Slack/Discord 成功、协议错误、脱敏与 `-dry-run` 渲染
- [x] 推 `v0.1.0` 后 Release 页面有 6 个平台产物与 `checksums.txt`，校验全部通过
- [x] 从 Release 下载的 darwin-arm64 二进制 `--version` 输出 `message v0.1.0`
- [x] 结构为 `cmd/message/main.go` + 根包 `message`，仓库内不存在 `internal/`
- [x] 外部模块通过 `replace` 引入本仓库，可编译并调用 `Execute` / `Report` / `SendAll` / `notify.ParseRobots`
- [x] `message -ps` 列出前台与后台任务；`message -status <id>` 显示单个任务的状态、退出码、耗时与日志路径
- [x] 进程已消失的 running 任务被显示为 `stale` 而不是 `running`
- [x] `message -d -- sh -c 'echo hi; sleep 1; exit 5'` 立即返回并打印任务 id 与日志路径，任务记录最终为 `failed`、退出码 `5`
- [x] 后台任务日志包含命令输出与英文 dry-run 渲染；`-d` 继承 `-dry-run`、`-quiet`、`-timeout` 与 `MESSAGE_BODY`
- [ ] `message -file <path>` 可向企业微信、Discord 上传文件，飞书/钉钉/Slack 跳过并打印明确错误，退出码遵循 R15
- [ ] `-file -dry-run` 为支持渠道打印文件名/大小、为其他渠道打印不支持原因，不产生网络请求、不泄露凭证
- [ ] `MESSAGE_ROBOT='wecom@alice+13800138000:<key>'` 及飞书/钉钉/Slack/Discord 的等价前缀可解析出提醒目标，`-dry-run` 会列出
- [ ] 非法提醒目标在解析 `MESSAGE_ROBOT` 时报错
- [ ] 各渠道提醒 payload（企业微信额外 text、飞书 `<at>`、钉钉 `at`、Slack mention token、Discord `content` + `allowed_mentions`）均有单测覆盖
- [ ] `message -kill <id>` 能终止运行中的后台任务，任务记录以 `failed` 带上中断信号结束，未知/非运行中/前台任务以退出码 `1` 拒绝

- [x] `message -- sh -c 'echo out; echo err >&2'` 推送的消息包含独立的 `stdout` 与 `stderr` 代码块，同时终端仍实时输出
- [x] ANSI 转义序列仅从捕获副本剥离；换行、空格、缩进与字符内容保留
- [x] 超长 stdout/stderr 保留尾部并带截断标记，所有渠道 payload 均不超过 4096 UTF-8 字节
- [x] 捕获输出有单测覆盖 ANSI 剥离、尾部捕获、截断、UTF-8 安全、围栏转义与五个渠道
- [x] `Note:` footer 始终在最后、使用各渠道原生弱化样式，`MESSAGE_BODY` 未设置/空白时回退默认英文文案
