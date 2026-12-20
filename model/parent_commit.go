package model

import (
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func (o *ParentOrder) fundsMode() parentFundsMode {
	switch o.Action {
	case parentArchiveKey, parentUnarchiveKey, parentResumeKey, parentEditKey, parentPauseKey:
		return parentFundsExempt
	case parentResetKey:
		return parentFundsPassword
	case parentVoidCode:
		if o.Force {
			return parentFundsPassword
		}
	}
	return parentFundsSession
}

func CommitParentOrder(p ParentPrincipal, id, password string) (*ParentOrder, error) {
	o, err := LookupParentOrder(p.ParentID, id)
	if err != nil {
		return nil, err
	}
	if !p.ownsOrder(o) {
		return nil, ErrParentOrder
	}
	if o.Status == "posted" {
		return o, nil
	}
	if !allowedParentAction(o.Action) || o.Status != "prepared" || o.ExpiresAt <= common.GetTimestamp() || o.SessionID != p.SessionID || o.Version != p.Version || o.FundsVersion != p.FundsVersion {
		return nil, ErrParentOrder
	}
	proof, err := p.authorizeFunds(id, o.Digest, password, o.fundsMode())
	if err != nil {
		return nil, err
	}
	var snapshot nativeCreditSnapshot
	if o.Action == parentIssueKey || o.Action == parentAddQuota || o.Action == parentReclaimKey {
		var keys []string
		if o.Action == parentAddQuota || o.Action == parentReclaimKey {
			for _, item := range o.Items {
				keys = append(keys, TokenQuotaKey(item.TokenID, "", true))
			}
		}
		snapshot = captureNativeCredit(p.BillingUserID, keys...)
		defer snapshot.release()
	}
	var posted bool
	var reclaimedKey string
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := p.lockAction(tx, o.Action)
		if err != nil {
			return err
		}
		var current ParentOrder
		if err := lockForUpdate(tx).Where("order_id = ? AND parent_id = ?", id, a.ID).First(&current).Error; err != nil {
			return err
		}
		if !p.ownsOrder(&current) || current.Action != o.Action || current.SessionID != p.SessionID {
			return ErrParentOrder
		}
		if current.Status == "posted" {
			return nil
		}
		if current.Status != "prepared" || current.ExpiresAt <= common.GetTimestamp() || current.Digest != o.Digest {
			return ErrParentOrder
		}
		if err := a.requireFunds(tx, p, id, current.Digest, proof, current.fundsMode()); err != nil {
			return err
		}
		current.ActorType, current.ActorID = p.actor()
		if err := loadParentItems(tx, &current); err != nil {
			return err
		}
		reclaimedKey, err = current.post(tx, a, p)
		if err != nil {
			return err
		}
		posted = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	if posted && (o.Action == parentIssueKey || o.Action == parentAddQuota) {
		snapshot.sync(p.BillingUserID, o.TotalQuota, nil)
		if o.Action == parentAddQuota {
			for _, item := range o.Items {
				snapshot.sync(0, item.Quota, &Token{Id: item.TokenID, ParentID: o.ParentID})
			}
		}
	}
	if posted && o.Action == parentReclaimKey {
		snapshot.sync(p.BillingUserID, -o.TotalQuota, nil)
		for _, item := range o.Items {
			snapshot.sync(0, -item.Quota, &Token{Id: item.TokenID, ParentID: o.ParentID})
		}
		if common.RedisEnabled && reclaimedKey != "" {
			if err := cacheDeleteToken(reclaimedKey); err != nil {
				common.SysError("reclaim token cache delete failed: " + err.Error())
			}
		}
	}
	return LookupParentOrder(p.ParentID, id)
}

func (o *ParentOrder) post(tx *gorm.DB, a *ParentAccount, p ParentPrincipal) (string, error) {
	now := common.GetTimestamp()
	if o.Status != "prepared" || o.ExpiresAt <= now {
		return "", ErrParentOrder
	}
	b, err := parentBalanceTx(tx, a.ID)
	if err != nil {
		return "", err
	}
	if err := o.applyLimits(a, b, now); err != nil {
		return "", err
	}
	wallet, err := managedWalletTx(tx, a)
	if err != nil {
		return "", err
	}
	keys, err := o.keys(tx)
	if err != nil {
		return "", err
	}
	var reclaimedKey string
	for i := range o.Items {
		item := &o.Items[i]
		if item.Status == "excluded" {
			continue
		}
		if item.ExpiresAt != 0 && item.ExpiresAt <= now {
			return "", ErrParentAsset
		}
		if err := o.postItem(tx, b, wallet, keys, item, now); err != nil {
			return "", err
		}
		if o.Action == parentReclaimKey {
			reclaimedKey = keys[item.TokenID].Key
		}
		item.Status = "posted"
		if err := tx.Model(item).Select("token_id", "code_id", "credential_version", "config_version", "mask", "delivery_until", "status").Updates(item).Error; err != nil {
			return "", err
		}
	}
	if o.Action == parentIssueKey {
		receipt := ParentReceipt{ParentID: a.ID, ActorID: o.ActorID, Action: "track_use", Reference: parentTrackUseRef(o.OrderID), Digest: o.Digest}
		if err := tx.Create(&receipt).Error; err != nil {
			return "", err
		}
	}
	if err := b.save(tx); err != nil {
		return "", err
	}
	if err := p.RecordAudit(tx, o.Action, o.OrderID, "posted"); err != nil {
		return "", err
	}
	result := tx.Model(o).Where("status = ? AND expires_at > ?", "prepared", common.GetTimestamp()).Updates(map[string]any{
		"status": "posted", "posted_at": now, "actor_type": o.ActorType, "actor_id": o.ActorID,
	})
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected != 1 {
		return "", ErrParentOrder
	}
	return reclaimedKey, nil
}

func (o *ParentOrder) postItem(tx *gorm.DB, b *ParentBalance, w *User, keys map[int]*Token, item *ParentOrderItem, now int64) error {
	e := ParentEntry{ActorType: o.ActorType, ActorID: o.ActorID, OrderID: o.OrderID, Action: o.Action, Quota: item.Quota, Note: item.Note}
	switch o.Action {
	case parentIssueKey, parentIssueCode:
		if err := o.issue(tx, b, w, item, now); err != nil {
			return err
		}
		e.Quota = -item.Quota
		e.AvailableDelta = e.Quota
	case parentVoidCode:
		code, err := findParentCodeTx(tx, o.ParentID, item.CodeID)
		if err != nil {
			return err
		}
		if code.Status != common.RedemptionCodeStatusEnabled || int64(code.Quota) != item.Quota || code.ExtractedAt > 0 && !o.Force {
			return ErrParentAsset
		}
		if err := releaseParentCodeTx(tx, b, code, "void"); err != nil {
			return err
		}
		e.AvailableDelta = item.Quota
	default:
		t := keys[item.TokenID]
		if t == nil || t.UserId != w.Id || t.CredentialVersion != item.CredentialVersion {
			return ErrParentAsset
		}
		if err := item.validateKeyAction(tx, t, o.Action, w.Quota); err != nil {
			return err
		}
		if err := o.modifyKey(tx, w, t, item, &e); err != nil {
			return err
		}
	}
	e.CodeID = item.CodeID
	e.TokenID = item.TokenID
	return b.entry(tx, e)
}

func (o *ParentOrder) issue(tx *gorm.DB, b *ParentBalance, w *User, item *ParentOrderItem, now int64) error {
	var secret string
	if o.Action == parentIssueKey {
		key, err := common.GenerateKey()
		if err != nil {
			return err
		}
		t := &Token{UserId: w.Id, ParentID: o.ParentID, CredentialVersion: 1, ManagedOrder: o.OrderID, ManagedStatus: "active", ManagedMask: MaskTokenKey(key), CreatedTime: now, AccessedTime: now, Key: key, Status: common.TokenStatusEnabled}
		configureParentKey(t, item)
		if err := creditParentKey(t, item.Quota); err != nil {
			return err
		}
		if err := creditWalletTx(tx, w, item.Quota); err != nil {
			return err
		}
		if err := tx.Create(t).Error; err != nil {
			return err
		}
		item.TokenID = t.Id
		item.Mask = t.ManagedMask
		item.CredentialVersion = t.CredentialVersion
		item.ConfigVersion, err = parentKeyConfigVersion(t)
		if err != nil {
			return err
		}
		secret = "sk-" + key
	} else {
		if err := adjustParentQuota(&b.PendingQuota, item.Quota); err != nil {
			return err
		}
		if item.Quota > parentMaxLegacyQuota {
			return ErrParentAmount
		}
		secret = common.GetUUID()
		r := Redemption{UserId: w.Id, ParentID: o.ParentID, ManagedOrder: o.OrderID, ManagedGroup: item.GroupName, Name: item.Note, Key: secret, Quota: int(item.Quota), CreatedTime: now, ExpiredTime: item.ExpiresAt, Status: common.RedemptionCodeStatusEnabled}
		if err := tx.Create(&r).Error; err != nil {
			return err
		}
		item.CodeID = r.Id
		item.Mask = MaskTokenKey(secret)
	}
	item.DeliveryUntil = now + int64(parentDeliveryWindow/time.Second)
	if item.ExpiresAt != 0 && item.ExpiresAt < item.DeliveryUntil {
		item.DeliveryUntil = item.ExpiresAt
	}
	return storeParentDelivery(tx, item, secret)
}

func configureParentKey(t *Token, item *ParentOrderItem) {
	t.Name = item.Note
	if t.Name == "" {
		t.Name = "Key " + item.OrderID[:8]
	}
	t.ManagedGroup = item.GroupName
	t.ModelLimits = item.ModelLimits
	t.ModelLimitsEnabled = t.ModelLimits != ""
	t.LowPoints = item.LowPoints
	t.ExpiredTime = item.ExpiresAt
	if t.ExpiredTime == 0 {
		t.ExpiredTime = -1
	}
}

func (o *ParentOrder) modifyKey(tx *gorm.DB, w *User, t *Token, item *ParentOrderItem, e *ParentEntry) error {
	switch o.Action {
	case parentAddQuota:
		if err := creditParentKey(t, item.Quota); err != nil {
			return err
		}
		e.Quota = -item.Quota
		e.AvailableDelta = e.Quota
		if err := creditWalletTx(tx, w, item.Quota); err != nil {
			return err
		}
	case parentReclaimKey:
		if int64(t.RemainQuota) != item.Quota {
			return ErrParentAsset
		}
		if err := debitWalletTx(tx, w, item.Quota); err != nil {
			return err
		}
		oldVersion := t.CredentialVersion
		t.RemainQuota = 0
		t.ManagedStatus = "closed"
		t.Status = common.TokenStatusDisabled
		t.CredentialVersion++
		result := tx.Model(t).Where("parent_id = ? AND credential_version = ?", t.ParentID, oldVersion).
			Select("RemainQuota", "Status", "ManagedStatus", "CredentialVersion").Updates(t)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrParentAsset
		}
		if err := RevokeParentDelivery(tx, t.Id); err != nil {
			return err
		}
		e.Quota = item.Quota
		e.AvailableDelta = item.Quota
		return nil
	case parentArchiveKey, parentUnarchiveKey:
		t.Archived = o.Action == parentArchiveKey
	case parentResetKey:
		return resetParentKey(tx, t, item)
	case parentPauseKey:
		t.ManagedStatus = "paused"
		t.Status = common.TokenStatusDisabled
	case parentResumeKey:
		if t.ExpiredTime != -1 && t.ExpiredTime <= common.GetTimestamp() {
			return ErrParentAsset
		}
		t.ManagedStatus = "active"
		t.Status = common.TokenStatusEnabled
		if t.RemainQuota <= 0 {
			t.Status = common.TokenStatusExhausted
		}
	case parentEditKey:
		configureParentKey(t, item)
		if t.ManagedStatus == "active" && t.Status == common.TokenStatusExpired {
			t.Status = common.TokenStatusExhausted
		}
		restoreExhausted(t, false)
	default:
		return ErrParentRequest
	}
	return saveParentKey(tx, t)
}

