package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var (
	ErrTaskFundingQuota = errors.New("insufficient available funding quota")
	ErrTaskTokenQuota   = errors.New("token quota is not enough")
)

// TaskQuotaAccount records both sides of a task charge in the same transaction.
// Task reservations are immediately visible to the next attempt, even in batch mode.
type TaskQuotaAccount struct {
	UserID         int
	SubscriptionID int
	TokenID        int
	TokenKey       string
	IsPlayground   bool
	ManagedToken   bool
}

func (a TaskQuotaAccount) Adjust(delta int) error {
	if delta == 0 {
		return nil
	}
	var snapshot nativeCreditSnapshot
	var managed *Token
	if a.ManagedToken && a.SubscriptionID == 0 && common.RedisEnabled {
		// 批写中的 Key 可能已在缓存扣款，主库余额仍然足够。
		token, err := GetTokenForBilling(a.TokenID, a.TokenKey, true)
		if err != nil {
			return err
		}
		if delta > 0 && token.RemainQuota < delta {
			return ErrTaskTokenQuota
		}
		managed = token
		snapshot = captureNativeCredit(a.UserID, a.TokenKey)
		defer snapshot.release()
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if a.SubscriptionID > 0 {
			if err := postConsumeUserSubscriptionDeltaTx(tx, a.SubscriptionID, int64(delta)); err != nil {
				return err
			}
		} else {
			wallet := tx.Model(&User{}).Where("id = ?", a.UserID)
			if delta > 0 {
				wallet = wallet.Where("quota >= ?", delta)
			}
			result := wallet.Update("quota", gorm.Expr("quota - ?", delta))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrTaskFundingQuota
			}
		}
		return a.adjustTokenTx(tx, delta)
	})
	if err == nil && common.RedisEnabled {
		if managed != nil {
			snapshot.sync(a.UserID, -int64(delta), managed)
			return nil
		}
		if a.SubscriptionID == 0 {
			if cacheErr := cacheDecrUserQuota(a.UserID, int64(delta)); cacheErr != nil {
				common.SysError("failed to update task wallet quota cache: " + cacheErr.Error())
			}
		}
		a.updateTokenCache(delta)
	}
	return err
}

func (a TaskQuotaAccount) adjustTokenTx(tx *gorm.DB, delta int) error {
	if a.IsPlayground {
		return nil
	}
	token := tx.Model(&Token{}).Where("id = ? AND user_id = ?", a.TokenID, a.UserID)
	if delta > 0 {
		token = token.Where("(unlimited_quota = ? OR remain_quota >= ?)", true, delta)
	}
	result := token.Updates(map[string]interface{}{
		"remain_quota":  gorm.Expr("remain_quota - ?", delta),
		"used_quota":    gorm.Expr("used_quota + ?", delta),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTaskTokenQuota
	}
	return nil
}

func (a TaskQuotaAccount) updateTokenCache(delta int) {
	if !a.IsPlayground && a.TokenID > 0 && common.RedisEnabled {
		if err := cacheDecrTokenQuota(a.TokenKey, int64(delta)); err != nil {
			common.SysError("failed to update task token quota cache: " + err.Error())
		}
	}
}

func (a TaskQuotaAccount) PreConsumeSubscription(requestID string, amount int) (*SubscriptionPreConsumeResult, error) {
	return preConsumeUserSubscription(requestID, a.UserID, int64(amount), &a)
}
