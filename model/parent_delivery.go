package model

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func parentDeliveryCipher() (cipher.AEAD, error) {
	raw, err := base64.StdEncoding.DecodeString(os.Getenv("PARENT_DELIVERY_KEY"))
	if err != nil || len(raw) != 32 {
		return nil, ErrParentDelivery
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, ErrParentDelivery
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func deliveryContext(item *ParentOrderItem) []byte {
	return []byte(fmt.Sprintf("%s/%d/%d/%d/%d/%d", item.OrderID, item.ID, item.TokenID, item.CredentialVersion, item.CodeID, item.DeliveryUntil))
}

func storeParentDelivery(tx *gorm.DB, item *ParentOrderItem, secret string) error {
	aead, err := parentDeliveryCipher()
	if err != nil {
		return err
	}
	d := ParentDelivery{ItemID: item.ID, TokenID: item.TokenID, CodeID: item.CodeID, ExpiresAt: item.DeliveryUntil, Ciphertext: aead.Seal(nil, nil, []byte(secret), deliveryContext(item))}
	return tx.Create(&d).Error
}

func RevokeParentDelivery(tx *gorm.DB, tokenID int) error {
	if tokenID <= 0 {
		return ErrParentAsset
	}
	return tx.Where("token_id = ?", tokenID).Delete(&ParentDelivery{}).Error
}

func (o *ParentOrder) refreshDelivery(tx *gorm.DB) error {
	now := common.GetTimestamp()
	o.FirstExtractUntil = o.PostedAt + int64(parentFirstExtractWindow/time.Second)
	var validIDs []int
	ready := tx.Model(&ParentOrderItem{}).Joins("JOIN parent_deliveries ON parent_deliveries.item_id = parent_order_items.id").
		Where("parent_order_items.order_id = ? AND parent_deliveries.expires_at > ?", o.OrderID, now)
	if o.Action == parentIssueKey {
		ready = ready.Joins("JOIN tokens ON tokens.id = parent_order_items.token_id AND tokens.credential_version = parent_order_items.credential_version").
			Where("tokens.parent_id = ? AND tokens.managed_status = ? AND (tokens.expired_time = -1 OR tokens.expired_time > ?) AND tokens.deleted_at IS NULL", o.ParentID, "active", now)
	} else {
		ready = ready.Joins("JOIN redemptions ON redemptions.id = parent_order_items.code_id").
			Where("redemptions.parent_id = ? AND redemptions.status = ? AND (redemptions.expired_time = 0 OR redemptions.expired_time > ?) AND redemptions.deleted_at IS NULL", o.ParentID, common.RedemptionCodeStatusEnabled, now)
	}
	if err := ready.Pluck("parent_order_items.id", &validIDs).Error; err != nil {
		return err
	}
	valid := map[int]bool{}
	for _, id := range validIDs {
		valid[id] = true
	}
	for i := range o.Items {
		if !valid[o.Items[i].ID] || o.Items[i].DeliveryUntil <= now {
			o.Items[i].DeliveryUntil = 0
			o.Items[i].ConfigVersion = ""
		}
	}
	return nil
}

type ParentSecret struct {
	ID     int    `json:"id"`
	Secret string `json:"secret"`
}

type ParentExtraction struct {
	OrderID  string `json:"order_id"`
	ItemIDs  []int  `json:"item_ids"`
	Password string `json:"password"`
}

func ExtractParentOrder(p ParentPrincipal, in ParentExtraction) ([]ParentSecret, error) {
	if len(in.ItemIDs) == 0 || len(in.ItemIDs) > MaxParentBatch || !parentReference.MatchString(in.OrderID) {
		return nil, ErrParentDelivery
	}
	selected := map[int]bool{}
	for _, id := range in.ItemIDs {
		if id <= 0 || selected[id] {
			return nil, ErrParentDelivery
		}
		selected[id] = true
	}
	o, err := LookupParentOrder(p.ParentID, in.OrderID)
	if err != nil {
		return nil, err
	}
	if o.Status != "posted" || o.Action != parentIssueKey && o.Action != parentIssueCode {
		return nil, ErrParentDelivery
	}
	digest, err := parentDigest([]any{"extract", o.Digest, in.ItemIDs})
	if err != nil {
		return nil, err
	}
	proof, err := p.authorizeFunds(o.OrderID, digest, in.Password, parentFundsSession)
	if err != nil {
		return nil, err
	}
	var output []ParentSecret
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := LockParentAccount(tx, p)
		if err != nil {
			return err
		}
		if a.TokensDisabled {
			return ErrParentDelivery
		}
		var items []ParentOrderItem
		if err := lockForUpdate(tx).Where("order_id = ? AND id IN ?", o.OrderID, in.ItemIDs).Order("id").Find(&items).Error; err != nil {
			return err
		}
		if len(items) != len(in.ItemIDs) {
			return ErrParentDelivery
		}
		mode := parentFundsSession
		if proof == "" && o.SessionID == p.SessionID && o.FundsVersion == p.FundsVersion &&
			o.Version == p.Version && o.FirstExtractUntil > common.GetTimestamp() {
			mode = parentFundsFirstExtract
			for _, item := range items {
				if item.ExtractedAt > 0 {
					mode = parentFundsSession
					break
				}
			}
		}
		if err := a.requireFunds(tx, p, o.OrderID, digest, proof, mode); err != nil {
			return err
		}
		aead, err := parentDeliveryCipher()
		if err != nil {
			return err
		}
		for i := range items {
			secret, err := extractParentItem(tx, p, aead, &items[i])
			if err != nil {
				return err
			}
			output = append(output, ParentSecret{ID: items[i].ID, Secret: secret})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return output, nil
}

func deliveryReadError(itemID int, resource string, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrParentAsset) {
		return ErrParentDelivery
	}
	common.SysError(fmt.Sprintf("parent delivery item %d read %s: %s", itemID, resource, parentFailureKind(err)))
	return err
}

func extractParentItem(tx *gorm.DB, p ParentPrincipal, aead cipher.AEAD, item *ParentOrderItem) (string, error) {
	now := common.GetTimestamp()
	if item.Status != "posted" || item.DeliveryUntil <= now {
		return "", ErrParentDelivery
	}
	if item.TokenID != 0 {
		var key Token
		err := lockForUpdate(tx).Where("id = ? AND parent_id = ? AND credential_version = ?", item.TokenID, p.ParentID, item.CredentialVersion).First(&key).Error
		if err != nil {
			return "", deliveryReadError(item.ID, "token", err)
		}
		if !canReceiveQuota(&key) {
			return "", ErrParentDelivery
		}
	} else {
		r, err := findParentCodeTx(tx, p.ParentID, item.CodeID)
		if err != nil {
			return "", deliveryReadError(item.ID, "redemption", err)
		}
		if r.Status != common.RedemptionCodeStatusEnabled || (r.ExpiredTime != 0 && r.ExpiredTime <= now) {
			return "", ErrParentDelivery
		}
		if r.ExtractedAt == 0 {
			if err := tx.Model(r).Update("extracted_at", now).Error; err != nil {
				return "", err
			}
		}
	}
	var d ParentDelivery
	if err := lockForUpdate(tx).Where("item_id = ? AND expires_at > ?", item.ID, now).First(&d).Error; err != nil {
		return "", deliveryReadError(item.ID, "copy", err)
	}
	plain, err := aead.Open(nil, nil, d.Ciphertext, deliveryContext(item))
	if err != nil {
		return "", ErrParentDelivery
	}
	if item.ExtractedAt == 0 {
		result := tx.Model(item).Where("extracted_at = ?", 0).Update("extracted_at", now)
		if result.Error != nil {
			return "", result.Error
		}
		if result.RowsAffected != 1 {
			return "", ErrParentFundsDenied
		}
	}
	if err := p.RecordAudit(tx, "extract", item.OrderID+"/"+strconv.Itoa(item.ID), "ok"); err != nil {
		return "", err
	}
	return string(plain), nil
}
