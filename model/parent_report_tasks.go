package model

import (
	"cmp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type ParentTaskView struct {
	ID            int64  `json:"id"`
	ParentID      int    `json:"parent_id"`
	TokenID       int    `json:"token_id"`
	OrderID       string `json:"order_id"`
	Model         string `json:"model"`
	Status        string `json:"status"`
	ChargedQuota  int64  `json:"charged_quota,string"`
	RefundedQuota int64  `json:"refunded_quota,string"`
	NetQuota      int64  `json:"net_quota,string"`
	Async         bool   `json:"async"`
	Result        string `json:"result,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

func (f ParentListFilter) matchTask(row ParentTaskView) bool {
	if row.CreatedAt < f.From || f.To > 0 && row.CreatedAt > f.To ||
		f.Batch != "" && f.Batch != row.OrderID || f.Model != "" && f.Model != row.Model {
		return false
	}
	if f.Status == "in_flight" {
		if row.Status != "queued" && row.Status != "pending" && row.Status != "unknown" {
			return false
		}
	} else if f.Status != "" && row.Status != f.Status {
		return false
	}
	q := strings.ToLower(strings.TrimSpace(f.Q))
	return q == "" || strings.Contains(strings.ToLower(row.OrderID), q) || strings.Contains(strings.ToLower(row.Model), q)
}

func (f ParentListFilter) tasks() (*ParentList, error) {
	if _, err := f.base(&Token{}, true); err != nil {
		return nil, err
	}
	rows := []ParentTaskView{}
	result := &ParentList{Items: rows}
	if f.Source == "platform" {
		return result, nil
	}
	tokens, err := parentReportTokens(f.ParentID, f.TokenID)
	if err != nil {
		return nil, err
	}
	end := f.Page * f.Limit
	// 日志库与主库分别读取，按 Key 分组完成每个请求的扣退合并。
	// 每批只保留截至当前页的最新记录，避免同时在内存中排序全部历史。
	const keyBatch = 24
	keepPage := func() {
		slices.SortFunc(rows, func(a, b ParentTaskView) int {
			return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(b.OrderID, a.OrderID), cmp.Compare(b.TokenID, a.TokenID))
		})
		if len(rows) > end {
			clear(rows[end:])
			rows = rows[:end]
		}
	}
	add := func(row ParentTaskView) {
		if f.matchTask(row) {
			rows = append(rows, row)
			result.Total++
			if len(rows) >= end+parentReportBatch {
				keepPage()
			}
		}
	}
	for batch := range slices.Chunk(tokens, keyBatch) {
		scope, err := parentTaskScope(batch, f.From, f.To)
		if err != nil {
			return nil, err
		}
		records, err := scope.requestReports(f)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			add(record)
		}
		for _, task := range scope.tasks {
			add(task.ParentTaskView)
		}
	}
	keepPage()
	result.Items = rows[min(len(rows), end-f.Limit):]
	return result, nil
}

func (scope *parentNativeScope) mergeRequestLogs(query *gorm.DB, rows map[parentRequest]ParentTaskView, selected map[parentRequest]bool) error {
	var logs []Log
	query = query.Select("id, token_id, user_id, request_id, type, quota, created_at, model_name")
	return query.FindInBatches(&logs, parentReportBatch, func(_ *gorm.DB, _ int) error {
		direct, err := scope.syncLogs(logs)
		if err != nil {
			return err
		}
		for _, l := range direct {
			id := parentRequest{l.TokenId, l.RequestId}
			if selected != nil && !selected[id] {
				continue
			}
			row, ok := rows[id]
			if !ok {
				row = ParentTaskView{ID: int64(l.Id), ParentID: scope.owners[l.TokenId].ParentID, TokenID: l.TokenId,
					OrderID: l.RequestId, Model: l.ModelName, CreatedAt: l.CreatedAt, Status: "settled"}
				// 已保存的异步任务已由 syncLogs 排除。只剩扣款日志时，不能推断任务结果。
				if strings.HasPrefix(l.RequestId, "task_") {
					row.Async, row.Status = true, "unknown"
				}
			} else {
				row.ID = min(row.ID, int64(l.Id))
			}
			if l.Type == LogTypeRefund {
				row.RefundedQuota += int64(l.Quota)
			} else {
				row.ChargedQuota += int64(l.Quota)
			}
			row.NetQuota = row.ChargedQuota - row.RefundedQuota
			row.UpdatedAt = max(row.UpdatedAt, l.CreatedAt)
			if row.NetQuota <= 0 && row.RefundedQuota > 0 {
				row.Status = "refunded"
			} else if !row.Async {
				row.Status = "settled"
			}
			rows[id] = row
		}
		return nil
	}).Error
}

// 同一请求号可能出现在不同 Key 上，补查只合并本批授权对应的窗口外日志。
func (scope *parentNativeScope) completeGrantCharges(f ParentListFilter, grants []ParentGrant, rows map[parentRequest]ParentTaskView) error {
	ids := make([]string, 0, len(grants))
	selected := make(map[parentRequest]bool, len(grants))
	for _, g := range grants {
		owner := scope.owners[g.TokenID]
		if g.ParentID == owner.ParentID && g.CreatedAt >= owner.CreatedTime {
			ids = append(ids, g.TaskID)
			selected[parentRequest{g.TokenID, g.TaskID}] = true
		}
	}
	if len(ids) == 0 {
		return nil
	}
	query := scope.logs(0, 0).Where("request_id IN ?", ids)
	if f.To > 0 {
		query = query.Where("created_at < ? OR created_at > ?", f.From, f.To)
	} else {
		query = query.Where("created_at < ?", f.From)
	}
	return scope.mergeRequestLogs(query, rows, selected)
}

func (scope *parentNativeScope) requestReports(f ParentListFilter) (map[parentRequest]ParentTaskView, error) {
	query := scope.logs(f.From, f.To)
	if f.Batch != "" {
		query = query.Where("request_id = ?", f.Batch)
	}
	rows := make(map[parentRequest]ParentTaskView)
	if err := scope.mergeRequestLogs(query, rows, nil); err != nil {
		return nil, err
	}

	// 网关任务按授权创建日归属。实际扣退可能跨日，不能用查询日期截断原单金额。
	now := common.GetTimestamp()
	var grants []ParentGrant
	query = parentDB().Model(&ParentGrant{}).Where("token_id IN ?", scope.ids).
		Select("task_id, parent_id, token_id, model, status, result, failure_reason, created_at, updated_at, expires_at").
		Where("((status IN ? AND expires_at > ?) OR status = ? OR (status = ? AND result = ?))",
			[]string{grantRegistered, grantAccepted}, now, grantDispatched, grantCancelled, "failed")
	if f.From > 0 {
		query = query.Where("created_at >= ?", f.From)
	}
	if f.To > 0 {
		query = query.Where("created_at <= ?", f.To)
	}
	if f.Batch != "" {
		query = query.Where("task_id = ?", f.Batch)
	}
	err := query.FindInBatches(&grants, parentReportBatch, func(_ *gorm.DB, _ int) error {
		if scope.windowed {
			if err := scope.completeGrantCharges(f, grants, rows); err != nil {
				return err
			}
		}
		for _, g := range grants {
			owner, ok := scope.owners[g.TokenID]
			if !ok || g.ParentID != owner.ParentID || g.CreatedAt < owner.CreatedTime {
				continue
			}
			id := parentRequest{g.TokenID, g.TaskID}
			row, charged := rows[id]
			if !charged {
				row = ParentTaskView{ParentID: g.ParentID, TokenID: g.TokenID, OrderID: g.TaskID, Status: "queued"}
				switch {
				case g.Status == grantCancelled:
					row.Status = "failed"
				case g.Status == grantDispatched && g.Result == "" && g.ExpiresAt > now:
					row.Status = "pending"
				case g.Status == grantDispatched:
					row.Status = "unknown"
				}
			}
			row.CreatedAt, row.UpdatedAt = g.CreatedAt, max(g.UpdatedAt, row.UpdatedAt)
			row.Model, row.Async = g.Model, true
			row.Result, row.FailureReason = g.Result, g.FailureReason
			rows[id] = row
		}
		return nil
	}).Error
	if err == nil && scope.windowed {
		err = scope.excludeOtherGrantDays(rows, f)
	}
	return rows, err
}

// 窗口内的迟到扣退可能属于之前创建的任务。即使授权之后没有再更新，也不能另列一单。
func (scope *parentNativeScope) excludeOtherGrantDays(rows map[parentRequest]ParentTaskView, f ParentListFilter) error {
	var ids []string
	for id, row := range rows {
		if !row.Async && validParentImageID.MatchString(id.ID) {
			ids = append(ids, id.ID)
		}
	}
	for batch := range slices.Chunk(ids, parentReportBatch) {
		var linked []ParentGrant
		if err := parentDB().Select("token_id, parent_id, task_id, created_at").
			Where("token_id IN ? AND task_id IN ?", scope.ids, batch).Find(&linked).Error; err != nil {
			return err
		}
		for _, g := range linked {
			owner := scope.owners[g.TokenID]
			if g.ParentID != owner.ParentID || g.CreatedAt < owner.CreatedTime {
				continue
			}
			if g.CreatedAt < f.From || f.To > 0 && g.CreatedAt > f.To {
				delete(rows, parentRequest{g.TokenID, g.TaskID})
			}
		}
	}
	return nil
}
