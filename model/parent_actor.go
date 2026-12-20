package model

import (
	"errors"

	"gorm.io/gorm"
)

const (
	parentActorRoot   = "root"
	parentActorPortal = "parent"
)

var ErrParentFrozen = errors.New("管理已冻结，仅可查账、停用子 Key 或解除冻结")

// 超管使用自己的登录会话和逐次验证。只从服务端已验证的会话取得操作者身份。
func ParentRootPrincipal(rootID int, session string, parentID, version int) (ParentPrincipal, error) {
	if rootID <= 0 || session == "" || parentID <= 0 || version <= 0 {
		return ParentPrincipal{}, ErrParentRequest
	}
	var a ParentAccount
	if err := parentDB().Select("billing_user_id", "version").First(&a, parentID).Error; err != nil {
		return ParentPrincipal{}, err
	}
	if a.Version != version {
		return ParentPrincipal{}, ErrParentChanged
	}
	return ParentPrincipal{rootID: rootID, ParentID: parentID, Version: version, BillingUserID: a.BillingUserID,
		SessionID: parentAccessDigest("root\n" + session)}, nil
}

func (p ParentPrincipal) actor() (string, int) {
	if p.rootID > 0 {
		return parentActorRoot, p.rootID
	}
	return parentActorPortal, p.ParentID
}

func (p ParentPrincipal) RecordAudit(tx *gorm.DB, action, target, result string) error {
	kind, id := p.actor()
	return tx.Create(&ParentAudit{ParentID: p.ParentID, ActorType: kind, ActorID: id, Action: action, Target: target, Result: result}).Error
}

func (p ParentPrincipal) ownsOrder(o *ParentOrder) bool {
	kind, id := p.actor()
	if o.ParentID != p.ParentID {
		return false
	}
	// 历史待确认单只有门户来源，保留原会话的处理资格。
	if o.ActorType == "" {
		return p.rootID == 0 && o.SessionID == p.SessionID
	}
	return o.ActorType == kind && o.ActorID == id
}

func (p ParentPrincipal) lockAction(tx *gorm.DB, action string) (*ParentAccount, error) {
	if p.rootID == 0 {
		return LockParentAccount(tx, p)
	}
	switch action {
	case parentIssueKey, parentAddQuota, parentResetKey, parentPauseKey, parentResumeKey, parentArchiveKey, parentUnarchiveKey, "key-copy", "order-close":
	default:
		return nil, ErrParentRequest
	}
	a, err := parentAccountTx(tx, p.ParentID)
	if err != nil {
		return nil, err
	}
	if a.Version != p.Version || a.BillingUserID != p.BillingUserID {
		return nil, ErrParentChanged
	}
	if a.Frozen && action != parentPauseKey {
		return nil, ErrParentFrozen
	}
	return a, nil
}
