package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	parentRecoveryLimit     = 100
	parentReconcileInterval = 24 * time.Hour
)

// 恢复任务的错误会出现在超管页面和服务日志。只展示内部编号和脱敏类别。
type parentRecoveryFailure struct {
	stage string
	cause error
}

func (f parentRecoveryFailure) Error() string {
	return f.stage + "失败（" + parentFailureKind(f.cause) + "）"
}

func (f parentRecoveryFailure) Unwrap() error { return f.cause }

func ParentRecoveryEnabled() bool {
	var count int64
	if err := parentDB().Model(&ParentAccount{}).Limit(1).Count(&count).Error; err != nil {
		common.SysError("parent settlement scheduler cannot read accounts")
		return false
	}
	return count > 0
}

// 只接续升级前已有的异步扣款。新安装不创建 parent_charges，正常请求不查旧表。
func recoverParentCharges(ctx context.Context) error {
	db := parentDB().WithContext(ctx)
	// HasTable 不能区分缺表和探测失败，后者必须交给系统任务记录并重试。
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return parentRecoveryFailure{"检查历史扣款表", err}
	}
	if !slices.Contains(tables, "parent_charges") {
		return nil
	}
	var tasks []Task
	err = db.Table("tasks").Select("tasks.*").
		Joins("JOIN parent_charges c ON c.order_id = tasks.task_id AND c.token_id = tasks.token_id").
		Where("c.async = ? AND c.status IN ? AND tasks.status IN ?", true, []string{"held", "pending"}, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).
		Order("c.updated_at, c.id").Limit(parentRecoveryLimit).Find(&tasks).Error
	if err != nil {
		return parentRecoveryFailure{"读取未结历史任务", err}
	}
	var failures []error
	for i := range tasks {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		if err := recoverLegacyParentTask(db, &tasks[i]); err != nil {
			failures = append(failures, parentRecoveryFailure{fmt.Sprintf("恢复历史任务 task_id=%d", tasks[i].ID), err})
		}
	}
	return errors.Join(failures...)
}

func recoverLegacyParentTask(db *gorm.DB, task *Task) error {
	if !task.PrivateData.ManagedToken || task.TokenId <= 0 || task.TaskID == "" {
		return ErrParentAsset
	}
	var charge struct {
		ID       int
		NetQuota int64
	}
	query := db.Table("parent_charges").Where("order_id = ? AND token_id = ? AND async = ? AND status IN ?", task.TaskID, task.TokenId, true, []string{"held", "pending"})
	r := query.Select("id, net_quota").Limit(1).Find(&charge)
	if r.Error != nil || r.RowsAffected == 0 {
		return r.Error
	}
	outcome, final := task.PrivateData.ManagedOutcome, task.PrivateData.ManagedFinalQuota
	switch {
	case task.PrivateData.Settlement != nil:
		final = task.PrivateData.Settlement.FinalQuota
		outcome = "settled"
		if task.Status == TaskStatusFailure {
			outcome = "refunded"
		}
	case outcome == "" && task.Status == TaskStatusSuccess:
		outcome, final = "settled", task.Quota
	case outcome == "refunded" && task.Status == TaskStatusFailure && final == 0,
		outcome == "settled" && task.Status == TaskStatusSuccess && final >= 0:
		if int64(task.Quota) != charge.NetQuota {
			return ErrParentAmount
		}
		// 已经取得明确结果，旧版的退款固定恢复 Key。失败保留原单供下轮重试。
		won, err := task.CommitSettlement(task.Status, final, true)
		if err != nil || !won {
			return err
		}
	default:
		return db.Table("parent_charges").Where("id = ? AND status IN ?", charge.ID, []string{"held", "pending"}).Update("status", "unknown").Error
	}
	return db.Table("parent_charges").Where("id = ? AND status IN ?", charge.ID, []string{"held", "pending"}).
		Updates(map[string]any{"status": outcome, "net_quota": final, "updated_at": common.GetTimestamp()}).Error
}

