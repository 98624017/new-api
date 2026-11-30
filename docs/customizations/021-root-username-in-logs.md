# 021 日志显示超级管理员的当前用户名

默认和经典界面的管理员日志共用 `GET /api/log/`。列表通过 `user_id` 显示日志归属账号的当前用户名。管理审计详情通过 `other.admin_info.admin_id` 显示操作者的当前用户名。两个字段各自匹配仍存在的超级管理员账号。历史加额等管理日志可能归在被操作用户下，因此操作者与归属账号可能不同。

查询结果每页从主库批量读取用户名，可配合独立日志库使用。账号缺失或无法确认身份时，页面显示日志记录的用户名。返回的名称有变化时，`recorded_username` 和 `other.admin_info.recorded_admin_username` 提供写入时的值。按用户名筛选和用量统计使用日志库中写入时的用户名。

同步上游时，在 `020` 之后重放 `patches/021-root-username-in-logs.patch`。核对管理员接口的响应字段和历史日志归属，执行回归测试。

```bash
go test ./controller -run '^TestAdminLogsDisplayCurrentRootUsername$' -count=1
timeout 120s make verify-patches
```
