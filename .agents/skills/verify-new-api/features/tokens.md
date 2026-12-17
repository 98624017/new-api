# 令牌创建、用量与撤销

用户创建有额度上限的 API 令牌，查看它的可用额度，撤销后原密钥无法继续访问网关。

## Sub-features

- `token-create` 创建、搜索并回读令牌。
- `token-key` 确认常规查询只返回掩码，显式取钥后可以查用量。
- `token-revoke` 删除并验证旧凭据失效。

## How to get to it (user POV)

- 用登录会话访问 `/api/token/` 列表和创建入口，通过 `/api/token/search` 查找令牌，再打开详情和取钥入口。
- 以令牌持有者身份访问 `GET /api/usage/token/` 或 `GET /v1/models`。

## Driving it with verify

Preconditions:

- `doctor` 已通过，当前账号的令牌列表为空。

- **创建。** 运行 `.agents/skills/verify-new-api/verify tokens`，或在 `verify>` 输入 `tokens`。核对 `POST /api/token/` 提交了 `verify-token`、`remain_quota=500000`、`unlimited_quota=false` 和 `expired_time=-1`。
- **定位并取钥。** `GET /api/token/search?keyword=verify-token` 应只匹配一条。按返回的 ID 请求 `GET /api/token/:id` 和 `POST /api/token/:id/key`。详情设置应与提交值一致，搜索和详情都只显示掩码。证据中应有 `masked=true`。
- **独立查余额。** `GET /api/usage/token/` 使用完整令牌，返回同名账户用量，已授和可用额度均为 500000，已用额度为 0。
- **撤销。** `DELETE /api/token/:id` 后，`GET /api/token/` 返回零条记录，原令牌访问 `GET /v1/models` 返回 HTTP 401。核对 `PASS tokens`。

## Gotchas

- 创建接口不返回新 ID。搜索时核对匹配条数，不能假定 ID 为 1。
- 用量接口返回 `code=true`，永不过期显示为 `expires_at=0`。密钥仅用于内存中的请求，证据不会包含它。
