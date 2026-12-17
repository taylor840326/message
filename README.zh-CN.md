# message

[English](README.md) | 简体中文

`message` 是一个用 Go 写的小工具：像 `time(1)` 一样把它放在命令前面，命令结束后把执行结果推送到**企业微信**、**飞书**、**钉钉**、**Slack** 和/或 **Discord** 群机器人 / Webhook。

```console
$ MESSAGE_ROBOT=wecom:<key>,feishu:<token> message -- make -j8
$ MESSAGE_ROBOT=dingtalk:<token>:<secret>,slack:<webhook-url>,discord:<webhook-url> message -- make -j8
```

命令的输出会原样透传到终端，同时也会被捕获：命令结束后，stdout 与 stderr 的尾部会随通知一起推送，整条消息上限为 4096 UTF-8 字节。`message` 自身的退出码与被执行命令完全一致，因此可以直接放进脚本、CI、crontab 里，不影响原有判断逻辑。

## 特性

- 命令执行完毕后推送：命令及参数、开始时间、完成时间、耗时、退出码、主机名、特殊说明
- 默认捕获 stdout 与 stderr（捕获副本剥离 ANSI 转义序列），非空流以独立的带标签代码块写入通知；整条消息控制在 4096 UTF-8 字节内，超长保留尾部并加截断标记
- 企业微信（markdown 消息 + 红色/绿色标题）、飞书（交互式卡片，卡片被禁用时自动回退纯文本）、钉钉（markdown 消息，可选 HMAC-SHA256 加签）、Slack（Incoming Webhook，mrkdwn）与 Discord（频道 Webhook，彩色 embed）
- 运行时**零第三方依赖**，单个静态二进制
- 多平台交叉编译：Linux / macOS / Windows × amd64 / arm64（GitHub Actions 打 tag 自动发布）
- 推送失败只打印到 stderr，不改变命令本身的退出码
- 可作为 Go 库引用（`message.Execute` / `Report` / `SendAll` / `notify.ParseRobots`），也可只取其中一段
- 本地任务登记表跟踪它启动的每个命令：`message -ps` 列出运行中/已结束任务，`message -status <id>` 查看详情，`message -kill <id>` 终止正在运行的后台任务
- 后台模式：`message -d -- cmd` 脱离终端运行命令，输出写入每任务日志，通知效果与前台一致
- 直接发送文件：`message -file <path>` 把本地文件上传到已配置的机器人（企业微信、Discord 直发；其余渠道跳过并打印明确错误）后退出
- 在 `MESSAGE_ROBOT` 里用 `@target` 渠道前缀配置提醒人（不增加新参数）

## 文档

英文文档是主版本，中文镜像在 [`docs/zh-CN/`](docs/zh-CN/README.md)：

- [docs/zh-CN/README.md](docs/zh-CN/README.md) — 文档索引
- [需求](docs/zh-CN/01-requirements.md)：背景、需求拆解、范围边界、验收标准
- [实现方案](docs/zh-CN/02-design.md)：执行流程、关键设计取舍、渲染与协议、退出码、边界情况
- [架构](docs/zh-CN/03-architecture.md)：组件与分层、数据模型、时序、错误与安全模型、发布流程、扩展点

英文原文：[README.md](README.md) · [docs/](docs/README.md)

## 安装

### 下载二进制

