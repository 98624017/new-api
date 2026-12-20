# 二开总览

本仓库基于上游 `new-api` 维护，优先保持主线贴近上游。
所有本地二开必须同时具备以下三项：

- 文档：`docs/customizations/NNN-*.md`
- 补丁：`patches/NNN-*.patch`
- 测试：最小回归验证命令或自动化测试

## 维护原则

- 二开优先做成独立补丁，不直接把长期差异散落在工作区
- 二开代码改动必须先同步更新对应 patch，再合并
- 编号是永久 ID，`docs/customizations` 与 `patches` 必须一一对应
- patch 只承载代码差异，不承载完整业务背景
- 业务背景、规则、风险、测试方式统一记录在 `docs/customizations`
- 新增二开时，必须同步更新本文件
- 当前补丁链锁定上游提交 `7c28993f6bd9e92616f3f578212577f8b7c40b45`

## 当前二开清单

### 001-api-key-self-service

- 目标：允许通过 API Key (`Bearer sk-xxx`) 兑换兑换码，并免登录查询当前 key 创建的异步任务列表
- 影响范围：兑换接口、Token 认证与 token 级限流、充值使用记录、token 日志分页、任务列表接口、任务落库字段、新任务 token 维度查询
- 当前状态：由原 `001-token-redeem-via-apikey` 和 `005-task-list-via-apikey` 合并，已生成 `patches/001-api-key-self-service.patch`

### 002-task-refund-restore-token-quota

- 目标：异步视频任务失败退款时，按环境变量开关恢复 token/key 额度
- 影响范围：异步任务计费、任务轮询、token quota 调整
- 当前状态：已实现，并已生成 `patches/002-task-refund-restore-token-quota.patch`

### 003-mask-billing-amounts-in-errors

- 目标：面向下游客户端的错误响应中保留额度错误语义，但脱敏具体金额 / 额度数值
- 影响范围：OpenAI / Claude 风格错误响应、异步任务错误响应、客户端错误脱敏
- 当前状态：已实现，并已生成 `patches/003-mask-billing-amounts-in-errors.patch`

### 004-sora-reference-video-double-price

- 目标：Sora 兼容 `/v1/videos` 请求中，环境变量白名单模型携带参考视频时按“生成时长 + 参考视频总时长”计价
- 影响范围：异步视频任务请求解析、参考视频时长检测、Sora 任务计费估算、任务 `OtherRatios`
- 当前状态：由 023 取代。`patches/004-sora-reference-video-double-price.patch` 保留为历史重放步骤。

### 005-project-maintenance-workflow

- 目标：保留本地上游同步、补丁校验、构建说明、Paseo worktree 准备和 multipart 回归修复等项目维护差异
- 影响范围：CI workflow、README、AGENTS、makefile、Paseo 配置、同步脚本、补丁校验脚本、relay multipart 工具函数
- 当前状态：已实现，并已生成 `patches/005-project-maintenance-workflow.patch`

### 006-frontend-lock

- 目标：通过 `FRONTEND_LOCK_PASSWORD` 为前端页面增加弱隐藏锁屏，输入密码后进入原页面
- 影响范围：Go 启动时 HTML 注入、React 根渲染、锁屏公告展示
- 当前状态：已实现，并已生成 `patches/006-frontend-lock.patch`

### 007-seedance-reference-video-double-price

- 目标：通过 Sora/OpenAI 视频任务路径接入的 Seedance 模型，环境变量白名单模型携带参考视频时按双倍计费
- 影响范围：Sora 视频任务计费估算、Seedance 顶层参考视频字段检测、任务 `OtherRatios`
- 当前状态：由 023 取代。`patches/007-seedance-reference-video-double-price.patch` 保留为历史重放步骤。

### 008-seedance-asset-library-videos

- 目标：复用 `/v1/videos` 异步任务链路，通过 `seedance-asset` 模型提交 Seedance 真人形象资产库任务并查询 `AssetId`
- 影响范围：Sora/OpenAI 视频任务校验、资产任务计费倍率、公开任务 ID 响应重写、任务请求结构
- 当前状态：已实现，并已生成 `patches/008-seedance-asset-library-videos.patch`