func releaseParentCodeTx(tx *gorm.DB, b *ParentBalance, code *Redemption, reason string) error {
	if err := adjustParentQuota(&b.PendingQuota, -int64(code.Quota)); err != nil {
		return err
	}
	result := tx.Model(code).Where("status = ?", common.RedemptionCodeStatusEnabled).Updates(map[string]any{"status": common.RedemptionCodeStatusDisabled, "release_reason": reason})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrParentAsset
	}
	return tx.Where("code_id = ?", code.Id).Delete(&ParentDelivery{}).Error
}

func expireParentCode(code Redemption) error {
	return parentDB().Transaction(func(tx *gorm.DB) error {
		if _, err := parentAccountTx(tx, code.ParentID); err != nil {
			return err
		}
		b, err := parentBalanceTx(tx, code.ParentID)
		if err != nil {
			return err
		}
		current, err := findParentCodeTx(tx, code.ParentID, code.Id)
		if err != nil {
			return err
		}
		if current.Status != common.RedemptionCodeStatusEnabled || current.ExpiredTime <= 0 || current.ExpiredTime > common.GetTimestamp() {
			return nil
		}
		if err := releaseParentCodeTx(tx, b, current, "expired"); err != nil {
			return err
		}
		q := int64(current.Quota)
		if err := adjustParentQuota(&b.AvailableQuota, q); err != nil {
			return err
		}
		if err := b.save(tx); err != nil {
			return err
		}
		return b.entry(tx, ParentEntry{OrderID: "expiry_" + strconv.Itoa(code.Id), CodeID: code.Id, Action: "expired", Quota: q, AvailableDelta: q})
	})
}