func RecoverParentLedger(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := common.GetTimestamp()
	db := parentDB().WithContext(ctx)
	var failures []error
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"清理过期派发授权", ExpireParentGrants},
		{"清理过期交付副本", func() error { return db.Where("expires_at <= ?", now).Delete(&ParentDelivery{}).Error }},
		{"关闭过期待确认订单", func() error {
			return db.Model(&ParentOrder{}).Where("status = ? AND expires_at <= ?", "prepared", now).Update("status", "closed").Error
		}},
	} {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := step.run(); err != nil {
			failures = append(failures, parentRecoveryFailure{step.name, err})
		}
	}
	if err := recoverParentCharges(ctx); err != nil {
		failures = append(failures, err)
	}
	var codes []Redemption
	if err := db.Select("id", "parent_id").Where("parent_id > 0 AND status = ? AND expired_time > 0 AND expired_time <= ?", common.RedemptionCodeStatusEnabled, now).Order("expired_time").Limit(parentRecoveryLimit).Find(&codes).Error; err != nil {
		return errors.Join(append(failures, parentRecoveryFailure{"读取过期兑换码", err})...)
	}
	for _, code := range codes {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := expireParentCode(code); err != nil {
			stage := fmt.Sprintf("处理过期兑换码 parent_id=%d code_id=%d", code.ParentID, code.Id)
			failures = append(failures, parentRecoveryFailure{stage, err})
		}
	}
	var ids []int
	if err := db.Model(&ParentBalance{}).Where("checked_at <= ?", now-int64(parentReconcileInterval/time.Second)).Order("checked_at").Limit(parentRecoveryLimit).Pluck("parent_id", &ids).Error; err != nil {
		return errors.Join(append(failures, parentRecoveryFailure{"读取待对账母账号", err})...)
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(failures, err)...)
		}
		if err := ReconcileParentLedger(id, 0); err != nil {
			failures = append(failures, parentRecoveryFailure{fmt.Sprintf("母账号对账 parent_id=%d", id), err})
		}
	}
	return errors.Join(failures...)
}

func ReconcileParentLedger(id, actor int) error {
	mismatch := false
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := parentAccountTx(tx, id)
		if err != nil {
			return err
		}
		b, err := parentBalanceTx(tx, id)
		if err != nil {
			return err
		}
		// 发放账只有可分配及未核销预留具备同步等式。消费批写和累计统计不能作为冻结依据。
		var available, pending int64
		if err := tx.Model(&ParentEntry{}).Where("parent_id = ?", id).Select("COALESCE(SUM(available_delta),0)").Scan(&available).Error; err != nil {
			return err
		}
		if err := tx.Model(&Redemption{}).Where("parent_id = ? AND status = ?", id, common.RedemptionCodeStatusEnabled).Select("COALESCE(SUM(quota),0)").Scan(&pending).Error; err != nil {
			return err
		}
		mismatch = available < 0 || pending < 0 || available != b.AvailableQuota || pending != b.PendingQuota
		var total, wallet int64
		if err := tx.Model(&Token{}).Where("parent_id = ? AND user_id = ?", id, a.BillingUserID).Select("COALESCE(SUM(remain_quota),0)").Scan(&total).Error; err != nil {
			return err
		}
		if err := tx.Model(&User{}).Select("quota").Where("id = ? AND parent_id = ?", a.BillingUserID, id).Take(&wallet).Error; err != nil {
			return err
		}
		b.CheckedAt = common.GetTimestamp()
		b.Blocked = mismatch
		if err := b.save(tx); err != nil {
			return err
		}
		result := "ok"
		if total != wallet {
			result = "wallet_mismatch"
			common.SysLog("parent wallet reconciliation requires review: " + strconv.Itoa(id))
		}
		if mismatch {
			result = "mismatch"
		}
		return RecordParentAudit(tx, id, actor, "reconcile", "ledger", result)
	})
	if err != nil {
		return err
	}
	if mismatch {
		return ErrParentBlocked
	}
	return nil
}
