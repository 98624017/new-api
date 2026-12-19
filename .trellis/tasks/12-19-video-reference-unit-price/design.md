# 视频双单价设计草案

## 现有边界

`router/video-router.go` 将 `POST /v1/videos` 交给 `controller.RelayTask`。`relay/relay_task.go` 先调用 `ModelPriceHelperPerCall`，再由适配器解析时长和估算倍率。`relay/helper/price.go` 的表达式分支位于另一入口 `ModelPriceHelper`。`pkg/billingexpr/run.go` 可以用 `param()` 读取请求，但异步任务不会执行该表达式。引入表达式还需要处理计量单位、时长默认值、多协议字段和任务结算，超出了两档价格的需求。

## 模型设置

沿用「视频按秒」入口，增加两种互斥规则。推荐通过明确的计费模式区分，避免历史价格字段残留时自动启用新规则。

| 规则 | 建议的 billing_mode 值 | ModelPrice | 额外配置 |
| --- | --- | --- | --- |
| 按参考时长折算 | `video_seconds` | 每秒单价 | 现有 `billing_setting.video_reference_ratio`，默认 1 |
| 按有无参考视频选价 | `video_reference_price` | 无参考时的每秒单价 | 新增 `billing_setting.video_reference_price`，有参考时的每秒单价 |

两个模式都按公开模型 ID 精确匹配。双单价模式不读取参考系数。两档价格均要求有限、非负且显式配置，0 是有效价格。管理员保存时先写报价再启用新模式，切换后再清理不再使用的字段。报价不完整时阻止提交，不能回落到其他模型的价格。沿用 options 存储，不新增数据库列。

## 请求与结算

1. 沿用 023 的 Sora/OpenAI 兼容 JSON 创建范围。拒绝不兼容适配器、按次强制覆盖、资产操作和 remix。生成时长由 `generationSeconds` 解析，缺省 4 秒，范围 1 至 3600 秒，双字段必须相同。
2. 在 `relay/channel/task/sora/video_billing.go` 复用 `referenceVideos`，解析顶层 `reference_videos` 或规范化后的 `content[].type = video_url`。两种格式不能混传。先校验所有条目的结构、链接格式和数量，校验失败返回 HTTP 400。校验通过后按 `len(references) > 0` 选择有参考价。空数组、仅图片、音频或文本均按无参考价计费。计费时不访问链接，不验证远端文件是否可播放。
3. 双单价请求先判定档位，再让 `ModelPriceHelperPerCall` 用命中单价计算免费状态和基础额度。区分首次选价与已有报价重试，避免提前填充 `VideoSeconds` 导致首次误用空报价。保持原模式先校验价格再探测时长的顺序，其他任务及 MJ 调用方不变。
4. 双单价模式仅将生成秒数写入 `seconds` 倍率，使用命中单价直接计费，允许无参考免费、有参考收费及反向配置。沿用分组倍率、额度安全换算和已有预扣机制。生成时长和素材按校验结果转发，不按参考数量叠加。
5. 复用任务计费快照，保存规则、命中档位、生成秒数和实际单价。重试复用档位与单价，切组只更新分组倍率并按需补扣。继续使用固定价格任务的结算和实扣退款路径。历史快照缺少新字段时沿用原展示逻辑。

## 展示与兼容

Default 和 Classic 的定价编辑器、批量编辑、价目表、消费和退款明细同步调整。双单价展示所选档位和实际公式，不显示假定的参考时长或探测结果。日志不保存参考 URL。上游同步仅在同一来源有完整双档报价时允许导入新规则，缺档时保留本地设置。升级不改变已配置模型，回退时先恢复原模式。
