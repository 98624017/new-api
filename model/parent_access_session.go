package model

import (
	"crypto/hmac"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ParentSessionLifetime = 72 * time.Hour
	ParentServiceSkew     = time.Minute
	parentLoginWindow     = 15 * time.Minute
	parentLoginFailures   = 5
)

type ParentLoginFailure struct {
	ID        int64  `gorm:"primaryKey"`
	Subject   string `gorm:"size:64;index"`
	CreatedAt int64  `gorm:"index"`
}

type ParentSession struct {
	ID                 string `gorm:"primaryKey;size:64"`
	Login              string `gorm:"uniqueIndex;size:64;not null"`
	ParentID           int    `gorm:"not null;index"`
	Version            int
	Origin             string `gorm:"size:191"`
	EntryVersion       int
	VerifiedAt         int64
	ExpiresAt          int64 `gorm:"index"`
	FundsUnlockedUntil int64
	Revoked            bool
}

type ParentPrincipal struct {
	rootID             int
	ParentID           int
	BillingUserID      int
	Version            int
	FundsVersion       int
	SessionID          string
	Origin             string
	EntryVersion       int
	ExpiresAt          int64
	FundsUnlockedUntil int64
}

type ParentIdentity struct {
	Email      string
	Origin     string
	ServiceID  string
	Audience   string
	VerifiedAt int64
	Session    string
	CSRF       string
}

type ParentTicket struct {
	Digest    string `gorm:"primaryKey;size:64"`
	ExpiresAt int64  `gorm:"index"`
	Used      bool
}

func ConsumeParentNonce(tx *gorm.DB, purpose, nonce string, expiresAt int64) error {
	digest := parentAccessDigest(purpose + "\n" + nonce)
	now := time.Now().Unix()
	if expiresAt <= now {
		return ErrParentAccessDenied
	}
	if err := tx.Where("expires_at <= ?", now).Delete(&ParentTicket{}).Error; err != nil {
		return err
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ParentTicket{Digest: digest, ExpiresAt: expiresAt}).Error; err != nil {
		return err
	}
	return consumeParentTicket(tx, digest, ErrParentAccessDenied)
}

func consumeParentTicket(tx *gorm.DB, digest string, rejected error) error {
	result := tx.Model(&ParentTicket{}).Where("digest = ? AND used = ? AND expires_at > ?", digest, false, time.Now().Unix()).Update("used", true)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return rejected
	}
	return nil
}

func parentSessionEntry(tx *gorm.DB, id ParentIdentity) (ParentEntrance, error) {
	var entry ParentEntrance
	err := lockForUpdate(tx).Where("origin = ? AND enabled = ?", id.Origin, true).Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return entry, ErrParentAccessDenied
	}
	if err != nil {
		return entry, err
	}
	if entry.Origin != id.Origin || entry.Audience != id.Audience || entry.ServiceID != id.ServiceID || id.VerifiedAt <= entry.VerifiedAfter {
		return entry, ErrParentAccessDenied
	}
	return entry, nil
}

func (id ParentIdentity) CSRFToken() string {
	return parentAccessDigest("csrf\n" + id.Session)
}

func OpenParentSession(id ParentIdentity, allowNew, write bool) (ParentPrincipal, *ParentAccount, string, error) {
	if id.Origin == "" || id.Origin != ParentManageOrigin() {
		return ParentPrincipal{}, nil, "", ErrParentAccessDenied
	}
	if !allowNew || id.Session != "" || write {
		return openParentSession(id, allowNew, write)
	}
	subject := parentAccessDigest("login-failure\n" + id.Origin + "\n" + id.Email)
	since := time.Now().Add(-parentLoginWindow).Unix()
	var count int64
	if err := DB.Model(&ParentLoginFailure{}).Where("subject = ? AND created_at > ?", subject, since).Count(&count).Error; err != nil {
		return ParentPrincipal{}, nil, "", err
	}
	if count >= parentLoginFailures {
		return ParentPrincipal{}, nil, "", ErrParentRateLimited
	}
	p, a, raw, err := openParentSession(id, allowNew, write)
	if errors.Is(err, ErrParentAccessDenied) {
		if recordErr := DB.Create(&ParentLoginFailure{Subject: subject}).Error; recordErr != nil {
			return ParentPrincipal{}, nil, "", recordErr
		}
	}
	return p, a, raw, err
}

