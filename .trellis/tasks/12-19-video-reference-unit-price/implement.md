# 实现与验证计划

已基于 `8f9e4a22` 实现并更新 023 补丁。增量重放 023 至 028 与集成树的改动文件一致。完整 `make verify-patches` 在隔离的临时目录中通过，退出码 0，覆盖 28 个补丁、57 个前端用例、双主题构建、Go 编译和后端定向回归。宿主机已有的 `/tmp/.git` 会干扰 Go 读取工作树状态，验证时使用独立的 `/tmp` 并保留版本信息检查。未连接真实上游。

1. 在 `setting/billing_setting` 增加模式和有参考单价映射，复用配置校验与缓存失效。核对 `setting/ratio_setting/model_ratio.go` 的精确匹配及 `model/pricing.go` 的报价输出。覆盖未启用、同名映射、零价、负价、缺价和按次覆盖。
2. 在 Sora 适配器复用素材解析，分离无需网络的格式校验。分别断言空数组走无参考价、至少一条有效视频走有参考价、空链接被拒绝。覆盖两种请求结构、仅图片或音频、多段、重复素材和时长边界。用测试服务统计访问次数，断言双单价不探测素材，旧模式仍逐段取整。
3. 在 `relay/relay_task.go` 与 `relay/helper/price.go` 接入选价。扩展现有任务快照及日志。在 `controller/video_seconds_billing_test.go` 等测试中核对钱包、令牌、订阅、免费分支、跨组重试、失败退款、成功不重复扣款和历史任务。
4. 联动 `controller/ratio_sync.go`、`web/shared` 和双主题的编辑器、公开价目表及日志。验证切换规则、保存回显、同价不同规则、上游缺档、批量修改及旧数据展示。补齐翻译。
5. 基于现有 023 定制维护文档和补丁，核对后续补丁上下文并按顺序重放，确认目标文件与集成树一致。

## 定向检查

- `go test ./controller ./relay/channel/task/sora ./relay/common ./relay/helper ./service ./model -run 'ReferenceVideo|VideoPricing|VideoSeconds|SyncReportsVideo|TaskSettlement|TaskDuration' -count=1`，新增用例使用可被相应回归组匹配的测试名。
- `bun test web/shared/model-pricing-sync.test.ts web/default/src/features/system-settings/models/model-pricing-core.test.ts web/default/src/features/pricing/lib/video-billing.test.ts`，另验证 Classic 编辑与日志。检查 Default 类型及改动文件 lint，顺序构建两个主题。
- 合并、推送、发布或用户要求完整验证时运行 `make verify-patches`。对比老模式相同请求的账单，验证只有主动切换的模型改变收费。
