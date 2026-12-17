# 027 网关 HTTP 验证技能

[verify-new-api](../../.agents/skills/verify-new-api/SKILL.md) 从当前工作树编译 New API，在 Linux 独立网络和临时目录中启动空 SQLite 库。通过安装和登录接口建立管理员会话，按[功能地图](../../.agents/skills/verify-new-api/features/README.md)验证令牌、模型目录、聊天中转和消费。只模拟外部模型供应商。

## 恢复与风险

按序重放 `patches/027-verify-new-api.patch`。手工恢复时保留入口、功能索引、四份功能说明和两个可执行脚本。上游变更后对照 `main.go`、`router/api-router.go`、`router/channel-router.go` 和 `router/relay-router.go` 复核启动、鉴权及响应，再同步更新驱动和地图。

服务默认监听所有网卡，启动器依赖 `bwrap` 的私有网络隔离首次设置入口。不要去掉隔离或使用已有数据库。证据只保留核验所需字段，扩充接口时检查请求、响应及错误路径均不泄露凭据。

## 验证

在 Linux 上准备 Go、Bun、Python 3.10+ 和可用的 `bwrap`。若缺少嵌入资源，先运行 `make build-all-web`。从仓库根目录执行以下命令。

```bash
.agents/skills/verify-new-api/verify session tokens channels chat
make verify-patches
```

第一条命令应通过 doctor 和四项验证。退出后检查打印的 `.tmp-newapi-verify/run-*` 目录中仍有构建摘要、版本、请求证据及退出码。第二条命令校验补丁重放、构建及项目回归，HTTP 验证需单独运行。
