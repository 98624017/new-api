package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CommitSettlement commits the observed result and both balances together.
// A failed update leaves the original task eligible for the next poll.
func (t *Task) CommitSettlement(from TaskStatus, final int, restoreToken bool) (bool, error) {
	if t.ID <= 0 || t.UserId <= 0 || t.Quota < 0 || t.Quota > common.MaxQuota || final < 0 || final > common.MaxQuota {
		return false, ErrTaskFundingQuota
	}
	if t.PrivateData.Settlement != nil {
		return false, nil
	}
	tokenID := t.PrivateData.TokenId
	if tokenID == 0 {
		tokenID = t.TokenId
	} else if t.TokenId != 0 && t.TokenId != tokenID {
		return false, ErrTaskTokenQuota
	}
	delta := final - t.Quota
	walletID := t.UserId
	if t.PrivateData.BillingSource == "subscription" && t.PrivateData.SubscriptionId > 0 {
		walletID = 0
	}
	adjustToken := restoreToken && tokenID > 0 && delta != 0
	var key string
	var cache nativeCreditSnapshot
	if common.RedisEnabled && delta != 0 {
		if adjustToken {
			token, err := GetTokenById(tokenID)
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return false, err
			}
			if err == nil {
				key = TokenQuotaKey(token.Id, token.Key, token.ParentID > 0)
			}
		}
		cache = captureNativeCredit(walletID, key)
		defer cache.release()
	}

	next := *t
	next.PrivateData.TokenId = tokenID
	receipt := &TaskSettlement{OriginalQuota: t.Quota, FinalQuota: final}
	next.PrivateData.Settlement = receipt
	if final > 0 {
		next.Quota = final
	}
	var token *Token
	var won bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var saved Task
		if err := lockForUpdate(tx).Omit("data").First(&saved, t.ID).Error; err != nil {
			return err
		}
		if saved.Status != from || saved.PrivateData.Settlement != nil {
			return nil
		}
		if saved.UserId != t.UserId || saved.TaskID != t.TaskID || saved.Quota != t.Quota ||
			saved.ChannelId != t.ChannelId || saved.TokenId != t.TokenId || saved.PrivateData.ManagedToken != t.PrivateData.ManagedToken ||
			saved.PrivateData.TokenId != t.PrivateData.TokenId ||
			saved.PrivateData.BillingSource != t.PrivateData.BillingSource ||
			saved.PrivateData.SubscriptionId != t.PrivateData.SubscriptionId {
			return errors.New("task billing identity changed")
		}
		if delta != 0 {
			parentID := 0
			if saved.PrivateData.ManagedToken {
				var owner User
				if err := lockForUpdate(tx).Select("id", "parent_id").Where("id = ?", t.UserId).First(&owner).Error; err != nil {
					return err
				}
				if owner.ParentID <= 0 || walletID == 0 || tokenID <= 0 {
					return ErrTaskFundingQuota
				}
				parentID = owner.ParentID
			}
			if err := t.settleFundingTx(tx, walletID, parentID, delta); err != nil {
				return err
			}
			if adjustToken {
				var err error
				token, err = settleTaskTokenTx(tx, t.UserId, tokenID, parentID, delta)
				if err != nil {
					return err
				}
				receipt.TokenAdjusted = token != nil
				receipt.TokenMissing = token == nil
			}
		}
		ok, err := next.updateWithStatusTx(tx, from)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("task changed during settlement")
		}
		won = true
		return nil
	})
	if err != nil || !won {
		return false, err
	}
	*t = next
	if receipt.TokenMissing {
		common.SysLog(fmt.Sprintf("task %d settled without deleted token %d", t.ID, tokenID))
	}
	cache.sync(walletID, -int64(delta), token)
	return true, nil
}

func (t *Task) settleFundingTx(tx *gorm.DB, walletID, parentID, delta int) error {
	if walletID == 0 {
		var sub UserSubscription
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ?", t.PrivateData.SubscriptionId, t.UserId).First(&sub).Error; err != nil {
			return err
		}
		return sub.applyQuotaDeltaTx(tx, int64(delta))
	}
	return settleWalletTx(tx, walletID, parentID, delta)
}
