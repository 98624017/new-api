package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 已有消费的差额允许结算后欠费。预扣仍由 TaskQuotaAccount 核实可用余额。
func settleWalletTx(tx *gorm.DB, walletID, parentID, delta int) error {
	if delta < 0 {
		return creditWalletBalance(tx, walletID, parentID, -int64(delta))
	}
	// A completed task can incur an additional debit after the reservation.
	result := tx.Model(&User{}).Where("id = ? AND parent_id = ? AND quota >= ?", walletID, parentID, math.MinInt+delta).
		Update("quota", gorm.Expr("quota - ?", delta))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTaskFundingQuota
	}
	return nil
}

func settleTaskTokenTx(tx *gorm.DB, userID, tokenID, parentID, delta int) (*Token, error) {
	var token Token
	err := lockForUpdate(tx).First(&token, tokenID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && parentID == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if token.UserId != userID || token.ParentID != parentID || token.ManagedStatus == "closed" ||
		delta < 0 && (token.RemainQuota > math.MaxInt+delta || token.UsedQuota < math.MinInt-delta) ||
		delta > 0 && (token.RemainQuota < math.MinInt+delta || token.UsedQuota > math.MaxInt-delta) {
		return nil, ErrTaskTokenQuota
	}
	token.RemainQuota -= delta
	token.UsedQuota += delta
	token.AccessedTime = common.GetTimestamp()
	if delta < 0 {
		restoreExhausted(&token, false)
	}
	result := tx.Model(&token).Where("user_id = ? AND parent_id = ?", userID, parentID).
		Select("RemainQuota", "UsedQuota", "Status", "AccessedTime").Updates(&token)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrTaskTokenQuota
	}
	return &token, nil
}
