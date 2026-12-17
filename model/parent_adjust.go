package model

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

type ParentAdjustment struct {
	ParentID    int    `json:"parent_id"`
	Action      string `json:"action"`
	Reference   string `json:"reference"`
	Reason      string `json:"reason"`
	RateVersion string `json:"rate_version"`
	Points      string `json:"points"`
}

func validParentReceipt(actor int, reference, reason string) bool {
	return actor > 0 && parentReference.MatchString(reference) && parentTextOK(reason, 160) && strings.TrimSpace(reason) != ""
}

func recordParentReceipt(tx *gorm.DB, actor, parentID int, action, ref string, in any) (bool, error) {
	digest, err := parentDigest(in)
	if err != nil {
		return false, err
	}
	var old ParentReceipt
	err = lockForUpdate(tx).Where("reference = ?", ref).First(&old).Error
	if err == nil {
		if old.ParentID != parentID || old.Digest != digest || old.Action != action {
			return false, ErrParentOrder
		}
		return true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	return false, tx.Create(&ParentReceipt{ParentID: parentID, Reference: ref, Digest: digest, ActorID: actor, Action: action}).Error
}

func AdjustParentBalance(actor int, in ParentAdjustment) error {
	if !validParentReceipt(actor, in.Reference, in.Reason) || in.ParentID <= 0 {
		return ErrParentRequest
	}
	q, err := quoteParentPoints(in.Points, in.RateVersion)
	if err != nil {
		return err
	}
	switch in.Action {
	case "deposit", "credit":
	case "debit":
		q = -q
	default:
		return ErrParentRequest
	}
	return parentDB().Transaction(func(tx *gorm.DB) error {
		if _, err := parentAccountTx(tx, in.ParentID); err != nil {
			return err
		}
		replay, err := recordParentReceipt(tx, actor, in.ParentID, in.Action, in.Reference, in)
		if err != nil || replay {
			return err
		}
		if in.RateVersion != ParentRateVersion() {
			return ErrParentRate
		}
		b, err := parentBalanceTx(tx, in.ParentID)
		if err != nil {
			return err
		}
		if b.Blocked {
			return ErrParentBlocked
		}
		if err := adjustParentQuota(&b.AvailableQuota, q); err != nil {
			return err
		}
		if err := b.save(tx); err != nil {
			return err
		}
		if err := b.entry(tx, ParentEntry{OrderID: in.Reference, ActorType: parentActorRoot, ActorID: actor, Quota: q, AvailableDelta: q, Action: in.Action, Note: in.Reason}); err != nil {
			return err
		}
		return RecordParentAudit(tx, in.ParentID, actor, in.Action, in.Reference, "ok")
	})
}