### 009-sora-unknown-status-polling

- 目标：兼容上游 NewAPI/OpenAI Videos 返回 `status: "unknown"` 或临时缺失状态，避免本地 Sora 轮询把仍在执行的任务提前标记失败；当未知状态已经携带明确结果 URL 时视为成功并同步对外查询/content 下载路径
- 影响范围：Sora/OpenAI 视频任务状态解析、后台轮询失败判断、视频内容代理
- 当前状态：已实现，并已生成 `patches/009-sora-unknown-status-polling.patch`

### 010-default-task-log-details

- 目标：在 Default 任务日志中提供统一详情弹窗，展示并复制后端已返回的完整上游响应和任务元数据
- 影响范围：Default 任务日志类型、响应格式化、桌面/移动详情入口、详情弹窗、前端 i18n
- 当前状态：已实现，并已生成 `patches/010-default-task-log-details.patch`

### 011-classic-channel-status-and-banner

- 目标：修复 Classic 渠道启用/禁用的接口合同和筛选结果分页回退，并停止挂载旧版前端维护横幅
- 影响范围：Classic 渠道状态 API、渠道列表刷新与分页、全局布局、补丁重放测试
- 当前状态：已实现，并已生成 `patches/011-classic-channel-status-and-banner.patch`

### 012-2fa-twenty-backup-codes

- 目标：每次两步验证初始化或主动重新生成时创建 20 个彼此独立的一次性备用码
- 影响范围：备用码生成合同、Default/Classic 备用码列表布局、补丁重放测试
- 当前状态：已实现，并已生成 `patches/012-2fa-twenty-backup-codes.patch`

### 013-hide-credit-system-prompts

- 目标：阻止 API key 自助积分日志和客户 dashboard 展示包含渠道 system prompt 的参数覆盖审计字段 `other.po`
- 影响范围：普通用户日志序列化、task-dashboard 积分详情解析、后端与前端回归测试
- 当前状态：已实现，并已生成 `patches/013-hide-credit-system-prompts.patch`

### 014-distinguish-local-token-quota-error

- 目标：通过环境变量开关将本地 API Key token 额度不足提示与上游渠道余额不足提示区分开
- 影响范围：本地 token 预扣错误文案和相关回归测试；上游错误保持不变
- 当前状态：已实现，并已生成 `patches/014-distinguish-local-token-quota-error.patch`

### 015-param-override-audit-preview

- 目标：将新日志中的参数覆盖审计限制为每值前 200 个 Unicode 字符、整个 `po` JSON 最多 1024 字节的预览
- 影响范围：参数覆盖审计源头格式化、收集预算和回归测试；实际完整覆盖、渠道配置及历史日志不变
- 对应补丁：`patches/015-param-override-audit-preview.patch`

### 016-relay-response-header-timeout

- 回移上游 #6949。直连、HTTP(S) 和 SOCKS5/SOCKS5H 代理的 relay 请求默认最多等 1800 秒响应头，Ali 异步生图轮询也使用渠道对应的客户端。
- 对应补丁：`patches/016-relay-response-header-timeout.patch`

### 017-openai-image-aspect-ratio

- OpenAI 渠道关闭请求体透传时，仍会把图片生成请求显式提供的 `aspect_ratio` 发给上游。
- 对应补丁：`patches/017-openai-image-aspect-ratio.patch`

### 018-production-analysis-skill

- 从 R2 数据库备份排查生产事件，按快照实际保留的字段、令牌认证入口和兑换流水核对结论。
- 对应补丁：`patches/018-production-analysis-skill.patch`

### 019-docker-build-speedup

- 优化 `Dockerfile`、`.dockerignore` 与手动 GHCR 构建 workflow：使用 GHCR Registry Cache（`zstd`）替代低效 GHA Cache、跳过 Buildx 销毁清理、并行执行回归校验与镜像构建、采用 `$BUILDPLATFORM` 合并双前端依赖并单 Runner 交叉编译多架构、支持按需选择目标架构，并关闭非必需的 SBOM/Provenance/Cosign 步骤。
- 对应补丁：`patches/019-docker-build-speedup.patch`

