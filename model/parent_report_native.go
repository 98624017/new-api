package model

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 主库与日志库允许独立部署。先固定 Token、计费用户和母账号的对应关系，
// 再按这组稳定标识关联消费。对外仅投影计费字段，排除 Key、提示词和错误正文。
type parentReportToken struct {
	ID, UserID, ParentID int
	CreatedTime          int64
	Name                 string
}

type parentRequest struct {
	TokenID int
	ID      string
}

type parentNativeTask struct {
	ParentTaskView
	OriginalQuota int64
	FinishedAt    int64
}

const parentReportBatch = 400

func parentReportTokens(parentID, tokenID int) ([]parentReportToken, error) {
	db := parentDB().Model(&Token{}).
		Joins("JOIN parent_accounts AS a ON a.id = tokens.parent_id AND a.billing_user_id = tokens.user_id").
		Where("tokens.parent_id > 0").Select("tokens.id, tokens.user_id, tokens.parent_id, tokens.created_time, tokens.name")
	if parentID > 0 {
		db = db.Where("tokens.parent_id = ?", parentID)
	}
	if tokenID > 0 {
		db = db.Where("tokens.id = ?", tokenID)
	}
	var tokens []parentReportToken
	err := db.Find(&tokens).Error
	return tokens, err
}

// 终态回执与资金同事务保存。失败任务的原生 quota 仍为原扣款，不能仅按状态推定退款。
// 关闭恢复 Key 的开关时钱包已退、Token 未退，单 Key 报表只展示实际退回该 Key 的金额。
func (t *Task) parentBillingRecord(owner parentReportToken) (parentNativeTask, error) {
	if t.Quota < 0 || t.Quota > common.MaxQuota {
		return parentNativeTask{}, ErrParentAmount
	}
	model := t.Properties.OriginModelName
	if model == "" && t.PrivateData.BillingContext != nil {
		model = t.PrivateData.BillingContext.OriginModelName
	}
	row := parentNativeTask{ParentTaskView: ParentTaskView{
		ID: t.ID, ParentID: owner.ParentID, TokenID: owner.ID, OrderID: t.TaskID,
		Model: model, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Async: true,
		Status: "pending", ChargedQuota: int64(t.Quota), NetQuota: int64(t.Quota),
	}, OriginalQuota: int64(t.Quota)}
	if row.CreatedAt == 0 {
		row.CreatedAt = t.SubmitTime
	}
	switch t.Status {
	case TaskStatusSuccess:
		row.Status, row.Result = "settled", "succeeded"
	case TaskStatusFailure:
		row.Status, row.Result, row.FailureReason = "unknown", "failed", "upstream_error"
	case TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusInProgress:
		return row, nil
	default:
		row.Status = "unknown"
		return row, nil
	}
	row.FinishedAt = t.FinishTime
	if row.FinishedAt == 0 {
		row.FinishedAt = max(row.CreatedAt, row.UpdatedAt)
	}
	if r := t.PrivateData.Settlement; r != nil {
		if r.OriginalQuota < 0 || r.OriginalQuota > common.MaxQuota || r.FinalQuota < 0 || r.FinalQuota > common.MaxQuota {
			return parentNativeTask{}, ErrParentAmount
		}
		row.OriginalQuota, row.NetQuota = int64(r.OriginalQuota), int64(r.OriginalQuota)
		if r.TokenAdjusted {
			row.NetQuota = int64(r.FinalQuota)
		}
		row.ChargedQuota = max(row.OriginalQuota, row.NetQuota)
		row.RefundedQuota = row.ChargedQuota - row.NetQuota
		row.Status = "settled"
		if row.RefundedQuota > 0 && row.NetQuota == 0 {
			row.Status = "refunded"
		} else if row.ChargedQuota == 0 && row.Result == "failed" {
			row.Status = "failed"
		}
	}
	return row, nil
}

type parentNativeScope struct {
	owners   map[int]parentReportToken
	ids      []int
	tasks    map[parentRequest]parentNativeTask
	windowed bool
}

