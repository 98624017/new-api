package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 同一原请求的违规费由业务回执防重。正常中转不再新建受管消费订单。
func ChargeViolationFeeOnce(orderID string, userID, tokenID, quota int) (bool, error) {
	if orderID == "" || userID <= 0 || tokenID <= 0 || quota <= 0 || quota > common.MaxQuota {
		return false, ErrParentAmount
	}
	ref, err := parentDigest([]any{"violation", tokenID, orderID})
	if err != nil {
		return false, err
	}
	snapshot := captureNativeCredit(userID, TokenQuotaKey(tokenID, "", true))
	defer snapshot.release()
	var charged bool
	var token *Token
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		var u User
		if err := lockForUpdate(tx).Select("id", "parent_id").Where("id = ? AND parent_id > 0", userID).First(&u).Error; err != nil {
			return err
		}

		replay, err := recordParentReceipt(tx, userID, u.ParentID, "violation_fee", ref, []any{orderID, tokenID, quota})
		if err != nil || replay {
			return err
		}
		if err := settleWalletTx(tx, userID, u.ParentID, quota); err != nil {
			return err
		}
		token, err = settleTaskTokenTx(tx, userID, tokenID, u.ParentID, quota)
		if err != nil {
			return err
		}
		charged = true
		return nil
	})
	if err != nil || !charged {
		return false, err
	}
	snapshot.sync(userID, -int64(quota), token)
	return true, nil
}
