package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo) {
	tokenName := c.GetString("token_name")
	logContent := fmt.Sprintf("操作 %s", info.Action)
	// 支持任务仅按次计费
	if common.StringsContains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = fmt.Sprintf("%s，按次计费", logContent)
	} else {
		if otherRatios := info.PriceData.OtherRatios(); len(otherRatios) > 0 {
			var contents []string
			for key, ra := range otherRatios {
				if 1.0 != ra {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ra))
				}
			}
			if len(contents) > 0 {
				logContent = fmt.Sprintf("%s, 计算参数：%s", logContent, strings.Join(contents, ", "))
			}
		}
	}
	other := make(map[string]interface{})
	other["is_task"] = true
	if info.ManagedToken {
		other["admin_info"] = map[string]interface{}{"http_request_id": info.RequestId}
	}
	if info.TaskRelayInfo != nil && info.VideoSeconds != nil {
		other["video_seconds"] = info.VideoSeconds
		video := info.VideoSeconds
		if video.HasReference != nil {
			tier := "无参考视频"
			if *video.HasReference {
				tier = "有参考视频"
			}
			logContent += fmt.Sprintf("，%s，生成 %d 秒 × $%g/秒", tier, video.Generation, info.PriceData.ModelPrice)
		} else {
			logContent += fmt.Sprintf("，生成 %d 秒 + 参考 %d 秒 × %g = 计费 %g 秒", video.Generation, video.Reference, video.Ratio(), video.Total())
		}
	}
	other["request_path"] = c.Request.URL.Path
	other["model_price"] = info.PriceData.ModelPrice
	if info.PriceData.ModelRatio > 0 {
		other["model_ratio"] = info.PriceData.ModelRatio
	}
	other["group_ratio"] = info.PriceData.GroupRatioInfo.GroupRatio
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other["user_group_ratio"] = info.PriceData.GroupRatioInfo.GroupSpecialRatio
	}
	if info.IsModelMapped {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = info.UpstreamModelName
	}
	attachQuotaSaturation(c, info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ManagedOrderID: info.ManagedOrderID(),
		ChannelId:      info.ChannelId,
		ModelName:      info.OriginModelName,
		TokenName:      tokenName,
		Quota:          info.PriceData.Quota,
		Content:        logContent,
		TokenId:        info.TokenId,
		Group:          info.UsingGroup,
		Other:          other,
	})
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, info.PriceData.Quota)
	model.UpdateChannelUsedQuota(info.ChannelId, info.PriceData.Quota)
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task) map[string]interface{} {
	other := make(map[string]interface{})
	if bc := task.PrivateData.BillingContext; bc != nil {
		if bc.VideoSeconds != nil {
			other["video_seconds"] = bc.VideoSeconds
		}
		other["model_price"] = bc.ModelPrice
		if bc.ModelRatio > 0 {
			other["model_ratio"] = bc.ModelRatio
		}
		other["group_ratio"] = bc.GroupRatio
		if priceData := taskBillingContextPriceData(bc); priceData != nil {
			for k, v := range priceData.OtherRatios() {
				other[k] = v
			}
		}
	}
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = props.UpstreamModelName
	}
	return other
}

func taskBillingContextPriceData(bc *model.TaskBillingContext) *types.PriceData {
	if bc == nil || len(bc.OtherRatios) == 0 {
		return nil
	}
	priceData := &types.PriceData{}
	if !priceData.ReplaceOtherRatios(bc.OtherRatios) {
		return nil
	}
	return priceData
}

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

// RefundTaskQuota 统一的任务失败退款逻辑。
// 当异步任务失败时，将预扣的 quota 退还给用户（支持钱包和订阅）。
// 若启用 TASK_REFUND_RESTORE_TOKEN_QUOTA，则同时恢复令牌额度。
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) {
	if _, err := refundNativeTask(ctx, task, task.Status, reason); err != nil {
		logger.LogError(ctx, fmt.Sprintf("task %s refund failed: %v", task.TaskID, err))
	}
}

func refundNativeTask(ctx context.Context, task *model.Task, from model.TaskStatus, reason string) (bool, error) {
	quota := task.Quota
	if quota == 0 {
		if task.Status == from {
			return false, nil
		}
		return task.UpdateWithStatus(from)
	}
	restore := common.TaskRefundRestoreTokenQuota
	won, err := task.CommitSettlement(from, 0, restore)
	if err != nil || !won {
		return false, err
	}
	other := taskBillingOther(task)
	other["task_id"] = task.TaskID
	other["reason"] = reason
	other["restore_token_quota"] = restore
	other["token_quota_restored"] = task.PrivateData.Settlement.TokenAdjusted
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		ManagedOrderID: managedTaskOrderID(task),
		UserId:         task.UserId,
		LogType:        model.LogTypeRefund,
		Content:        "",
		ChannelId:      task.ChannelId,
		ModelName:      taskModelName(task),
		Quota:          quota,
		TokenId:        task.PrivateData.TokenId,
		Group:          task.Group,
		Other:          other,
	})
	return true, nil
}

func managedTaskOrderID(task *model.Task) string {
	if task.PrivateData.ManagedToken {
		return task.TaskID
	}
	return ""
}

