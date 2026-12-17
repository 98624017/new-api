package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrChannelKeyCodeInvalid = errors.New("channel key verification code is invalid")

// VerifyChannelKeyCode issues one proof for a valid TOTP or backup code.
func (t *TwoFA) VerifyChannelKeyCode(channelID int, sessionID, code string) (string, error) {
	if !t.IsEnabled || t.Secret == "" || t.IsLocked() {
		return "", ErrChannelKeyCodeInvalid
	}
	if numeric, err := common.ValidateNumericCode(code); err == nil {
		valid, err := t.ValidateTOTPAndUpdateUsage(numeric)
		if err != nil {
			return "", err
		}
		if !valid {
			return "", ErrChannelKeyCodeInvalid
		}
		return IssueChannelKeyProof(t.UserId, channelID, sessionID, t.channelKeyFactorID("totp:"+numeric))
	}

	if !common.ValidateBackupCode(code) {
		return "", ErrChannelKeyCodeInvalid
	}
	matched, err := findUnusedBackupCode(t.UserId, code)
	if err != nil {
		return "", err
	}
	if matched == nil {
		if err := t.IncrementFailedAttempts(); err != nil {
			return "", err
		}
		return "", ErrChannelKeyCodeInvalid
	}
	factorID := t.channelKeyFactorID("backup:" + common.NormalizeBackupCode(code))
	return issueChannelKeyProof(t.UserId, channelID, sessionID, factorID, func(tx *gorm.DB) error {
		consumed, err := matched.consume(tx)
		if err != nil {
			return err
		}
		if !consumed {
			return ErrChannelKeyCodeInvalid
		}
		now := time.Now()
		err = lockForUpdate(tx).Select("id").
			Where("id = ? AND is_enabled = ? AND (locked_until IS NULL OR locked_until <= ?)", t.Id, true, now).
			Take(&TwoFA{}).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrChannelKeyCodeInvalid
		}
		if err != nil {
			return err
		}
		return tx.Model(&TwoFA{}).Where("id = ?", t.Id).
			Updates(map[string]any{"failed_attempts": 0, "locked_until": nil, "last_used_at": now}).Error
	})
}

// The enrolled secret protects the low-entropy code from offline guessing, and
// the canonical factor identity stays stable across channels and browser sessions.
func (t *TwoFA) channelKeyFactorID(normalizedFactor string) string {
	mac := hmac.New(sha256.New, []byte(t.Secret))
	fmt.Fprintf(mac, "channel-key:%d:%s", t.UserId, normalizedFactor)
	return hex.EncodeToString(mac.Sum(nil))
}