// 时间窗口内既要核对新受理，也要核对之前受理、现在才结算的任务。
func parentTaskScope(tokens []parentReportToken, from, to int64) (*parentNativeScope, error) {
	scope := &parentNativeScope{owners: make(map[int]parentReportToken, len(tokens)), tasks: make(map[parentRequest]parentNativeTask), windowed: from > 0 || to > 0}
	for _, t := range tokens {
		scope.owners[t.ID] = t
		scope.ids = append(scope.ids, t.ID)
	}
	query := parentDB().Model(&Task{}).Select("id, task_id, token_id, user_id, created_at, updated_at, submit_time, finish_time, quota, status, properties, private_data").
		Where("token_id IN ?", scope.ids)
	if from > 0 {
		query = query.Where("(created_at >= ? OR finish_time >= ? OR updated_at >= ? OR status NOT IN ?)", from, from, from, []TaskStatus{TaskStatusSuccess, TaskStatusFailure})
	}
	if to > 0 {
		query = query.Where("created_at <= ?", to)
	}
	var tasks []Task
	err := query.FindInBatches(&tasks, parentReportBatch, func(_ *gorm.DB, _ int) error {
		for i := range tasks {
			t := &tasks[i]
			owner, ok := scope.owners[t.TokenId]
			if !ok || t.UserId != owner.UserID || t.TaskID == "" || t.PrivateData.TokenId != 0 && t.PrivateData.TokenId != owner.ID {
				continue
			}
			row, err := t.parentBillingRecord(owner)
			if err != nil {
				return err
			}
			if row.CreatedAt >= owner.CreatedTime {
				scope.tasks[parentRequest{owner.ID, t.TaskID}] = row
			}
		}
		return nil
	}).Error
	return scope, err
}

func (scope *parentNativeScope) logs(from, to int64) *gorm.DB {
	query := LOG_DB.Model(&Log{}).Where("token_id IN ? AND type IN ? AND request_id <> ?", scope.ids, []int{LogTypeConsume, LogTypeRefund}, "")
	if from > 0 {
		query = query.Where("created_at >= ?", from)
	}
	if to > 0 {
		query = query.Where("created_at <= ?", to)
	}
	return query
}

func (scope *parentNativeScope) syncLogs(logs []Log) ([]*Log, error) {
	out := make([]*Log, 0, len(logs))
	ids := make([]string, 0, len(logs))
	for i := range logs {
		log := &logs[i]
		owner, ok := scope.owners[log.TokenId]
		if !ok || owner.UserID != log.UserId || log.CreatedAt < owner.CreatedTime {
			continue
		}
		if _, task := scope.tasks[parentRequest{log.TokenId, log.RequestId}]; task {
			continue
		}
		if log.Quota < 0 || log.Quota > common.MaxQuota {
			return nil, ErrParentAmount
		}
		out = append(out, log)
		ids = append(ids, log.RequestId)
	}
	if !scope.windowed || len(ids) == 0 {
		return out, nil
	}
	// 终态提交和日志落库可能跨日。时间窗口之外的任务也不重复计入补记日志。
	var linked []Task
	if err := parentDB().Select("task_id, token_id, user_id").Where("token_id IN ? AND task_id IN ?", scope.ids, ids).Find(&linked).Error; err != nil {
		return nil, err
	}
	skip := make(map[parentRequest]bool, len(linked))
	for _, task := range linked {
		if scope.owners[task.TokenId].UserID == task.UserId {
			skip[parentRequest{task.TokenId, task.TaskID}] = true
		}
	}
	return slices.DeleteFunc(out, func(log *Log) bool { return skip[parentRequest{log.TokenId, log.RequestId}] }), nil
}

func parentDailyUsage(parentID, userID int, from, to int64) (int64, error) {
	tokens, err := parentReportTokens(parentID, 0)
	if err != nil {
		return 0, err
	}
	var total int64
	for batch := range slices.Chunk(tokens, parentReportBatch) {
		scope, err := parentTaskScope(batch, from, to)
		if err != nil {
			return 0, err
		}
		for _, task := range scope.tasks {
			if task.FinishedAt >= from && task.FinishedAt <= to {
				total += task.NetQuota
			}
		}
		var logs []Log
		err = scope.logs(from, to).Select("id, token_id, user_id, request_id, type, quota, created_at").Where("user_id = ?", userID).
			FindInBatches(&logs, parentReportBatch, func(_ *gorm.DB, _ int) error {
				direct, err := scope.syncLogs(logs)
				if err != nil {
					return err
				}
				for _, log := range direct {
					if log.Type == LogTypeRefund {
						total -= int64(log.Quota)
					} else {
						total += int64(log.Quota)
					}
				}
				return nil
			}).Error
		if err != nil {
			return 0, err
		}
	}
	return total, nil
}
