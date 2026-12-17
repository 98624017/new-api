package model

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func tokenRedemptionFailure(stage string, err error) (int, error) {
	if errors.Is(err, ErrRedeemFailed) || errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrParentAsset) {
		return 0, ErrRedeemFailed
	}
	common.SysError("token redemption failed at " + stage + ": " + parentFailureKind(err))
	return 0, ErrRedeemFailed
}

func RedeemByTokenAttempt(key string, userID, tokenID int, tokenKey, attempt string) (int, error) {
	if key == "" || tokenKey == "" || tokenID <= 0 || userID <= 0 || (attempt != "" && !parentReference.MatchString(attempt)) {
		return 0, ErrRedeemFailed
	}
	var initial Redemption
	var target Token
	db := parentDB()
	if err := db.Where(map[string]any{"key": key}).First(&initial).Error; err != nil {
		return tokenRedemptionFailure("read code", err)
	}
	if err := db.Select("id", "parent_id", "user_id").Where("id = ? AND user_id = ?", tokenID, userID).First(&target).Error; err != nil {
		return tokenRedemptionFailure("read token", err)
	}

	var credited int
	var username string
	var creditedToken Token
	snapshot := captureNativeCredit(userID, TokenQuotaKey(tokenID, tokenKey, target.ParentID > 0))
	defer snapshot.release()
	var replay bool
	stage := "lock accounts"
	err := db.Transaction(func(tx *gorm.DB) error {
		parties, err := lockParentParties(tx, initial.ParentID, target.ParentID)
		if err != nil {
			return err
		}
		for _, party := range parties {
			if party.TokensDisabled {
				return ErrRedeemFailed
			}
		}
		var wallet User
		if err := lockForUpdate(tx).Select("id", "username", "quota", "used_quota", "parent_id", "status").Where("id = ? AND parent_id = ?", userID, target.ParentID).First(&wallet).Error; err != nil {
			return err
		}
		var token Token
		if err := lockForUpdate(tx).Where("id = ? AND user_id = ? AND parent_id = ?", tokenID, userID, target.ParentID).First(&token).Error; err != nil {
			return err
		}
		if token.Key != tokenKey || wallet.Status != common.UserStatusEnabled {
			return ErrRedeemFailed
		}
		if token.ParentID != 0 && parties[token.ParentID].BillingUserID != userID {
			return ErrRedeemFailed
		}
		if (token.ParentID != 0 || initial.ParentID != 0) && !canReceiveQuota(&token) {
			return ErrRedeemFailed
		}
		stage = "lock code"
		code, err := findParentCodeTx(tx, initial.ParentID, initial.Id)
		if err != nil {
			return err
		}
		if code.Key != initial.Key || code.Quota <= 0 || int64(code.Quota) > parentMaxLegacyQuota {
			return ErrRedeemFailed
		}
		if attempt != "" {
			stage = "read receipt"
			var recorded ParentRedemptionAttempt
			err := lockForUpdate(tx).Where("attempt_id = ?", attempt).First(&recorded).Error
			if err == nil {
				if recorded.TokenID != tokenID || recorded.Version != token.CredentialVersion || recorded.CodeID != code.Id || recorded.Quota != int64(code.Quota) || code.TargetTokenID != tokenID || code.Status != common.RedemptionCodeStatusUsed {
					return ErrRedeemFailed
				}
				credited = code.Quota
				replay = true
				stage = "commit receipt replay"
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		now := common.GetTimestamp()
		if code.Status != common.RedemptionCodeStatusEnabled || code.ExpiredTime != 0 && code.ExpiredTime <= now {
			return ErrRedeemFailed
		}
		stage = "consume code"
		result := tx.Model(code).Where("status = ?", common.RedemptionCodeStatusEnabled).Updates(map[string]any{
			"status": common.RedemptionCodeStatusUsed, "used_user_id": userID, "target_token_id": tokenID, "redeemed_time": now,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrRedeemFailed
		}
		stage = "credit balance"
		if err := creditParentRedemption(tx, &wallet, &token, code); err != nil {
			return err
		}
		if attempt != "" {
			stage = "write receipt"
			record := ParentRedemptionAttempt{AttemptID: attempt, CodeID: code.Id, TokenID: tokenID, Version: token.CredentialVersion, Quota: int64(code.Quota)}
			if err := tx.Create(&record).Error; err != nil {
				return err
			}
		}
		stage = "commit"
		credited = code.Quota
		initial.Quota = code.Quota
		username = wallet.Username
		creditedToken = token
		return nil
	})
	if err != nil {
		return tokenRedemptionFailure(stage, err)
	}
	if !replay {
		snapshot.sync(userID, int64(credited), &creditedToken)
		// 复用已核验的用户名，避免记录日志时因缓存故障从尚未刷库的余额回填。
		recordNamedLog(userID, username, LogTypeTopup, fmt.Sprintf("%s，兑换到令牌「%s」", defaultRedemptionLogContent(&initial), creditedToken.Name))
	}
	return credited, nil
}

func creditParentRedemption(tx *gorm.DB, w *User, t *Token, r *Redemption) error {
	quota := int64(r.Quota)
	ref := "redeem_" + strconv.Itoa(r.Id)
	if r.ParentID != 0 {
		b, err := parentBalanceTx(tx, r.ParentID)
		if err != nil {
			return err
		}
		if b.Blocked {
			return ErrParentBlocked
		}
		if err := adjustParentQuota(&b.PendingQuota, -quota); err != nil {
			return err
		}
		if err := b.save(tx); err != nil {
			return err
		}
		if err := tx.Where("code_id = ?", r.Id).Delete(&ParentDelivery{}).Error; err != nil {
			return err
		}
		if err := b.entry(tx, ParentEntry{OrderID: ref, CodeID: r.Id, Action: "redeem_out", Quota: -quota}); err != nil {
			return err
		}
	}
	if err := creditWalletTx(tx, w, quota); err != nil {
		return err
	}
	t.AccessedTime = common.GetTimestamp()
	if err := creditParentKey(t, quota); err != nil {
		return err
	}
	if err := tx.Model(t).Select("Status", "RemainQuota", "AccessedTime").Updates(t).Error; err != nil {
		return err
	}
	if t.ParentID == 0 {
		return nil
	}
	b, err := parentBalanceTx(tx, t.ParentID)
	if err != nil {
		return err
	}
	return b.entry(tx, ParentEntry{OrderID: ref, TokenID: t.Id, Action: "redeem_in", Quota: quota})
}
