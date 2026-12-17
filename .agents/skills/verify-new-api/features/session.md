# 初始化与管理员会话

首次使用者完成安装并登录控制台，退出后失去个人资料访问权限，再次登录可取回原账号。

## Sub-features

- `setup` 在空库中创建首个管理员。
- `login` 登录并读取个人资料。
- `logout` 退出后验证访问受限，再次登录确认身份不变。

## How to get to it (user POV)

- 首次安装时，通过 `GET /api/setup` 查看进度，通过 `POST /api/setup` 创建管理员。
- 已安装时，通过 `POST /api/user/login` 登录，打开 `GET /api/user/self`，通过 `GET /api/user/logout` 退出。

## Driving it with verify

Preconditions:

- 使用全新实例。首次设置与第一次登录由启动器完成，证据中的功能名为 `launch` 和 `doctor`。

- **启动并检查。** 运行 `.agents/skills/verify-new-api/verify session`，或从新开的 `verify>` 输入 `session`。核对初始 `status=false`、`root_init=false`、`database_type=sqlite`。设置后 `status=true`，个人资料中 `username=verifyroot`、`role=100`。
- **退出。** 检查 `session` 下的 `GET /api/user/logout` 成功。使用响应更新后的 Cookie 再读 `GET /api/user/self`，应返回 HTTP 401 和 `success=false`。
- **重新登录。** 跟踪第二次 `POST /api/user/login` 和随后的 `GET /api/user/self`。两次登录和资料中的用户 ID 一致，账号启用，最终出现 `PASS session`。

## Gotchas

- 初始化完成后以 `status` 为准，`root_init` 和 `database_type` 可能恢复为零值。
- 会话请求还需要匹配的 `New-Api-User`。退出后应携带服务端更新的 Cookie 检查权限。手工丢弃 Cookie 会掩盖退出失败。
