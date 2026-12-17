# 025 任务提交拒绝分类

`patches/025-task-submit-rejection.patch` 保存母账号改动前已存在的任务提交错误处理及其测试。重放基线缺少这一变更。026 在判断受管任务是否已获明确拒绝时依赖该分类。

`relay/relay_task.go` 从上游错误体提取可识别的拒绝码，保留整数字面量，限制嵌套解包深度。`controller/relay.go` 在重选渠道失败时保留上一次已发请求的结果，避免把未决请求误判为本地选路失败。明确的参数、认证或余额拒绝与上游是否已受理未知的结果需要分别处理。

手动恢复须同步两个同名目录下的 `relay_task_error_test.go`，然后运行下列验证。

```bash
go test ./controller ./relay -run 'ExtractTaskUpstreamErrorCode|TaskChannelSelectionError|RelayTaskPreservesUpstreamErrorWhenRetryHasNoChannel' -count=1
```
