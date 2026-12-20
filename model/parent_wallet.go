package model

import (
	"errors"
	"math"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func managedWalletTx(tx *gorm.DB, a *ParentAccount) (*User, error) {
	var wallet User
	if err := lockForUpdate(tx).Select("id", "parent_id", "quota", "used_quota", "status").Where("id = ? AND parent_id = ?", a.BillingUserID, a.ID).First(&wallet).Error; err != nil {
		return nil, err
	}
	return &wallet, nil
}

// 已锁定钱包。欠费可分次补足，不能把入账当成对母账号的可分配余额调整。
func creditWalletTx(tx *gorm.DB, u *User, quota int64) error {
	if err := creditWalletBalance(tx, u.Id, u.ParentID, quota); err != nil {
		return err
	}
	u.Quota += int(quota)
	return nil
}

func debitWalletTx(tx *gorm.DB, u *User, quota int64) error {
	if quota <= 0 || quota > math.MaxInt {
		return ErrParentAmount
	}
	result := tx.Model(&User{}).Where("id = ? AND parent_id = ? AND quota >= ?", u.Id, u.ParentID, quota).
		Update("quota", gorm.Expr("quota - ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrParentAsset
	}
	return nil
}

func parentKeysTx(tx *gorm.DB, parentID int, ids []int) (map[int]*Token, error) {
	out := make(map[int]*Token, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var keys []*Token
	if err := lockForUpdate(tx).Where("parent_id = ? AND id IN ?", parentID, ids).Order("id").Find(&keys).Error; err != nil {
		return nil, err
	}
	for _, key := range keys {
		if key.ManagedStatus == "closed" || !validManagedBalance(key) {
			return nil, ErrParentAsset
		}
		out[key.Id] = key
	}
	for _, id := range ids {
		if out[id] == nil {
			return nil, ErrParentAsset
		}
	}
	return out, nil
}

func validManagedBalance(t *Token) bool {
	return t.ParentID > 0 && !t.UnlimitedQuota && t.CredentialVersion > 0
}

func restoreExhausted(t *Token, disabled bool) {
	if disabled || t.RemainQuota <= 0 || t.Status != common.TokenStatusExhausted {
		return
	}
	if t.ParentID > 0 && t.ManagedStatus != "active" {
		return
	}
	if t.ExpiredTime != -1 && t.ExpiredTime <= common.GetTimestamp() {
		return
	}
	t.Status = common.TokenStatusEnabled
}

func canReceiveQuota(t *Token) bool {
	if t.UnlimitedQuota || (t.Status != common.TokenStatusEnabled && t.Status != common.TokenStatusExhausted) {
		return false
	}
	if t.ExpiredTime != -1 && t.ExpiredTime <= common.GetTimestamp() {
		return false
	}
	return t.ParentID == 0 || (t.ManagedStatus == "active" && validManagedBalance(t))
}

func creditParentKey(t *Token, quota int64) error {
	if quota <= 0 || quota > math.MaxInt || int64(t.RemainQuota) > math.MaxInt-quota {
		return ErrParentAmount
	}
	t.RemainQuota += int(quota)
	restoreExhausted(t, false)
	return nil
}

func saveParentKey(tx *gorm.DB, t *Token) error {
	if !validManagedBalance(t) {
		return ErrParentBlocked
	}
	return tx.Model(t).Where("parent_id = ? AND credential_version = ?", t.ParentID, t.CredentialVersion).
		Select("RemainQuota", "Status", "ManagedStatus", "Archived", "Name", "ManagedGroup", "LowPoints", "ExpiredTime", "ModelLimits", "ModelLimitsEnabled", "AccessedTime").Updates(t).Error
}

func lockParentParties(tx *gorm.DB, ids ...int) (map[int]*ParentAccount, error) {
	sort.Ints(ids)
	out := make(map[int]*ParentAccount, len(ids))
	for _, id := range ids {
		if id == 0 || out[id] != nil {
			continue
		}
		account, err := parentAccountTx(tx, id)
		if err != nil {
			return nil, err
		}
		out[id] = account
	}
	return out, nil
}

func findParentCodeTx(tx *gorm.DB, parentID, id int) (*Redemption, error) {
	var r Redemption
	err := lockForUpdate(tx).Where("id = ? AND parent_id = ?", id, parentID).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrParentAsset
	}
	return &r, err
}
