package model

import (
	"cmp"
	"slices"
)

// 个人明细只返回计费用量。原生日志正文、私有字段和原始响应都不出站。
type ParentUsage struct {
	Id               int    `json:"id"`
	CreatedAt        int64  `json:"created_at"`
	Type             int    `json:"type"`
	TokenName        string `json:"token_name"`
	ModelName        string `json:"model_name"`
	Content          string `json:"content"`
	OrderID          string `json:"request_id"`
	Quota            int64  `json:"quota"`
	UsageKind        string `json:"usage_kind"`
	QuotaPerUnit     string `json:"quota_per_unit"`
	PointsPerUnit    int    `json:"points_per_unit"`
	PromptTokens     *int   `json:"prompt_tokens,omitempty"`
	CompletionTokens *int   `json:"completion_tokens,omitempty"`
	UseTime          *int   `json:"use_time,omitempty"`
}

func GetParentUsageByToken(tokenID int, start, end int64, offset, limit int) ([]ParentUsage, error) {
	if tokenID <= 0 || limit <= 0 || offset < 0 || start < 0 || end < 0 || end > 0 && start > end {
		return nil, ErrParentRequest
	}
	tokens, err := parentReportTokens(0, tokenID)
	if err != nil {
		return nil, err
	}
	if len(tokens) != 1 {
		return nil, ErrParentAsset
	}
	scope, err := parentTaskScope(tokens, start, end)
	if err != nil {
		return nil, err
	}

	// 每笔已保存异步任务只从主库回执还原一次扣款和一次差额。任务日志可能丢失、重复或晚到。
	rows := []ParentUsage{}
	for _, task := range scope.tasks {
		row := ParentUsage{CreatedAt: task.CreatedAt, ModelName: task.Model, OrderID: task.OrderID,
			Quota: task.OriginalQuota, UsageKind: "charge", Type: LogTypeConsume, Content: "扣费"}
		if row.Quota > 0 && row.CreatedAt >= start && (end == 0 || row.CreatedAt <= end) {
			rows = append(rows, row)
		}
		delta := task.NetQuota - task.OriginalQuota
		if delta == 0 || task.FinishedAt < start || end != 0 && task.FinishedAt > end {
			continue
		}
		row.CreatedAt = task.FinishedAt
		if delta < 0 {
			row.Type, row.UsageKind, row.Content, row.Quota = LogTypeRefund, "refund", "退回积分", -delta
		} else {
			row.UsageKind, row.Content, row.Quota = "additional", "结算补扣", delta
		}
		rows = append(rows, row)
	}

	// 按原生请求时间倒序取足一页即可，避免一次加载整个 Key 的历史日志。
	query := scope.logs(start, end).Where("user_id = ? AND created_at >= ? AND quota <> 0", tokens[0].UserID, tokens[0].CreatedTime).
		Select("id, user_id, token_id, created_at, request_id, model_name, type, quota, prompt_tokens, completion_tokens, use_time").
		Order("created_at DESC, id DESC")
	next := 0
	for found := 0; found < offset+limit; {
		var logs []Log
		if err := query.Offset(next).Limit(parentReportBatch).Find(&logs).Error; err != nil {
			return nil, err
		}
		direct, err := scope.syncLogs(logs)
		if err != nil {
			return nil, err
		}
		for _, log := range direct {
			row := ParentUsage{Id: log.Id, CreatedAt: log.CreatedAt, OrderID: log.RequestId,
				ModelName: log.ModelName, Quota: int64(log.Quota), Type: log.Type}
			if log.Type == LogTypeRefund {
				row.UsageKind, row.Content = "refund", "退回积分"
			} else {
				row.UsageKind, row.Content = "charge", "扣费"
				row.PromptTokens, row.CompletionTokens, row.UseTime = &log.PromptTokens, &log.CompletionTokens, &log.UseTime
			}
			rows = append(rows, row)
			found++
		}
		if len(logs) < parentReportBatch {
			break
		}
		next += len(logs)
	}
	slices.SortFunc(rows, func(a, b ParentUsage) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(b.Id, a.Id), cmp.Compare(b.OrderID, a.OrderID), cmp.Compare(b.Type, a.Type), cmp.Compare(a.UsageKind, b.UsageKind))
	})
	startIndex := min(len(rows), offset)
	rows = rows[startIndex:min(startIndex+limit, len(rows))]
	for i := range rows {
		rows[i].Id, rows[i].TokenName = offset+i+1, tokens[0].Name
		rows[i].QuotaPerUnit, rows[i].PointsPerUnit = ParentRateVersion(), ParentPointsPerUnit
	}
	return rows, nil
}
