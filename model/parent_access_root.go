package model

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const parentRootProofLifetime = time.Minute

func rootActionDigest(actorID int, session, path, digest, raw string) string {
	return parentAccessDigest(fmt.Sprintf("parent.root\n%d\n%s\n%s\n%s\n%s", actorID, session, path, digest, raw))
}

func CreateParentRootProof(actorID int, session, path, digest string, verifiedAt int64) (string, error) {
	now := time.Now().Unix()
	if actorID <= 0 || session == "" || verifiedAt > now || verifiedAt <= now-int64(parentRootProofLifetime/time.Second) {
		return "", ErrParentAccessDenied
	}
	raw, err := common.GenerateRandomCharsKey(48)
	if err != nil {
		return "", err
	}
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		nonce := fmt.Sprintf("%d/%d", actorID, verifiedAt)
		expiresAt := verifiedAt + int64(parentRootProofLifetime/time.Second)
		if err := ConsumeParentNonce(tx, "parent.root.factor", nonce, expiresAt); err != nil {
			return err
		}
		proof := ParentTicket{Digest: rootActionDigest(actorID, session, path, digest, raw), ExpiresAt: expiresAt}
		if err := tx.Create(&proof).Error; err != nil {
			return err
		}
		return RecordParentAudit(tx, 0, actorID, "parent.root.verify", path, "ok")
	})
	if err != nil {
		return "", err
	}
	return raw, nil
}

func ConsumeParentRootProof(actorID int, session, path, digest, raw string) error {
	if actorID <= 0 || session == "" || len(raw) != 48 {
		return ErrParentAccessDenied
	}
	return consumeParentTicket(parentDB(), rootActionDigest(actorID, session, path, digest, raw), ErrParentAccessDenied)
}
