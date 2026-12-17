# 渠道与可用模型

管理员增加或删除渠道后，持有可用令牌的客户端可以看到模型目录随之变化。

## Sub-features

- `channel-add` 创建单密钥的 OpenAI 兼容渠道并回读。
- `catalog` 用相同令牌观察可用模型的变化。
- `channel-remove` 删除渠道并检查管理列表和客户端目录。

## How to get to it (user POV)

- 管理员通过 `/api/channel/` 管理渠道。
- 客户端通过 `GET /v1/models` 列出可用模型。

## Driving it with verify

Preconditions:

- `doctor` 已通过，当前账号没有令牌，实例没有渠道。驱动通过[令牌创建入口](tokens.md)准备客户端。

- **读取基线。** 运行 `.agents/skills/verify-new-api/verify channels`，或在 `verify>` 输入 `channels`。首次 `GET /v1/models` 应返回空数组。
- **新增渠道。** 核对 `POST /api/channel/` 的 `mode=single`，渠道名为 `verify-channel`，类型为 1，分组为 `default`。在 `GET /api/channel/` 的唯一记录中确认模型为 `gpt-4o-mini`，地址为 `http://127.0.0.1`。
- **检查目录。** 持相同令牌再次请求 `GET /v1/models`，应只出现 `gpt-4o-mini`。
- **删除渠道。** 用列表返回的 ID 执行 `DELETE /api/channel/:id`。检查渠道列表和模型目录均恢复为空，再删除临时令牌。核对 `PASS channels`。

## Gotchas

- 该路径只发布模型目录，不需要可响应的供应商。转发和扣费由 [chat](chat.md) 验证。
- `/api/models` 提供控制台的候选模型。确认调用者可用性时要查看 `/v1/models`。
