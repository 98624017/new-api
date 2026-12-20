package model

import (
	"crypto/hmac"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	parentSetupLifetime = 30 * time.Minute
	parentFundsLifetime = 2 * time.Minute
	parentSudoWindow    = 15 * time.Minute
	parentLockout       = 15 * time.Minute
	parentAttemptLimit  = 5
)

func IssueParentSetupCode(parentID, version, actorID int) (string, int64, error) {
	if parentID <= 0 || version <= 0 || actorID <= 0 {
		return "", 0, ErrParentInvalid
	}
	code, err := common.GenerateRandomCharsKey(24)
	if err != nil {
		return "", 0, err
	}
	expires := time.Now().Add(parentSetupLifetime).Unix()
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		var a ParentAccount
		if err := lockForUpdate(tx).Where("id = ?", parentID).Take(&a).Error; err != nil {
			return err
		}
		if a.Frozen {
			return ErrParentAccessDenied
		}
		if a.Version != version {
			return ErrParentChanged
		}
		if err := tx.Model(&a).Updates(map[string]any{
			"setup_digest": a.setupCodeDigest(code), "setup_expires_at": expires,
		}).Error; err != nil {
			return err
		}
		return RecordParentAudit(tx, parentID, actorID, "parent.setup.issue", "", "ok")
	})
	if err != nil {
		return "", 0, err
	}
	return code, expires, nil
}

func (a *ParentAccount) setupCodeDigest(code string) string {
	return parentAccessDigest(fmt.Sprintf("setup\n%d\n%d\n%s", a.ID, a.Version, code))
}

// 只向已认证的持有人返回资金验证的解锁时间，不披露邮箱登录的失败状态。
type ParentFundsLockedError struct {
	Until int64
}

func (e *ParentFundsLockedError) Error() string { return ErrParentRateLimited.Error() }
func (e *ParentFundsLockedError) Unwrap() error { return ErrParentRateLimited }

func (a *ParentAccount) checkFundsLock(now int64) error {
	if a.LockedUntil > now {
		return &ParentFundsLockedError{Until: a.LockedUntil}
	}
	return nil
}

func (a *ParentAccount) recordFundsFailure(tx *gorm.DB, action string, now int64) (int64, error) {
	count, until := a.FailedAttempts+1, int64(0)
	if count >= parentAttemptLimit {
		count, until = 0, now+int64(parentLockout/time.Second)
		if err := tx.Model(&ParentSession{}).Where("parent_id = ?", a.ID).Update("funds_unlocked_until", 0).Error; err != nil {
			return 0, err
		}
	}
	if err := tx.Model(a).Updates(map[string]any{"failed_attempts": count, "locked_until": until}).Error; err != nil {
		return 0, err
	}
	return until, RecordParentAudit(tx, a.ID, 0, action, "", "denied")
}

// A denied password attempt must commit its failure counter without committing
// any writes in the caller's separate ledger transaction.
func checkParentFunds(p ParentPrincipal, action string, check func(*ParentAccount) bool, grant func(*gorm.DB, *ParentAccount) error) error {
	var denied error
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := LockParentAccount(tx, p)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if denied = a.checkFundsLock(now); denied != nil {
			return RecordParentAudit(tx, p.ParentID, 0, action, "", "limited")
		}
		if !check(a) {
			denied = ErrParentFundsDenied
			until, err := a.recordFundsFailure(tx, action, now)
			if until > now {
				denied = &ParentFundsLockedError{Until: until}
			}
			return err
		}
		if err := grant(tx, a); err != nil {
			return err
		}
		if a.FailedAttempts != 0 || a.LockedUntil != 0 {
			if err := tx.Model(a).Updates(map[string]any{"failed_attempts": 0, "locked_until": 0}).Error; err != nil {
				return err
			}
		}
		return RecordParentAudit(tx, a.ID, 0, action, "", "ok")
	})
	if err != nil {
		return err
	}
	return denied
}

