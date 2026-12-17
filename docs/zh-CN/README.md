# message 文档

[English](../README.md) | 简体中文

本目录是 [`docs/`](../README.md) 的简体中文镜像；英文文档为主版本，两者内容一一对应。

`message` 是一个模仿 `time(1)` 的命令包装器：命令执行结束后，把「命令及参数、开始时间、完成时间、特殊说明」推送到群机器人 / Webhook：企业微信、飞书、钉钉、Slack 和 / 或 Discord。

| 文档 | 内容 | 适合谁 |
| --- | --- | --- |
| [01-requirements.md](01-requirements.md) | 背景、需求逐条拆解、范围边界、非目标、验收标准 | 想知道「要做什么、不做什么」 |
| [02-design.md](02-design.md) | 总体流程、关键技术决策与取舍、消息渲染、退出码、边界处理 | 想知道「为什么这么实现」 |
| [03-architecture.md](03-architecture.md) | 组件划分、包依赖、数据模型、时序、错误与安全模型、构建发布、扩展点 | 想改代码或接入新渠道 |

## 一页速览

```console
$ export MESSAGE_ROBOT="wecom:<key>,feishu:<token>"
$ export MESSAGE_BODY="nightly build"      # 可省略，省略时显示默认 Note footer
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

Note: nightly build
```

- 命令的 stdout/stderr 仍原样透传到终端，同时剥离 ANSI 后的尾部以独立 `stdout:` / `stderr:` 代码块在末尾 `Note:` footer 之前随通知发送（整条消息限制 4096 UTF-8 字节，裁剪时保留尾部并标记 `… [truncated]`）；`message` 退出码与被包装命令一致
- 推送失败只写 stderr，不改变退出码
- 支持渠道：企业微信、飞书、钉钉（可选加签）、Slack、Discord——全部为纯出站 HTTP POST 通知，零第三方依赖
- 运行时零第三方依赖，单二进制；打 `v*` tag 自动发布 6 个平台产物
- 结构为 `cmd/message` + 根包 `message` + 公开 `notify`，可作为 Go 库引用（见 README「作为库使用」）
- 每个命令都会在本地登记（`message -ps` / `-status <id>`），`message -d -- cmd` 可脱离终端运行并写入每任务日志；`message -kill <id>` 可终止运行中的后台任务
- `message -file <path>` 可直接把本地文件发送到已配置的机器人（企业微信、Discord 支持 Webhook 文件上传，其余渠道跳过并打印明确错误）