从 [Releases](https://github.com/taylor840326/message/releases) 下载对应平台压缩包，解压后放到 `PATH` 里：

```console
$ tar -xzf message-v0.2.0-linux-amd64.tar.gz
$ sudo install -m 0755 message-v0.2.0-linux-amd64 /usr/local/bin/message
```

### 从源码安装

```console
$ go install github.com/taylor840326/message/cmd/message@latest
```

## 用法

```console
message [选项] -- <命令> [参数...]
message [选项] <命令> [参数...]
message -d [选项] -- <命令> [参数...]
message [选项] -file <路径>
message -ps
message -status <任务id>
message -kill <任务id>
```

`message` 会解析自己的选项，遇到第一个非选项参数（或 `--`）后，剩下的全部原样交给子进程。因此子命令自己的参数即使和 `message` 的选项同名也不会被误吃：

```console
$ message -- ls --version   # --version 属于 ls
```

选项：

| 选项 | 说明 |
| --- | --- |
| `-dry-run` | 只把将要发送的内容打印出来，不真正发送 |
| `-quiet` | 不打印推送成功信息 |
| `-timeout 10s` | 单次推送的超时时间 |
| `-version` | 打印版本号 |
| `-d` | 在脱离终端的后台 worker 中运行命令并立即返回 |
| `-ps` | 列出 `message` 启动的任务（前台与后台） |
| `-status <id>` | 查看单个任务（id 为 `-ps` 显示的 PID） |
| `-kill <id>` | 向运行中的后台任务（`-d` 启动）及其进程组发送 SIGTERM；Windows 上强制终止整个进程树 |
| `-file <路径>` | 把本地文件上传到已配置的机器人后退出。不执行命令；企业微信与 Discord 直发，其余渠道跳过并打印明确错误 |

### 环境变量

| 变量 | 说明 |
| --- | --- |
| `MESSAGE_ROBOT` | **必填**。机器人凭证，见下方格式；未设置时只执行命令、不推送 |
| `MESSAGE_BODY` | 显示在消息最底部（stdout/stderr 之后）`Note:` 后的文本，以小号灰色字体呈现；未设置或为空白时默认为 `This message was sent by message (https://github.com/taylor840326/message).` |
| `MESSAGE_STATE_DIR` | 任务记录与后台日志的存放目录（默认 `~/.message`） |

`MESSAGE_ROBOT` 支持以下写法，多个渠道用逗号分隔，会并发推送：

```console
# 1) 渠道:token（推荐）
MESSAGE_ROBOT=wecom:<企业微信key>,feishu:<飞书token>,dingtalk:<token>:<secret>,slack:<slack-webhook-url>,discord:<discord-webhook-url>

# 2) 等号形式，用分号分隔
MESSAGE_ROBOT="wecom=<key>;feishu=<token>"

# 3) JSON
MESSAGE_ROBOT='{"wecom":"<key>","feishu":"<token>"}'

# 4) 直接给完整 webhook 地址（适合网关/代理转发）
MESSAGE_ROBOT="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=<key>"
MESSAGE_ROBOT="https://open.feishu.cn/open-apis/bot/v2/hook/<token>"
MESSAGE_ROBOT="https://oapi.dingtalk.com/robot/send?access_token=<token>"
MESSAGE_ROBOT="https://hooks.slack.com/services/T000/B000/XXXX"
MESSAGE_ROBOT="https://discord.com/api/webhooks/<id>/<token>"
```

渠道前缀支持 `wecom` / `wx` / `qywx` / `企业微信`、`feishu` / `lark` / `fs` / `飞书`、`dingtalk` / `ding` / `钉钉`、`slack`、`discord`。Slack 与 Discord 必须填完整 Webhook URL（`slack:<url>`、`discord:<url>`，或直接给 URL 自动识别）。钉钉支持 `<access-token>`、`<access-token>:<sign-secret>`、完整 Webhook URL、或 `<完整URL>|<sign-secret>`；带 signing secret 时自动附加 HMAC-SHA256 的 `timestamp` 与 `sign` 查询参数。不带前缀的裸 token 无法判断渠道，会直接报错。

### @ 提醒人

在渠道前缀上添加 `@<target>[+<target>]` 即可配置提醒列表，不需要新增命令行参数：

```console
$ MESSAGE_ROBOT='wecom@alice+13800138000:<key>,feishu@ou_xxx:<token>,dingtalk@13800138000:<token>:<secret>,slack@U012AB3CD:<webhook-url>,discord@123456789012345678:<webhook-url>' message -- ./deploy.sh
$ MESSAGE_ROBOT='{"wecom@alice":"<key>"}' message -- make -j8
```

| 渠道 | 支持的目标 | 提醒如何发送 |
| --- | --- | --- |
| 企业微信 | 成员 userid、中国手机号、`all` | markdown 报告后另发一条短 `text` 消息，带 `mentioned_list` / `mentioned_mobile_list` |
| 飞书 | `open_id` / `user_id`、`all` | 卡片正文前加 `<at id=...></at>`（文本回退用 `<at user_id="...">`） |
| 钉钉 | 手机号、userId、`all` | `at.atMobiles` / `at.atUserIds` / `at.isAtAll`，并在 markdown 中追加 `@target` |
| Slack | 用户 ID（如 `U012AB3CD`）、`here`、`channel`、`everyone`、`all` | 消息开头加 `<@U012AB3CD>` / `<!here>` / `<!channel>` |
| Discord | 纯数字用户 ID、`&roleID`、`here`、`everyone`、`all` | `content` 中加 `<@ID>` / `<@&ID>` / `@here`，并带 `allowed_mentions` |

提醒只随命令完成通知发送（前台与 `-d` 后台任务），`-file` 会忽略。非法目标（例如把 Slack 用户名当 ID）会在解析 `MESSAGE_ROBOT` 时报错；`-dry-run` 会打印每个渠道的提醒列表。

### 推送效果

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

`Note:` 行始终位于消息最底部，并按各渠道原生的小号/弱化样式渲染：企业微信灰色 comment 字体（`<font color="comment">`）、飞书卡片 `note` 元素、Slack `context` block、Discord embed footer、钉钉引用行。`MESSAGE_BODY` 未设置或为空白时显示默认英文文案。

命令失败时标题变成 `❌ Command failed (exit code N)`，飞书卡片标题变红；命令被杀掉时是 `⚠️ Command interrupted (signal: killed)`。Slack 使用 mrkdwn（`*加粗*`、反引号命令）；Discord 渲染彩色 embed（绿色成功 / 橙色中断 / 红色失败）。推送文案默认英文，渠道别名（`企业微信` / `飞书` / `钉钉`）仍可作为输入兼容。

### 捕获输出

命令的 stdout 与 stderr 会原样透传到终端，同时被捕获用于通知。捕获副本会剥离 ANSI 转义序列；非空流在末尾 `Note:` footer 之前以带标签的独立代码块展示：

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

整条报告上限为 **4096 UTF-8 字节**——五个渠道中单条消息最严格的限制（企业微信 markdown）。输出过长时保留尾部并加 `… [truncated]` 标记，必要时同时裁剪 `Command` / `Host` / `Note` 字段，保证消息不超限。捕获默认开启、无需参数；每个流最多在内存中保留最后 64 KiB。由于 stdout/stderr 经由管道转发，检测 TTY 的程序可能关闭颜色或改变缓冲行为；终端上的输出副本不做任何改写。

### 退出码

| 场景 | 退出码 |
| --- | --- |
| 命令执行成功 | `0` |
| 命令执行失败 | 命令本身的退出码 |
| 命令被信号中断 | `128 + 信号值`（如 SIGKILL → `137`） |
| 命令无法启动（不存在、无权限） | `127` |
| `message` 参数错误 | `2` |
| 推送失败 | 不改变退出码，只在 stderr 提示 |
| `-d` 后台任务启动成功 | `0`（父进程在 worker 启动后立即返回） |
| `-d` 后台任务启动失败 | `1` |
| `-ps` / `-status` 失败或任务不存在 | `1` |
| `-kill` 任务不存在、非运行中任务、前台任务或终止失败 | `1` |
| `-file` 至少一个支持渠道发送成功且无支持渠道失败 | `0` |
| `-file` 发送失败（支持渠道失败，或没有任何已配置渠道支持文件） | `1` |

### 先预览，再发送

```console
$ MESSAGE_ROBOT=wecom:demo MESSAGE_BODY="夜间构建" message -dry-run -- sh -c 'echo hi; sleep 1'
```

### 后台运行与任务跟踪

用 `-d` 在后台运行非交互命令；worker 保持相同选项、渲染与推送效果，stdout/stderr 写入每任务日志文件：

```console
$ MESSAGE_ROBOT=wecom:<key>,feishu:<token> message -d -- ./nightly.sh
message: started in background
  job: 83142
  log: /home/me/.message/logs/daemon-1797411588961835000.log
```

父进程打印任务 id（即 worker 的 PID）与日志路径后立即退出 `0`；任务的退出码与通知结果记录在任务记录和日志中，不体现在父进程退出码上。

`message` 启动的每个命令（前台或后台）都会登记在 `~/.message/jobs/`（可用 `MESSAGE_STATE_DIR` 覆盖）。查看方式：

```console
$ message -ps
PID    STATUS     EXIT  ELAPSED  COMMAND             LOG
83168  completed  0     0s       sh -c 'echo fg'     -
83142  running    -     1s       ./nightly.sh        /home/me/.message/logs/daemon-1797411588961835000.log

$ message -status 83142
```

进程已消失的 running 记录会显示为 `stale`。任务跟踪只覆盖 `message` 启动的任务（不是通用进程扫描器），后台日志不做轮转，需要时手动清理 `<state>/logs/` 下的旧文件。

用 `-kill <id>`（id 为 `-ps` 显示的任务号）终止运行中的后台任务：

```console
$ message -kill 83142
message: sent termination signal to job 83142
```

Unix 上会向后台 worker 的整个进程组发送 SIGTERM，使被包装的命令及其子进程一起停止，同时 worker 仍会记录被中断的结果并正常发送通知。前台任务和已结束的任务会被拒绝；任务不存在、非运行中或终止失败时 `-kill` 退出 `1`。

### 发送文件

用 `-file <路径>` 把本地文件发送到 `MESSAGE_ROBOT` 中配置的所有机器人；这是仅发文件模式，不执行命令：

```console
$ MESSAGE_ROBOT=wecom:<key>,discord:<webhook-url> message -file ./report.pdf
message: delivered file report.pdf to WeCom
message: delivered file report.pdf to Discord
```

| 渠道 | Webhook 能否直发文件 | `-file` 下的行为 |
| --- | --- | --- |
| 企业微信 | 能（`upload_media` 后发 `msgtype=file`） | 上传文件（上限 20 MiB）后发送 media_id |
| Discord | 能（multipart `files[0]` + `payload_json`） | 上传文件到频道 Webhook |
| 飞书 | 不能（需要 bot token / 云盘 API，Incoming Webhook 不支持） | 跳过，打印明确的 `file delivery skipped ... not supported` 错误 |
| 钉钉 | 不能（需要机器人媒体上传凭证，仅 Webhook 拿不到） | 跳过并打印明确错误 |
| Slack | 不能（Incoming Webhook 不能带附件，需要 bot 的 `files.upload`） | 跳过并打印明确错误 |

- 文件必须是普通文件（路径不存在或为目录时退出 `1`）。
- `-file` 不能与 `-d`、`-ps`、`-status`、`-kill` 或命令参数同时使用（退出 `2`）。
- `-dry-run` 对每个渠道打印 `===== <渠道> file =====`、文件名与大小（不支持渠道打印 `(unsupported)` 与原因），不执行任何上传；只要存在支持渠道即退出 `0`。
- `-quiet` 关闭各渠道成功提示；`-timeout` 作用于每个渠道；失败与跳过信息始终打印到 stderr。

## 作为库使用

仓库是普通 Go module，根包 `message` 与 `notify` 都可以直接 import（不经过 `internal/`）：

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

    // 一行：跑命令 + 推送
    res, errs := message.Notify([]string{"make", "-j8"}, endpoints, "夜间构建", 10*time.Second)
    for _, err := range errs {
        log.Println("push failed:", err)
    }
    os.Exit(res.ExitCode)
}
```

各层也可以单独取用：

| API | 用途 |
| --- | --- |
| `message.Execute(argv)` / `ExecuteWith(...)` | 执行并计时，返回 `Result`（退出码、信号、起止时间、捕获的 stdout/stderr） |
| `message.Report(res, note)` | 把 `Result` 转成 `notify.Message` |
| `message.SendAll(endpoints, msg, timeout)` | 并发推送到任意数量渠道，错误按下标对齐 |
| `message.SendFiles(endpoints, file, timeout)` | 并发上传 `notify.File`，每个端点对应一个错误（下标对齐） |
| `message.PrintFileDryRun(w, endpoints, file)` | 渲染 `-file -dry-run` 将要发送的内容 |
| `message.JoinCommand(argv)` | 还原可直接粘贴重跑的命令行 |
| `message.Main(args, stdin, stdout, stderr)` | 完整 CLI 行为，返回退出码 |

`notify` 包提供 `ParseRobots`、`Message.Text/Markdown/CardBody`、`Endpoint.Send` 以及 `Endpoint.SendFile`（配合 `SupportsFile` / `FileSupportError`），实现见 [docs/zh-CN/02-design.md](docs/zh-CN/02-design.md) §11。

## 企业微信 / 飞书机器人怎么建

- 企业微信：群聊 → 右上角 `...` → 群机器人 → 添加 → 复制 Webhook 里的 `key`。
- 飞书：群设置 → 群机器人 → 添加自定义机器人 → 复制 Webhook 地址里最后一段（去掉 `https://open.feishu.cn/open-apis/bot/v2/hook/`）。若机器人开了「签名校验」，本工具不负责签名，请在机器人设置里关闭，或改用免签名的自定义机器人。
- 钉钉：群设置 → 机器人 → 添加机器人 → 复制 Webhook 地址（开启「加签」时同时复制 secret；关键词或 IP 白名单安全设置无需在 `message` 里额外配置）。用 `dingtalk:<access-token>:<sign-secret>` 或 `<url>|<sign-secret>` 启用加签。
- Slack：为频道创建 Incoming Webhook（Slack app → Incoming Webhooks → Add New Webhook to Workspace），使用完整 URL，带 `slack:` 前缀或直接粘贴 URL。
- Discord：频道设置 → 集成 → Webhook → 创建 Webhook，复制 Webhook URL，带 `discord:` 前缀或直接粘贴 URL。

所有渠道都是纯出站 HTTP POST 通知：`message` 不运行 Bot、不接收回调消息、不接受交互命令。

## 本地开发

```console
$ make check   # gofmt + go vet + go test
$ make build   # 产出 bin/message（构建目标 ./cmd/message）
$ make dist    # 交叉编译 6 个平台到 dist/
```

## 发布

打 tag 即触发 GitHub Actions 编译并创建 Release：

```console
$ git tag v0.2.0
$ git push origin v0.2.0
```

产物：`message-v0.2.0-{linux,darwin,windows}-{amd64,arm64}`（Windows 为 `.zip`，其余为 `.tar.gz`），附 `checksums.txt`。

## License

[MIT](LICENSE)
