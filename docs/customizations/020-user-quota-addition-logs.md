# 020 用户手动加额日志

管理员手动增加额度后，收款用户可以在「使用日志」的「全部」或「管理」中查看加额时间和金额。历史记录也支持查询，条件是审计已关联收款用户。

`GET /api/log/self` 使用登录用户 ID 匹配 `user.quota_add` 管理审计的 `other.op.params.target_user_id`。查询使用日志写入时的紧凑 JSON 格式，响应前再次验证操作和收款人，只返回用户自己的 ID、记录时间、请求 ID 和加额金额。更早归在收款用户名下的结构化加额记录也使用这套展示。管理员接口提供操作人和审计详情。超级管理员用户名的展示规则见 [021 文档](021-root-username-in-logs.md)。

同步上游时重放 `patches/020-user-quota-addition-logs.patch`。若上游调整加额审计的 JSON 格式，同步核对个人日志查询和下列回归测试。

```bash
go test ./controller -run '^TestManageUserQuotaAdditionInPersonalLogs$' -count=1
timeout 120s make verify-patches
```
