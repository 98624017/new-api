package model

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type ParentKeyCopy struct {
	TokenID       int    `json:"token_id"`
	ConfigVersion string `json:"config_version"`
	Key           string `json:"key"`
}

// 单把取密读取当前版本。原订单的交付窗口、提取状态和历史密钥均不参与。
func CopyParentKey(p ParentPrincipal, tokenID int, version, password string) (*ParentKeyCopy, error) {
	if tokenID <= 0 || len(version) != 64 {
		return nil, ErrParentRequest
	}
	target := fmt.Sprintf("key-copy/%d", tokenID)
	var proof string
	if p.rootID == 0 {
		var err error
		proof, err = AuthorizeParentFunds(p, target, version, password)
		if err != nil {
			return nil, err
		}
	}
	var copy ParentKeyCopy
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := p.lockAction(tx, "key-copy")
		if err != nil {
			return err
		}
		if a.TokensDisabled {
			return ErrParentAsset
		}
		if p.rootID == 0 {
			if err := ConsumeParentFunds(tx, p, target, version, proof); err != nil {
				return err
			}
		}
		keys, err := parentKeysTx(tx, a.ID, []int{tokenID})
		if err != nil {
			return err
		}
		t := keys[tokenID]
		if t.UserId != a.BillingUserID || t.Key == "" || (t.ManagedStatus != "active" && t.ManagedStatus != "paused") ||
			t.Status == common.TokenStatusExpired || (t.ExpiredTime != -1 && t.ExpiredTime <= common.GetTimestamp()) {
			return ErrParentAsset
		}
		current, err := parentKeyConfigVersion(t)
		if err != nil {
			return err
		}
		if current != version {
			return ErrParentAsset
		}
		if err := p.RecordAudit(tx, "key-copy", fmt.Sprintf("%d/v%d", tokenID, t.CredentialVersion), "ok"); err != nil {
			return err
		}
		copy = ParentKeyCopy{TokenID: tokenID, ConfigVersion: current, Key: "sk-" + t.Key}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &copy, nil
}

func resetParentKey(tx *gorm.DB, t *Token, item *ParentOrderItem) error {
	if err := item.checkKeyConfig(t); err != nil {
		return err
	}
	key, err := common.GenerateKey()
	if err != nil {
		return err
	}
	next := *t
	next.Key, next.ManagedMask = key, MaskTokenKey(key)
	next.CredentialVersion++
	if next.CredentialVersion <= 0 {
		return ErrParentAsset
	}
	// 历史挂失只能重置为停用，恢复必须重新授权。不要覆盖并发消费或退款。
	if next.ManagedStatus == "lost" {
		next.ManagedStatus = "paused"
		next.Status = common.TokenStatusDisabled
	}
	res := tx.Model(&Token{}).Where("id = ? AND parent_id = ? AND credential_version = ? AND managed_status = ?",
		t.Id, t.ParentID, t.CredentialVersion, t.ManagedStatus).
		Select("Key", "ManagedMask", "CredentialVersion", "ManagedStatus", "Status").Updates(&next)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrParentAsset
	}
	if err := RevokeParentDelivery(tx, t.Id); err != nil {
		return err
	}
	item.Mask, item.CredentialVersion = next.ManagedMask, next.CredentialVersion
	item.ConfigVersion, err = parentKeyConfigVersion(&next)
	return err
}