func openParentSession(id ParentIdentity, allowNew, write bool) (ParentPrincipal, *ParentAccount, string, error) {
	var p ParentPrincipal
	var a ParentAccount
	now := time.Now().Unix()
	if id.VerifiedAt <= now-int64(ParentSessionLifetime/time.Second) || id.VerifiedAt > now ||
		(id.Session == "" && (!allowNew || write)) || (write && !hmac.Equal([]byte(id.CSRFToken()), []byte(id.CSRF))) {
		return p, nil, "", ErrParentAccessDenied
	}
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		entry, err := parentSessionEntry(tx, id)
		if err != nil {
			return err
		}
		err = lockForUpdate(tx).Where("email = ?", id.Email).Take(&a).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrParentAccessDenied
		}
		if err != nil {
			return err
		}
		if a.Email != id.Email || !a.AccessEnabled() || id.VerifiedAt <= a.VerifiedAfter {
			return ErrParentAccessDenied
		}
		s := ParentSession{}
		if id.Session == "" {
			subject := parentAccessDigest("login-failure\n" + id.Origin + "\n" + id.Email)
			if err := tx.Where("subject = ? OR created_at <= ?", subject, now-int64(parentLoginWindow/time.Second)).Delete(&ParentLoginFailure{}).Error; err != nil {
				return err
			}
			raw, err := common.GenerateRandomCharsKey(48)
			if err != nil {
				return err
			}
			id.Session = raw
			// 一个实际收码周期只允许建会话一次。应用 JWT 重签不改变登录标识。
			s = ParentSession{ID: parentAccessDigest(raw), ParentID: a.ID, Origin: entry.Origin, EntryVersion: entry.Version,
				Version: a.Version, VerifiedAt: id.VerifiedAt, ExpiresAt: id.VerifiedAt + int64(ParentSessionLifetime/time.Second),
				Login: parentAccessDigest(fmt.Sprintf("login\n%d\n%d", a.ID, id.VerifiedAt))}
			if err := tx.Where("expires_at <= ?", now).Delete(&ParentSession{}).Error; err != nil {
				return err
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&s).Error; err != nil {
				return err
			}
			var saved ParentSession
			if err := tx.Where("login = ?", s.Login).Take(&saved).Error; err != nil {
				return err
			}
			if saved.ID != s.ID {
				return ErrParentAccessDenied
			}
			if err := RecordParentAudit(tx, a.ID, 0, "parent.login", "", "ok"); err != nil {
				return err
			}
		} else {
			if err := tx.Where("id = ?", parentAccessDigest(id.Session)).Take(&s).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrParentAccessDenied
				}
				return err
			}
			if s.ParentID != a.ID || s.Version != a.Version || s.Origin != id.Origin || s.EntryVersion != entry.Version ||
				s.VerifiedAt != id.VerifiedAt || s.ExpiresAt <= now || s.Revoked {
				return ErrParentAccessDenied
			}
		}
		p = ParentPrincipal{ParentID: a.ID, BillingUserID: a.BillingUserID, Version: a.Version, FundsVersion: a.FundsVersion, SessionID: s.ID, Origin: s.Origin, EntryVersion: s.EntryVersion, ExpiresAt: s.ExpiresAt, FundsUnlockedUntil: s.FundsUnlockedUntil}
		return nil
	})
	if err != nil {
		return ParentPrincipal{}, nil, "", err
	}
	return p, &a, id.Session, nil
}

// LockParentAccount rechecks revocation in the caller's transaction before a write.
func LockParentAccount(tx *gorm.DB, p ParentPrincipal) (*ParentAccount, error) {
	if p.ParentID <= 0 || p.SessionID == "" || p.ExpiresAt <= time.Now().Unix() || p.Origin == "" || p.Origin != ParentManageOrigin() {
		return nil, ErrParentAccessDenied
	}
	// 使用验过的入口定位首把锁，避免 MySQL RR 在等待账户锁前建立旧快照。
	var s ParentSession
	var entry ParentEntrance
	var a ParentAccount
	for _, query := range []func() error{
		func() error {
			return lockForUpdate(tx).Where("origin = ? AND version = ? AND enabled = ?", p.Origin, p.EntryVersion, true).Take(&entry).Error
		},
		func() error { return lockForUpdate(tx).Where("id = ?", p.ParentID).Take(&a).Error },
		func() error { return lockForUpdate(tx).Where("id = ?", p.SessionID).Take(&s).Error },
	} {
		if err := query(); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrParentAccessDenied
			}
			return nil, err
		}
	}
	if !a.AccessEnabled() || a.BillingUserID != p.BillingUserID || a.Version != p.Version || a.FundsVersion != p.FundsVersion ||
		s.Origin != entry.Origin || s.EntryVersion != entry.Version || s.ParentID != p.ParentID || s.Version != p.Version ||
		s.Revoked || s.ExpiresAt <= time.Now().Unix() || s.ExpiresAt != p.ExpiresAt {
		return nil, ErrParentAccessDenied
	}
	return &a, nil
}

func (a *ParentAccount) requireFunds(tx *gorm.DB, p ParentPrincipal, target, digest, proof string, mode parentFundsMode) error {
	if p.rootID != 0 || mode == parentFundsExempt {
		return nil
	}
	if proof != "" {
		return ConsumeParentFunds(tx, p, target, digest, proof)
	}
	// 冷却期覆盖首取和所有已解锁会话。
	now := time.Now().Unix()
	if err := a.checkFundsLock(now); err != nil {
		return err
	}
	if mode == parentFundsPassword {
		return ErrParentFundsDenied
	}
	if mode == parentFundsFirstExtract {
		return nil
	}
	var s ParentSession
	if err := lockForUpdate(tx).Select("funds_unlocked_until").Where("id = ?", p.SessionID).Take(&s).Error; err != nil {
		return err
	}
	if s.FundsUnlockedUntil <= now {
		return ErrParentFundsDenied
	}
	return nil
}

func LockParentFunds(p ParentPrincipal) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if _, err := LockParentAccount(tx, p); err != nil {
			return err
		}
		if err := tx.Model(&ParentSession{}).Where("id = ?", p.SessionID).Update("funds_unlocked_until", 0).Error; err != nil {
			return err
		}
		return RecordParentAudit(tx, p.ParentID, 0, "parent.funds.lock", "", "ok")
	})
}

func CloseParentSession(p ParentPrincipal) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if _, err := LockParentAccount(tx, p); err != nil {
			return err
		}
		if err := tx.Model(&ParentSession{}).Where("id = ?", p.SessionID).Update("revoked", true).Error; err != nil {
			return err
		}
		return RecordParentAudit(tx, p.ParentID, 0, "parent.logout", "", "ok")
	})
}
