package model

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ParentDirectoryLock struct {
	ID        int    `gorm:"primaryKey;autoIncrement:false"`
	Owner     string `gorm:"size:64"`
	ExpiresAt int64
}

type ParentBindingRequest struct {
	RequestID       string `json:"request_id" gorm:"primaryKey;size:64"`
	ChannelID       string `json:"channel_id" gorm:"size:128"`
	ParentID        int    `json:"parent_id"`
	ActorID         int    `json:"actor_id"`
	ExpectedVersion int    `json:"expected_version"`
	PendingRequest  string `json:"-" gorm:"size:64"`
	Conflicted      bool   `json:"-" gorm:"not null"`
	Version         int    `json:"version"`
	CreatedAt       int64  `json:"created_at"`
}

func ParentAccessModels() []interface{} {
	return []interface{}{&ParentAccount{}, &ParentEntrance{}, &ParentSession{}, &ParentTicket{}, &ParentAudit{}, &ParentDirectoryLock{}, &ParentBindingRequest{}, &ParentLoginFailure{}}
}

func (a *ParentAccount) setPendingChannel(profile ParentProfile) {
	a.ChannelConflict = false
	a.PendingChannelID = profile.ChannelID
	a.PendingChannelVersion = profile.ChannelVersion
	a.PendingChannelRequest = ""
	if profile.ChannelID != "" {
		a.PendingChannelRequest = common.GetUUID()
	}
}

// 修改资料的超管可以变化。重放已经出站的绑定时仍须使用原请求中的操作者。
func (a *ParentAccount) PendingBinding() (ParentBindingRequest, error) {
	req := ParentBindingRequest{RequestID: a.PendingChannelRequest, ChannelID: a.PendingChannelID,
		ParentID: a.ID, ActorID: a.AuthorityActorID, ExpectedVersion: a.PendingChannelVersion}
	if req.RequestID == "" || req.ChannelID == "" || a.ChannelConflict || !a.AccessEnabled() {
		return ParentBindingRequest{}, ErrParentChanged
	}
	var saved ParentBindingRequest
	result := DB.Select("actor_id").Where("request_id = ? AND parent_id = ?", req.RequestID, a.ID).Limit(1).Find(&saved)
	if result.Error != nil {
		return ParentBindingRequest{}, result.Error
	}
	if result.RowsAffected > 0 {
		req.ActorID = saved.ActorID
	}
	return req, nil
}

// Changes are recorded before the internal request. A lost response can be
// recovered with the same request ID and cannot be replayed with new fields.
func BeginParentBinding(req ParentBindingRequest) (*ParentBindingRequest, error) {
	original := ParentBindingRequest{}
	req.PendingRequest, req.Conflicted = "", false
	err := DB.Transaction(func(tx *gorm.DB) error {
		if req.ParentID != 0 {
			var a ParentAccount
			if err := lockForUpdate(tx).Where("id = ?", req.ParentID).Take(&a).Error; err != nil {
				return err
			}
			if !a.AccessEnabled() {
				return ErrParentAccessDenied
			}
			// 仅收尾发送前已存在、指向同一渠道的待办。网络返回时不能清掉后续新申请。
			if a.PendingChannelID == req.ChannelID && req.ExpectedVersion >= a.PendingChannelVersion {
				req.PendingRequest = a.PendingChannelRequest
			}
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&req).Error; err != nil {
			return err
		}
		if err := tx.Where("request_id = ?", req.RequestID).Take(&original).Error; err != nil {
			return err
		}
		if original.Conflicted || original.ParentID != req.ParentID || original.ExpectedVersion != req.ExpectedVersion ||
			original.ActorID != req.ActorID || original.ChannelID != req.ChannelID || original.RequestID != req.RequestID {
			return ErrParentChanged
		}
		return RecordParentAudit(tx, req.ParentID, req.ActorID, "parent.binding.request", req.RequestID, "accepted")
	})
	if err != nil {
		return nil, err
	}
	return &original, nil
}

func RejectParentBinding(req ParentBindingRequest) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&req).Where("version = 0 AND conflicted = ?", false).Update("conflicted", true)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if req.ParentID > 0 {
			if err := tx.Model(&ParentAccount{}).Where("id = ? AND pending_channel_request = ?", req.ParentID, req.RequestID).
				Update("channel_conflict", true).Error; err != nil {
				return err
			}
		}
		return RecordParentAudit(tx, req.ParentID, req.ActorID, "parent.binding", req.RequestID, "conflict")
	})
}

func FinishParentBinding(req ParentBindingRequest, version int) error {
	if version != req.ExpectedVersion+1 || req.Conflicted {
		return ErrParentChanged
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&req).Where("version = 0 AND conflicted = ?", false).Update("version", version)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if req.ParentID > 0 {
			pending := req.PendingRequest
			if pending == "" {
				pending = req.RequestID
			}
			if err := tx.Model(&ParentAccount{}).Where("id = ? AND pending_channel_request = ? AND pending_channel_id = ?", req.ParentID, pending, req.ChannelID).
				Updates(map[string]any{"pending_channel_id": "", "pending_channel_request": "", "pending_channel_version": 0, "channel_conflict": false}).Error; err != nil {
				return err
			}
		}
		return RecordParentAudit(tx, req.ParentID, req.ActorID, "parent.binding", req.RequestID, "ok")
	})
}

// Access groups are replaced as a whole. Only one replica may reconcile
// the managed email set. Network requests do not hold any account row locks.
func SyncParentDirectory(apply func([]string) error) error {
	now := time.Now().Unix()
	owner := common.GetUUID()
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&ParentDirectoryLock{ID: 1}).Error; err != nil {
		return err
	}
	result := DB.Model(&ParentDirectoryLock{}).Where("id = 1 AND expires_at <= ?", now).
		Updates(map[string]any{"owner": owner, "expires_at": now + 60})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrParentChanged
	}
	err := replaceParentDirectory(owner, apply)
	release := DB.Model(&ParentDirectoryLock{}).Where("id = 1 AND owner = ?", owner).Updates(map[string]any{"owner": "", "expires_at": 0})
	return errors.Join(err, release.Error)
}

func replaceParentDirectory(owner string, apply func([]string) error) error {
	var accounts []ParentAccount
	if err := DB.Select("id", "email", "frozen", "version", "email_version").Order("id ASC").Find(&accounts).Error; err != nil {
		return err
	}
	emails := make([]string, 0, len(accounts))
	for _, a := range accounts {
		if !a.Frozen {
			emails = append(emails, a.Email)
		}
	}
	if err := apply(emails); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var lock ParentDirectoryLock
		if err := lockForUpdate(tx).Where("id = 1 AND owner = ? AND expires_at > ?", owner, time.Now().Unix()).Take(&lock).Error; err != nil {
			return err
		}
		for _, a := range accounts {
			if a.EmailVersion == a.Version {
				continue
			}
			if err := tx.Model(&ParentAccount{}).Where("id = ? AND version = ?", a.ID, a.Version).Update("email_version", a.Version).Error; err != nil {
				return err
			}
		}
		return RecordParentAudit(tx, 0, 0, "parent.directory", strconv.Itoa(len(emails)), "ok")
	})
}

func ConfirmParentAuthority(a *ParentAccount) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ParentAccount{}).Where("id = ? AND version = ?", a.ID, a.Version).Update("brand_version", a.Version)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrParentChanged
		}
		return RecordParentAudit(tx, a.ID, a.AuthorityActorID, "parent.authority", strconv.Itoa(a.Version), "ok")
	})
}