// RecalculateTaskQuota 通用的异步差额结算。
// actualQuota 是任务完成后的实际应扣额度，与预扣额度 (task.Quota) 做差额结算。
// reason 用于日志记录（例如 "token重算" 或 "adaptor调整"）。
// clamps 可选：若计算 actualQuota 时发生额度饱和，将其记入日志 admin_info（仅管理员可见）。
func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason string, clamps ...*common.QuotaClamp) {
	if actualQuota <= 0 {
		return
	}
	if _, err := settleNativeTask(ctx, task, task.Status, actualQuota, reason, clamps...); err != nil {
		logger.LogError(ctx, fmt.Sprintf("task %s adjustment failed: %v", task.TaskID, err))
	}
}

func settleNativeTask(ctx context.Context, task *model.Task, from model.TaskStatus, actualQuota int, reason string, clamps ...*common.QuotaClamp) (bool, error) {
	preConsumedQuota := task.Quota
	quotaDelta := actualQuota - preConsumedQuota
	if quotaDelta == 0 {
		if from == task.Status {
			return false, nil
		}
		// 视频已在提交时足额扣款，回执与成功状态只需同一次条件更新。
		next := *task
		if next.Status == model.TaskStatusSuccess && preConsumedQuota > 0 && next.PrivateData.Settlement == nil {
			next.PrivateData.Settlement = &model.TaskSettlement{OriginalQuota: preConsumedQuota, FinalQuota: actualQuota}
		}
		won, err := next.UpdateWithStatus(from)
		if won {
			*task = next
		}
		return won, err
	}
	won, err := task.CommitSettlement(from, actualQuota, true)
	if err != nil || !won {
		return false, err
	}
	var logType int
	var logQuota int
	if quotaDelta > 0 {
		logType = model.LogTypeConsume
		logQuota = quotaDelta
		model.UpdateUserUsedQuotaAndRequestCount(task.UserId, quotaDelta)
		model.UpdateChannelUsedQuota(task.ChannelId, quotaDelta)
	} else {
		logType = model.LogTypeRefund
		logQuota = -quotaDelta
	}
	other := taskBillingOther(task)
	other["task_id"] = task.TaskID
	other["pre_consumed_quota"] = preConsumedQuota
	other["actual_quota"] = actualQuota
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		ManagedOrderID: managedTaskOrderID(task),
		UserId:         task.UserId,
		LogType:        logType,
		Content:        reason,
		ChannelId:      task.ChannelId,
		ModelName:      taskModelName(task),
		Quota:          logQuota,
		TokenId:        task.PrivateData.TokenId,
		Group:          task.Group,
		Other:          other,
		NodeName:       task.PrivateData.NodeName,
	})
	return true, nil
}

// RecalculateTaskQuotaByTokens 根据实际 token 消耗重新计费（异步差额结算）。
// 当任务成功且返回了 totalTokens 时，根据模型倍率和分组倍率重新计算实际扣费额度，
// 与预扣费的差额进行补扣或退还。支持钱包和订阅计费来源。
func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, totalTokens int) {
	actualQuota, reason, clamp := taskQuotaByTokens(task, totalTokens)
	if actualQuota > 0 || clamp != nil {
		RecalculateTaskQuota(ctx, task, actualQuota, reason, clamp)
	}
}

func taskQuotaByTokens(task *model.Task, totalTokens int) (int, string, *common.QuotaClamp) {
	if totalTokens <= 0 {
		return 0, "", nil
	}

	modelName := taskModelName(task)

	// 获取模型价格和倍率
	modelRatio, hasRatioSetting, _ := ratio_setting.GetModelRatio(modelName)
	// 只有配置了倍率(非固定价格)时才按 token 重新计费
	if !hasRatioSetting || modelRatio <= 0 {
		return 0, "", nil
	}

	// 获取用户和组的倍率信息
	group := task.Group
	if group == "" {
		user, err := model.GetUserById(task.UserId, false)
		if err == nil {
			group = user.Group
		}
	}
	if group == "" {
		return 0, "", nil
	}

	groupRatio := ratio_setting.GetGroupRatio(group)
	userGroupRatio, hasUserGroupRatio := ratio_setting.GetGroupGroupRatio(group, group)

	var finalGroupRatio float64
	if hasUserGroupRatio {
		finalGroupRatio = userGroupRatio
	} else {
		finalGroupRatio = groupRatio
	}

	// 计算 OtherRatios 乘积（视频折扣、时长等）
	otherMultiplier := 1.0
	if priceData := taskBillingContextPriceData(task.PrivateData.BillingContext); priceData != nil {
		otherMultiplier = priceData.OtherRatioMultiplier()
	}

	// 计算实际应扣费额度: totalTokens * modelRatio * groupRatio * otherMultiplier（饱和转换，防止溢出成负数）
	actualQuota, clamp := common.QuotaFromFloatChecked(float64(totalTokens) * modelRatio * finalGroupRatio * otherMultiplier)

	reason := fmt.Sprintf("token重算：tokens=%d, modelRatio=%.2f, groupRatio=%.2f, otherMultiplier=%.4f", totalTokens, modelRatio, finalGroupRatio, otherMultiplier)
	return actualQuota, reason, clamp
}
