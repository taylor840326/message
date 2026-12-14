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
        │ os/exec（stdio 继承）    │ 调用
        ▼                          ▼
┌───────────────┐        ┌──────────────────────────────────────────────┐
│ 被包装的命令   │        │              notify（公开库）                │
│ 任意程序       │        │  ParseRobots → []Endpoint                    │
│ stdin/stdout/  │        │  Message.Text()/Markdown()/CardBody()        │
│ stderr 直连终端│        │  Endpoint.Send(ctx)                          │
└───────────────┘        └───────┬───────────────────────┬──────────────┘
                                 ▼                       ▼
                        ┌────────────────┐      ┌────────────────┐
                        │ 企业微信 webhook│      │  飞书 webhook  │
                        │ ?key=<key>     │      │ /hook/<token>  │
                        └────────────────┘      └────────────────┘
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
├── exec.go                      # Result、Execute/ExecuteWith、ExitStatus、Hostname
├── shell.go                     # JoinCommand、ShellQuote
├── send.go                      # Report、SendAll、Notify、PrintDryRun
├── shell_test.go                # JoinCommand/ShellQuote 单测
├── exec_test.go                 # 执行器：退出码、启动失败、空 argv
├── send_test.go                 # Report 映射、SendAll 下标对齐、dry-run 渲染
├── notify/                      # 公开通知包（原 internal/notify）
│   ├── notify.go                # 模型、渲染、配置解析、HTTP 传输、脱敏
│   ├── wecom.go                 # 企业微信协议（markdown 消息）
│   ├── feishu.go                # 飞书协议（卡片 + 文本回退）
│   └── notify_test.go           # httptest 协议测试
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
}
func (r Result) Duration() time.Duration
func (r Result) Succeeded() bool

// package notify（公开通知包）
type Kind string                    // "wecom" | "feishu"
const (KindWeCom, KindFeishu)

type Endpoint struct {              // 一个已配置的机器人
	Kind Kind
	Key  string                     // 机器人 key/token，或整条 webhook URL
}

type Message struct {               // 一次命令执行的完整结果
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

- `Result` 与 `notify.Message` 的边界：`Result` 是「执行事实」，`Message` 是「渲染输入」；`Report(res, note)` 做一次显式转换，避免两个包互相 import；
- `Endpoint.Key` 两种形态（裸 key / 完整 URL）由 `webhookURL()` 归一，上层无需区分；
- `Message` 是不可变的 DTO：`Send` 只读，三种渲染方法都由它派生，保证「企业微信/飞书/dry-run 看到的是同一份事实」。

## 4. 关键时序

### 4.1 正常执行

```
shell          message               子进程              notify             webhook
  │  message -- make -j8 │              │                  │                  │
  ├──────────────────────►│ exec.Start   │                  │                  │
  │                       ├─────────────►│                  │                  │
  │      (stdio 直连，输出直接到终端)     │                  │                  │
  │                       │  Wait()      │                  │                  │
  │                       │◄─────────────┤ exit 0           │                  │
  │                       ├─ ParseRobots ────────────────►  │                  │
  │                       ├─ Send(并发) ──────────────────►│ POST ───────────►│
  │                       │              │                  │◄──── 200 ok ─────┤
  │◄────── exit 0 ────────┤              │                  │                  │
```

### 4.2 推送失败

```
message ── Send ──► 404/timeout ──► 收集错误 ──► stderr 打印 ──► 仍然 exit <子命令退出码>
```

推送链路对退出码**没有任何写权限**：`SendAll` 只把错误返回到下标对齐的切片里，`Main` 打印后仍然 `return res.ExitCode`。

## 5. 错误模型

| 层 | 错误来源 | 处理方式 | 对用户可见性 |
| --- | --- | --- | --- |
| 参数层 | flag 解析失败 | usage + exit 2 | stderr |
| 启动层 | 命令不存在/无权限 | exit 127 + 明确提示 | stderr |
| 执行层 | 退出码/信号 | 折算为数字，不打印 | 消息体 + 退出码 |
| 配置层 | `MESSAGE_ROBOT` 非法 | 打印后跳过推送，退出码不变 | stderr |
| 传输层 | HTTP 非 200 / 业务 errcode / 超时 | 聚合并排序打印，退出码不变 | stderr |
| 渲染层 | JSON 编码失败 | 基本不可能（纯结构体）；失败计入该渠道错误 | stderr |

原则：**错误只降级，不升级**——任何一层出错都不会改变「被包装命令」的语义。

## 6. 安全模型

| 资产 | 风险 | 对策 |
| --- | --- | --- |
| 机器人 token | 出现在错误日志、`-dry-run` 输出、进程参数 | token 只从环境变量读（不进 argv）；错误串统一 `redactURL`；`Endpoint.Redacted()` 输出 `企业微信:****`；`*url.Error` 被剥壳 |
| GitHub Actions 凭证 | workflow 被滥用改写发布 | `ci.yml` 只读权限；`release.yml` 只给 `contents: write`，且仅 tag 触发 |
| 供应链 | 依赖投毒 | 运行时零第三方依赖；CI 只使用官方 action（`actions/*`）与 `softprops/action-gh-release` |
| 误发到错误机器人 | 裸 token 被猜成另一渠道 | 解析器拒绝无渠道前缀的 token（设计 D9） |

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

新增一个渠道（例如钉钉/Telegram），改动面固定在五处：

1. `notify.go`：`Kind` 增加常量；
2. `notify.go`：`normalizeKind` / `kindFromURL` / `webhookURL` / `Name` / `Send` 分支；
3. 新增 `notify/<vendor>.go`：实现 `send<X>(ctx, Message) error`，遵循「非 200 或业务错误码非 0 即报错」的约定；
4. `notify_test.go`：httptest 覆盖成功与错误码两条路径；
5. README/docs：环境变量写法与协议说明。

新增消息字段：在 `Message` 加字段 → `fields()` 插入位置 → 三种渲染自动生效 → 补渲染单测。**不要**在 `wecom.go`/`feishu.go` 里各自拼字段，否则三种渲染会漂移。

新增 CLI 选项：`message.Main` 里 `fs.Bool/Duration`（`cmd/message` 只接线，不放 flag），注意保持「解析到第一个非选项参数即停止」的行为（设计 D11）。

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
