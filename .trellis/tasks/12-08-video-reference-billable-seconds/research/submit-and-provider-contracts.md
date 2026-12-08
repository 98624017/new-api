# 提交计费与渠道协议

## New API

- `relay/relay_task.go:169` 先保留公开模型名，再映射渠道模型。价格查询使用公开名。适配器在价格加载后估算倍率，指定的 `TaskPricePatches` 模型会跳过倍率应用。启用新规则时需校验该配置组合。
- `relay/channel/task/sora/adaptor.go:159` 优先使用 `seconds`，再使用 `duration`，最后默认 4 秒。JSON 转发时只替换模型名。Worker 两条目标路由都优先使用 `duration`，LJVideo 省略时给 5 秒，马先生省略时交给渠道。应在指定模型上统一生成时长后再预扣、转发，覆盖两个字段同时存在和缺省的用例。
- `controller/relay.go:574` 在提交成功后按返回额度结算、写消费日志和任务计费快照。`service/task_polling.go:633` 对按次定价的成功任务跳过差额结算。重试会再次进入计费估算。
- 兼容边界见 `docs/customizations/004-sora-reference-video-double-price.md` 与 `007-seedance-reference-video-double-price.md`。这两个定制服务既有模型。显式启用新设置时应保证同一段素材只进入一次计费。
- `pkg/billingexpr/expr.md` 定义 v1 表达式的计价单位为每百万 token。`relay/helper/price.go:78` 在同步计价中分派到表达式，异步视频调用的 `ModelPriceHelperPerCall` 则从公开模型的配置读取价格。现有的设置界面就算保存表达式，也不能直接实现异步视频的参考秒数计费。
- `web/default/src/features/system-settings/models/model-pricing-sheet.tsx` 与 `web/classic/src/pages/Setting/Ratio/components/ModelPricingEditor.jsx` 都已有按模型编辑价格的入口。按次价格页当前使用每次请求的单位，视频设置需要明确显示每秒。

## AIwork_Personal 的客户端合同

- `src/main/services/xinbao-api.ts:2497` 给统一视频请求填入顶层 `reference_videos: string[]`，图、音频分别用另两个数组；同一请求显式带 `duration`。实际公开 HappyWan 模型见 `src/shared/unified-video.ts:238` 的 720p 和 1080p 映射。
- `src/main/services/xinbao-api.ts:2604` 的 Seedance 多模态客户端构造 `{type:"video_url",role:"reference_video",video_url:{url}}`，与 Worker 的 `tests/ljvideo-native-videos.test.js:116` 中 HS 和 HS25 两套请求样例吻合。计量可以识别实际请求，不依赖公开名是否带 HS 字样。

## Worker 和供应商

- `/root/projects/sora2aabao/src/index.js` 的 `normalizeLjvideoRequest` 会把视频发成 `{type:"video",role:"reference_video",url}`。同文件的 `normalizeMaxianshengRequest` 发送 `referenceVideos`。上轮马先生实测用 `media:[{type:"reference_video",url}]` 成功，需为 `lj-happywan-deal` 单独匹配。
- 两条 720p 渠道映射名分别为 `tyw3-model-388373234946412546-720p` 与 `tyw3-lj-happywan-deal-720p`。公开 ID 和对客售价由部署配置指定。
- 前次实测的 LJVideo 任务 `388649938384310272` 最终扣 0.94 积分。马先生标记片实测先预扣 33 秒，完成后按 5 秒结，净扣 77,000 quota。标记对照图在 `/root/projects/sora2aabao/test-output/maxiansheng-happywan-marker-comparison.jpg`。
- 本轮规划使用上轮实测记录及本地源码。整数秒样例不足以判定供应商对小数秒的舍入合同。