### 020-user-quota-addition-logs

- 管理员手动增加额度后，被加额的用户可在「使用日志」的「全部」或「管理」里查看时间和金额。支持已记录收款人 ID 的历史审计。
- 对应补丁：`patches/020-user-quota-addition-logs.patch`

### 021-root-username-in-logs

- 管理员查询日志时，按账号 ID 显示超级管理员的当前用户名，响应附带日志中记录的原用户名。
- 对应补丁：`patches/021-root-username-in-logs.patch`

### 022-classic-dashboard-vrender

- 修复双前端共用依赖安装时 Classic 数据看板的画布初始化错误。
- 对应补丁：`patches/022-classic-dashboard-vrender.patch`

### 023-video-reference-seconds

- 在模型定价中为指定模型选择按参考时长折算，或按有无参考视频切换生成单价。双单价模式不探测参考时长，空数组按无参考价计费。替代 004 和 007 的环境变量双倍策略。
- 定价和模式支持同一事务保存，旧来源缺少模式时保留本地双档报价。覆盖异步任务、账单明细和退款快照。见 [使用与迁移](023-video-reference-seconds.md)。

### 024-channel-key-read-proof

- root 管理员在 Default 和 Classic 中查看渠道密钥时，每次均针对选中的渠道完成二次验证。各副本通过主数据库共享一次性凭证状态。
- 对应补丁及升级说明见 [逐渠道取钥验证](024-channel-key-read-proof.md)。

### 025-task-submit-rejection

- [保留任务提交错误分类](025-task-submit-rejection.md)，避免重选渠道失败掩盖首次提交结果。

### 026-unified-parent-account

- 统一母账号与独立计费用户，支持批量开 Key、追加、发码、归档、限时解锁取密、未用 Key 整额回收、原 Token 重置与超管代办。受管消费沿用原生计费与重试。
- [接线、升级和验证](026-unified-parent-account.md)覆盖主库、Worker、网关及个人看板。

### 027-verify-new-api

- [网关 HTTP 验证技能](027-verify-new-api.md)用独立的 SQLite 实例验证会话、令牌、模型目录和聊天消费，保留脱敏证据。

### 028-async-task-settlement

- [异步任务终态结算](028-async-task-settlement.md)将普通任务终态、资金来源和对应 Key 的变动同事务提交，隔离不同渠道复用的上游任务号，保留受管任务已知结果的恢复能力。

### 029-classic-redemption-copy

- Classic 兑换码管理页[批量复制所选兑换码](029-classic-redemption-copy.md)时，每行输出 `ID+金额+兑换码`。

## 上游同步标准流程

1. 拉取并合并上游 `new-api`
2. 按编号顺序重放 `patches/*.patch`
3. 执行二开最小回归测试
4. 从干净依赖安装构建 default/classic 两套前端，再执行 `go build ./...`
5. 通过后再推送同步分支或创建 PR

## 二开新增流程

1. 在 `docs/customizations` 新增对应文档
2. 完成代码实现
3. 生成对应 patch
4. 补充最小回归测试
5. 更新本文件的二开清单

## 验证范围

本地开发和审查按[验证基线规则](../../AGENTS.md#verification-baselines)运行定向检查。增量重放复用最早受影响补丁之前的已验证项目树，见[基线选择示例](../../patches/README.md#选择验证基线)。合并前须通过以下完整验证。

```bash
make verify-patches
```

`make verify-patches` 会在临时 worktree 中按顺序重放所有编号补丁，检查 patch
所属文件与当前集成树一致，然后执行前端干净安装、共享锁屏测试、双前端构建、
Go 全量编译和定向回归。每个编译或测试子命令最多运行 120 秒。

默认 patch 校验基准是当前项目锁定的原版 new-api：
`7c28993f6bd9e92616f3f578212577f8b7c40b45`。验证其他上游基准时显式设置
`PATCH_BASE_REF`，并在确认行为兼容后重建全部补丁。
