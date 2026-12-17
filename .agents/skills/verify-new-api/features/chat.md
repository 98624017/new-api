# 聊天中转与消费核对

客户端发出一次非流式聊天请求，收到回答后，用户可以在个人日志、钱包及令牌用量中核对这笔消费。

## Sub-features

- `chat-relay` 用令牌发起聊天并核对上游收到的请求和客户端回答。
- `chat-log` 从个人日志按请求 ID 查找唯一一次消费。
- `chat-quota` 核对钱包扣减和令牌用量。

## How to get to it (user POV)

- OpenAI 兼容客户端通过 `POST /v1/chat/completions` 发消息。
- 登录用户通过 `GET /api/log/self` 及 `GET /api/user/self` 查看消费和钱包，令牌持有者通过 `GET /api/usage/token/` 查余额。

## Driving it with verify

Preconditions:

- `doctor` 已通过，账号有可用余额，令牌和渠道为空。驱动通过[令牌](tokens.md)和[渠道](channels.md)管理接口创建测试资源，并为供应商分配私有回环端口。

- **发起聊天。** 运行 `.agents/skills/verify-new-api/verify chat`，或在 `verify>` 输入 `chat`。检查请求前的钱包余额。对 `gpt-4o-mini` 发送 `Reply with verify-ok.`，设置 `stream=false`。
- **核对转发。** 上游仅接受匹配的路径、模型、用户消息和渠道凭据。`provider_hits` 应为 1，客户端收到 `verify-ok`，用量为输入 80、输出 20、合计 100 个 token。
- **按单查账。** 将响应头 `X-Oneapi-Request-Id` 对应的 `request_id` 与 `GET /api/log/self?type=2&request_id=…` 返回的唯一一笔消费配对，逐项核对令牌名、模型和输入输出数量。
- **交叉核对。** 钱包前后差额、日志 `quota`、令牌 `total_used` 和 `500000 - total_available` 均相等且大于零。驱动删除渠道和令牌，输出 `PASS chat`。

## Gotchas

- 按聊天请求的 ID 匹配日志。读取日志这个请求也有自己的 ID。
- 只有供应商响应由本地替身提供。真实供应商可用性、流式返回、生产价格均未覆盖。若缺少模型定价或额度不足，保留失败记录，不能改成只检查模型目录。
