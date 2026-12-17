---
name: verify-new-api
description: "通过真实 HTTP 接口验证 New API 网关。在修改初始化、会话、令牌、渠道、模型列表、聊天中转或计费后，用隔离的 SQLite 实例复现并保存可核对的证据。"
---

# 验证 New API

先读[功能地图](features/README.md)，选出受影响的入口。这里验证 Go 服务的控制台 API 和 OpenAI 兼容 API。Default、Classic 和 Electron 的界面交互需要单独验证。

## Launch

从仓库根目录执行。需要 Linux、Bash、Git、Go（按 `go.mod`）、Python 3.10+ 标准库、`sha256sum` 和允许创建网络及 PID 命名空间的 `bwrap`。首次构建或任一主题缺少 `dist/index.html` 时，先用 Bun 执行 `make build-all-web`。两个主题都是 `main.go` 的嵌入依赖。公共构建目录只准备一次，构建期间不要并发启动验证。

```bash
.agents/skills/verify-new-api/verify
```

保持终端打开。启动器编译当前工作树，清空服务环境，在私有网络的 `127.0.0.1:3000` 运行。每次都有独立的临时目录、SQLite 库、会话密钥和随机密码。可并行运行独立实例，宿主机的同名端口属于其他服务。隔离失败时停止并报告错误，切勿连接宿主机端口或复用开发库。

等待 `PASS doctor`、`READY verify-…` 和 `verify>`。此前必须完成数据库迁移，确认 `GET /api/setup` 显示未初始化且无 root，用 `POST /api/setup` 创建 `verifyroot`，再通过 `POST /api/user/login` 登录。结束时在同一提示符输入 `cleanup`。

## Doctor

遇到异常先在当前 `verify>` 输入 `doctor`。它只读检查当前子进程的可执行文件、私有端口返回的 `X-New-Api-Version` 和 `GET /api/status` 中的构建标识，核对 `GET /api/setup` 及 `GET /api/user/self` 返回的已启用管理员身份。构建标识来自本次二进制 SHA-256 的前 16 位。预期输出为 `PASS doctor`。

另起 `verify doctor` 会初始化新实例。原实例若已退出，先查看该次证据，再用新实例复现。

## Drive

在 `verify>` 输入功能名，每行一条。支持 `session`、`tokens`、`channels`、`chat`。无交互终端时直接运行下列命令，启动、首次 doctor 和清理均自动执行。

```bash
.agents/skills/verify-new-api/verify session tokens channels chat
```

按[功能地图](features/README.md)逐项核对入口和结果。管理请求用登录响应设置的 `session` Cookie 和登录用户 ID 对应的 `New-Api-User`。令牌请求单独使用 `Authorization: Bearer sk-…`。只有 `chat` 启动回环地址上的供应商替身。真实网关负责鉴权、选路、转发、计费和记录日志。

## Evidence

记录启动器打印的绝对路径。每次运行在仓库已忽略的 `.tmp-newapi-verify/run-*` 下保留独立目录。

- `revision` 记录 Git HEAD，`build.sha256` 标识包含本地改动的实际二进制。
- `events.jsonl` 按顺序记录功能、方法、路径、鉴权类别、选定的请求和响应字段、HTTP 状态、请求 ID 及断言结果。按 `feature` 区分入口。勿保存密码、密钥、Cookie 或原始日志。
- `exit-code` 在清理后写入。确认文件仍在，退出码为 0，所选功能各有 `PASS`，末条 `cleanup` 记录包含 `stopped: true` 和 `exit_code: 0`。失败时报告命令、失败的入口、前置条件和证据目录。

证明必须包括真实用户请求、响应和独立回读。变更后检查列表、权限或用量流水。只在已有外部服务边界使用替身。验证预演或测试模式时，实际观察网络命中次数、文件或账目变化，说明哪些副作用发生了。仅有最终截图、内部赋值或 HTTP 200 都不足以证明成功。

## Cleanup

在同一 `verify>` 输入 `cleanup` 或发送 EOF。批处理结束或断言失败时自动退出。驱动只终止自己启动的网关子进程并等待退出。供应商套接字关闭，私有网络和临时文件系统随实例消失，启动器删除本次编译目录。保留证据目录。不要按进程名杀服务或执行 `make reset-setup`。

## Helpers

- [verify](verify) 是入口。单项示例为 `.agents/skills/verify-new-api/verify chat`。
- [drive.py](drive.py) 由入口在隔离环境内调用，例如 `python3 -I /tmp/drive.py chat`。通过入口传入功能名，别在宿主机直接运行驱动。
