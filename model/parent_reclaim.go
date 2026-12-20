package model

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func parentFirstUseRef(id int) string {
	return "first_use/" + strconv.Itoa(id)
}

func parentTrackUseRef(orderID string) string {
	return "track_use/" + orderID
}

// 直连可能免预扣、延迟刷库或不写消费日志。首个请求和回收必须先争用同一把 Key 锁。
func RecordParentKeyUse(userID, tokenID int, key string) (err error) {
	stage := "read receipt"
	defer func() {
		if err != nil && !errors.Is(err, ErrParentAsset) {
			common.SysError(fmt.Sprintf("parent first use token %d %s: %s", tokenID, stage, parentFailureKind(err)))
		}
	}()
	ref := parentFirstUseRef(tokenID)
	var count int64
	db := parentDB()
	if err := db.Model(&ParentReceipt{}).Where("reference = ?", ref).Count(&count).Error; err != nil || count > 0 {
		return err
	}
	stage = "begin transaction"
	return db.Transaction(func(tx *gorm.DB) error {
		stage = "lock token"
		var token Token
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND parent_id > 0", tokenID, userID).Take(&token).Error; err != nil {
			return err
		}
		if token.Key != key || !canReceiveQuota(&token) {
			return ErrParentAsset
		}
		stage = "write receipt"
		digest, err := parentDigest(tokenID)
		if err != nil {
			return err
		}
		// Token 行锁已串行化同一把 Key。避免在 MySQL 对尚不存在的回执先加间隙锁。
		receipt := ParentReceipt{ParentID: token.ParentID, Reference: ref, ActorID: userID, Action: "first_use", Digest: digest}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt).Error; err != nil {
			return err
		}
		stage = "commit transaction"
		return nil
	})
}

// 列表按页批查。准备和提交在锁住目标后重新判定，不依赖浏览器返回的资格。
func reclaimableParentKeys(tx *gorm.DB, keys map[int]*Token, lockReceipts bool) (map[int]bool, error) {
	eligible := make(map[int]bool)
	var ids []int
	var references []string
	for _, key := range keys {
		if !validManagedBalance(key) || (key.ManagedStatus != "active" && key.ManagedStatus != "paused") || key.RemainQuota <= 0 || key.UsedQuota != 0 {
			continue
		}
		ids = append(ids, key.Id)
		references = append(references, parentFirstUseRef(key.Id), parentTrackUseRef(key.ManagedOrder))
	}
	if len(ids) == 0 {
		return eligible, nil
	}
	var direct []int
	err := tx.Model(&Token{}).Where("tokens.id IN ?", ids).
		Where("tokens.remain_quota = (SELECT SUM(-available_delta) FROM parent_entries WHERE parent_id = tokens.parent_id AND token_id = tokens.id AND action IN ?)", []string{parentIssueKey, parentAddQuota}).
		Where("NOT EXISTS (SELECT 1 FROM tasks WHERE token_id = tokens.id AND user_id = tokens.user_id)").
		Where("NOT EXISTS (SELECT 1 FROM parent_grants WHERE token_id = tokens.id AND parent_id = tokens.parent_id)").
		Where("NOT EXISTS (SELECT 1 FROM redemptions WHERE target_token_id = tokens.id)").
		Where("NOT EXISTS (SELECT 1 FROM parent_redemption_attempts WHERE token_id = tokens.id)").
		Pluck("tokens.id", &direct).Error
	if err != nil || len(direct) == 0 {
		return eligible, err
	}
	// 准备和提交时需读到等待 Token 锁期间提交的首用回执，列表只做普通读取。
	if lockReceipts {
		tx = lockForUpdate(tx)
	}
	var receipts []ParentReceipt
	if err := tx.Select("reference", "parent_id", "action").Where("reference IN ?", references).Find(&receipts).Error; err != nil {
		return nil, err
	}
	byRef := make(map[string]ParentReceipt, len(receipts))
	for _, receipt := range receipts {
		byRef[receipt.Reference] = receipt
	}
	for _, id := range direct {
		key := keys[id]
		issue := byRef[parentTrackUseRef(key.ManagedOrder)]
		_, used := byRef[parentFirstUseRef(id)]
		if issue.ParentID == key.ParentID && issue.Action == "track_use" && !used {
			eligible[id] = true
		}
	}
	if common.BatchUpdateEnabled {
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Lock()
		for id := range eligible {
			if _, pending := batchUpdateStores[BatchUpdateTypeTokenQuota][id]; pending {
				delete(eligible, id)
			}
		}
		batchUpdateLocks[BatchUpdateTypeTokenQuota].Unlock()
	}
	return eligible, nil
}
