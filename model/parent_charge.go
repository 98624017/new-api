package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// 同步中转先查归属，更新钱包时再加锁并复核归属，缩短同户结算的持锁时间。
func SettleParentRelay(userID, tokenID, delta int) error {
	if delta == 0 {
		return nil
	}
	if userID <= 0 || tokenID <= 0 || delta < -common.MaxQuota || delta > common.MaxQuota {
		return ErrParentAmount
	}
	var account ParentAccount
	if err := parentDB().Select("id").Where("billing_user_id = ?", userID).First(&account).Error; err != nil {
		return err
	}
	snapshot := captureNativeCredit(userID, TokenQuotaKey(tokenID, "", true))
	defer snapshot.release()
	var token *Token
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		var err error
		token, err = settleParentRelayTx(tx, userID, tokenID, account.ID, delta)
		return err
	})
	if err == nil {
		snapshot.sync(userID, -int64(delta), token)
	}
	return err
}

func settleParentRelayTx(tx *gorm.DB, userID, tokenID, parentID, delta int) (*Token, error) {
	if err := settleWalletTx(tx, userID, parentID, delta); err != nil {
		return nil, err
	}
	// 常规结算在一次更新中校验归属和整数边界，允许实际消费后欠费。
	q := tx.Model(&Token{}).Where("id = ? AND user_id = ? AND parent_id = ?", tokenID, userID, parentID).
		Where("managed_status = ? AND status = ?", "active", common.TokenStatusEnabled)
	if delta > 0 {
		q = q.Where("remain_quota >= ? AND used_quota <= ?", math.MinInt+delta, math.MaxInt-delta)
	} else {
		q = q.Where("remain_quota <= ? AND used_quota >= ?", math.MaxInt+delta, math.MinInt-delta)
	}
	result := q.Updates(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota - ?", delta),
		"used_quota":    gorm.Expr("used_quota + ?", delta),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		// 已耗尽等特殊状态沿用原有恢复规则和错误处理。
		return settleTaskTokenTx(tx, userID, tokenID, parentID, delta)
	}
	return &Token{Id: tokenID, ParentID: parentID, Status: common.TokenStatusEnabled}, nil
}

const parentRelayRefund = "relay_refund"

// 同一原请求的违规费由业务回执防重。正常中转不再新建受管消费订单。
func ChargeViolationFeeOnce(orderID string, userID, tokenID, quota int) (bool, error) {
	if orderID == "" || userID <= 0 || tokenID <= 0 || quota <= 0 || quota > common.MaxQuota {
		return false, ErrParentAmount
	}
	ref, err := parentDigest([]any{"violation", tokenID, orderID})
	if err != nil {
		return false, err
	}
	return applyParentQuotaOnce("violation_fee", ref, orderID, userID, tokenID, quota)
}

// 同一笔退款的回执、钱包和 Key 一并提交，提交结果不明时也能按原请求重试。
func RefundParentRelayOnce(requestID string, userID, tokenID, quota int) error {
	if requestID == "" || userID <= 0 || tokenID <= 0 || quota <= 0 || quota > common.MaxQuota {
		return ErrParentAmount
	}
	ref, err := parentDigest([]any{parentRelayRefund, tokenID, requestID})
	if err != nil {
		return err
	}
	_, err = applyParentQuotaOnce(parentRelayRefund, ref, requestID, userID, tokenID, -quota)
	return err
}

func applyParentQuotaOnce(action, ref, orderID string, userID, tokenID, quota int) (bool, error) {
	refund := action == parentRelayRefund
	key := TokenQuotaKey(tokenID, "", true)
	snapshot := captureNativeCredit(userID, key)
	defer snapshot.release()
	var charged bool
	var walletQuota int
	var token *Token
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		var u User
		if err := lockForUpdate(tx).Select("id", "parent_id", "quota").Where("id = ? AND parent_id > 0", userID).First(&u).Error; err != nil {
			return err
		}

		replay, err := recordParentReceipt(tx, userID, u.ParentID, action, ref, []any{orderID, tokenID, quota})
		if err != nil {
			return err
		}
		if replay {
			if !refund || !common.RedisEnabled {
				return nil
			}
			walletQuota = u.Quota
			token = &Token{}
			return tx.Select("remain_quota").Where("id = ? AND user_id = ? AND parent_id = ?", tokenID, userID, u.ParentID).First(token).Error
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
	if err != nil || token == nil {
		return false, err
	}
	if !charged {
		if err := snapshot.restoreRefundCache(getUserCacheKey(userID), userID, "Quota", walletQuota); err != nil {
			return false, err
		}
		return false, snapshot.restoreRefundCache(getTokenCacheKey(key), tokenID, constant.TokenFiledRemainQuota, token.RemainQuota)
	}
	if !snapshot.sync(userID, -int64(quota), token) && refund {
		return true, errors.New("managed refund cache sync incomplete")
	}
	return true, nil
}