func SetParentPassword(p ParentPrincipal, code, password string) error {
	if len(password) < 8 || len(password) > 72 || len(code) > 128 {
		return ErrParentInvalid
	}
	hash, err := common.Password2Hash(password)
	if err != nil {
		return err
	}
	return checkParentFunds(p, "parent.setup.consume", func(a *ParentAccount) bool {
		return a.SetupExpiresAt > time.Now().Unix() && a.SetupDigest != "" &&
			hmac.Equal([]byte(a.SetupDigest), []byte(a.setupCodeDigest(code)))
	}, func(tx *gorm.DB, a *ParentAccount) error {
		result := tx.Model(a).Where("setup_digest = ? AND funds_version = ?", a.SetupDigest, p.FundsVersion).
			Updates(map[string]any{"setup_digest": "", "setup_expires_at": 0, "password_hash": hash, "funds_version": p.FundsVersion + 1})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrParentFundsDenied
		}
		return tx.Model(&ParentSession{}).Where("parent_id = ?", a.ID).Update("funds_unlocked_until", 0).Error
	})
}

func parentFundsDigest(p ParentPrincipal, orderID, digest, proof string) string {
	return parentAccessDigest(fmt.Sprintf("funds\n%d\n%d\n%d\n%s\n%s\n%s\n%s", p.ParentID, p.Version, p.FundsVersion, p.SessionID, parentAccessDigest(orderID), parentAccessDigest(digest), proof))
}

type parentFundsMode uint8

const (
	parentFundsSession parentFundsMode = iota
	parentFundsPassword
	parentFundsExempt
	parentFundsFirstExtract
)

func (p ParentPrincipal) authorizeFunds(target, digest, password string, mode parentFundsMode) (string, error) {
	if p.rootID != 0 || mode == parentFundsExempt || (password == "" && mode != parentFundsPassword) {
		return "", nil
	}
	return AuthorizeParentFunds(p, target, digest, password)
}

func AuthorizeParentFunds(p ParentPrincipal, orderID, digest, password string) (string, error) {
	if orderID == "" || digest == "" || len(password) > 72 {
		return "", ErrParentFundsDenied
	}
	proof, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		return "", err
	}
	var snapshot ParentAccount
	if err := DB.Select("password_hash", "locked_until").Where("id = ?", p.ParentID).Take(&snapshot).Error; err != nil {
		return "", err
	}
	// 验密在锁外执行。交易内必须重新比对密码版本、哈希及失败限制。
	valid := snapshot.LockedUntil <= time.Now().Unix() && snapshot.PasswordHash != "" &&
		common.ValidatePasswordAndHash(password, snapshot.PasswordHash)
	err = checkParentFunds(p, "parent.funds.authorize", func(a *ParentAccount) bool {
		return valid && a.PasswordHash == snapshot.PasswordHash
	}, func(tx *gorm.DB, a *ParentAccount) error {
		return tx.Create(&ParentTicket{Digest: parentFundsDigest(p, orderID, digest, proof), ExpiresAt: time.Now().Add(parentFundsLifetime).Unix()}).Error
	})
	if err != nil {
		return "", err
	}
	return proof, nil
}

func ConsumeParentFunds(tx *gorm.DB, p ParentPrincipal, orderID, digest, proof string) error {
	a, err := LockParentAccount(tx, p)
	if err != nil {
		return err
	}
	if err := a.checkFundsLock(time.Now().Unix()); err != nil {
		return err
	}
	if len(proof) != 48 || orderID == "" || digest == "" {
		return ErrParentFundsDenied
	}
	if err := consumeParentTicket(tx, parentFundsDigest(p, orderID, digest, proof), ErrParentFundsDenied); err != nil {
		return err
	}
	// 解锁与订单、交付或取密审计一起提交，业务回滚时不产生额外权限。
	until := min(time.Now().Add(parentSudoWindow).Unix(), p.ExpiresAt)
	return tx.Model(&ParentSession{}).Where("id = ?", p.SessionID).Update("funds_unlocked_until", until).Error
}
