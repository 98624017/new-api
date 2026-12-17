package model

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelKeyProofDB(t *testing.T) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "proofs.db") + "?_pragma=busy_timeout(5000)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previous := DB
	t.Cleanup(func() {
		DB = previous
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&ChannelKeyProof{}))
	DB = db
}

func channelKeyTestNonce(value byte) string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{value}, 32))
}

func TestChannelKeyProofScopeAndPurpose(t *testing.T) {
	setupChannelKeyProofDB(t)
	session, challenge := channelKeyTestNonce(1), channelKeyTestNonce(2)
	factor := strings.Repeat("a7", 32)
	require.NoError(t, RegisterChannelKeyChallenge(3, 7, session, challenge))
	proof, err := IssueChannelKeyProof(3, 7, session, factor)
	require.NoError(t, err)
	var stored []map[string]any
	require.NoError(t, DB.Model(&ChannelKeyProof{}).Find(&stored).Error)
	require.NotEmpty(t, stored)
	for _, secret := range []string{session, challenge, proof, factor} {
		assert.NotContains(t, fmt.Sprint(stored), secret)
	}
	assert.ErrorIs(t, ConsumeChannelKeyProof(3, 7, session, challenge), ErrChannelKeyProofInvalid)
	assert.ErrorIs(t, ConsumeChannelKeyChallenge(3, 7, session, proof), ErrChannelKeyProofInvalid)
	for _, wrong := range []struct {
		user, channel int
		session       string
	}{{4, 7, session}, {3, 8, session}, {3, 7, channelKeyTestNonce(3)}} {
		assert.ErrorIs(t, ConsumeChannelKeyProof(wrong.user, wrong.channel, wrong.session, proof), ErrChannelKeyProofInvalid)
		assert.ErrorIs(t, ConsumeChannelKeyChallenge(wrong.user, wrong.channel, wrong.session, challenge), ErrChannelKeyProofInvalid)
	}
	require.NoError(t, ConsumeChannelKeyProof(3, 7, session, proof))
	require.NoError(t, ConsumeChannelKeyChallenge(3, 7, session, challenge))
	assert.ErrorIs(t, ConsumeChannelKeyProof(3, 7, session, proof), ErrChannelKeyProofInvalid)
	assert.Error(t, RegisterChannelKeyChallenge(3, 7, session, challenge))
	assert.ErrorIs(t, ConsumeChannelKeyChallenge(3, 7, session, challenge), ErrChannelKeyProofInvalid)
}

func TestChannelKeyProofExpiryAndCleanup(t *testing.T) {
	setupChannelKeyProofDB(t)
	session, challenge := channelKeyTestNonce(1), channelKeyTestNonce(2)
	factor := strings.Repeat("a7", 32)
	require.NoError(t, RegisterChannelKeyChallenge(3, 7, session, challenge))
	proof, err := IssueChannelKeyProof(3, 7, session, factor)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&ChannelKeyProof{}).Where("expires_at > 0").Update("expires_at", 0).Error)
	assert.ErrorIs(t, ConsumeChannelKeyProof(3, 7, session, proof), ErrChannelKeyProofInvalid)
	assert.ErrorIs(t, ConsumeChannelKeyChallenge(3, 7, session, challenge), ErrChannelKeyProofInvalid)
	newProof, err := IssueChannelKeyProof(3, 7, session, factor)
	require.NoError(t, err)
	assert.NotEqual(t, proof, newProof)
	assert.NoError(t, ConsumeChannelKeyProof(3, 7, session, newProof))
	var expired int64
	require.NoError(t, DB.Model(&ChannelKeyProof{}).Where("expires_at = 0").Count(&expired).Error)
	assert.Zero(t, expired)
}

func TestChannelKeyProofRejectsMissingScopeAndRawFactors(t *testing.T) {
	setupChannelKeyProofDB(t)
	session := channelKeyTestNonce(1)
	for _, request := range []struct {
		user, channel int
		session       string
		factor        string
	}{{0, 7, session, ""}, {3, 0, session, ""}, {3, 7, "", ""}, {3, 7, session, "012345"}, {3, 7, session, "ABCD-1234"}} {
		proof, err := IssueChannelKeyProof(request.user, request.channel, request.session, request.factor)
		assert.Empty(t, proof)
		assert.ErrorIs(t, err, ErrChannelKeyProofInvalid)
	}
	assert.ErrorIs(t, RegisterChannelKeyChallenge(3, 7, session, "invalid"), ErrChannelKeyProofInvalid)
	assert.ErrorIs(t, ConsumeChannelKeyProof(3, 7, session, ""), ErrChannelKeyProofInvalid)
}

func raceChannelKeyRequests(t *testing.T, rejected error, request func(int) error) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			results <- request(i)
		}()
	}
	close(start)
	wins, denials := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			wins++
		case errors.Is(err, rejected):
			denials++
		default:
			assert.NoError(t, err)
		}
	}
	assert.Equal(t, 1, wins)
	assert.Equal(t, 1, denials)
}

func TestChannelKeyProofConcurrentUse(t *testing.T) {
	setupChannelKeyProofDB(t)
	sessions := []string{channelKeyTestNonce(1), channelKeyTestNonce(2)}
	factor := strings.Repeat("a7", 32)
	proofs := make([]string, 2)
	raceChannelKeyRequests(t, ErrChannelKeyFactorUsed, func(i int) error {
		proof, err := IssueChannelKeyProof(3, 7+i, sessions[i], factor)
		proofs[i] = proof
		return err
	})
	for i, proof := range proofs {
		if proof != "" {
			raceChannelKeyRequests(t, ErrChannelKeyProofInvalid, func(_ int) error {
				return ConsumeChannelKeyProof(3, 7+i, sessions[i], proof)
			})
		}
	}
	otherUserProof, err := IssueChannelKeyProof(4, 7, sessions[0], factor)
	require.NoError(t, err)
	assert.NoError(t, ConsumeChannelKeyProof(4, 7, sessions[0], otherUserProof))
	challenge := channelKeyTestNonce(3)
	require.NoError(t, RegisterChannelKeyChallenge(3, 7, sessions[0], challenge))
	raceChannelKeyRequests(t, ErrChannelKeyProofInvalid, func(_ int) error {
		return ConsumeChannelKeyChallenge(3, 7, sessions[0], challenge)
	})
}

func TestChannelKeyProofFailedIssuancePreservesFactor(t *testing.T) {
	setupChannelKeyProofDB(t)
	session, factor := channelKeyTestNonce(1), strings.Repeat("a7", 32)
	require.NoError(t, DB.Exec(`CREATE TRIGGER reject_proof BEFORE INSERT ON channel_key_proofs
		WHEN EXISTS (SELECT 1 FROM channel_key_proofs WHERE used = 1)
		BEGIN SELECT RAISE(ABORT, 'proof storage unavailable'); END`).Error)
	proof, err := IssueChannelKeyProof(3, 7, session, factor)
	require.Error(t, err)
	assert.Empty(t, proof)
	require.NoError(t, DB.Exec("DROP TRIGGER reject_proof").Error)
	proof, err = IssueChannelKeyProof(3, 7, session, factor)
	require.NoError(t, err)
	assert.NoError(t, ConsumeChannelKeyProof(3, 7, session, proof))
}

func channelKeyBackupFactor(t *testing.T) *TwoFA {
	t.Helper()
	setupChannelKeyProofDB(t)
	require.NoError(t, DB.AutoMigrate(&TwoFA{}, &TwoFABackupCode{}))
	factor := &TwoFA{UserId: 3, IsEnabled: true, Secret: "synthetic-test-factor-secret", FailedAttempts: 2}
	require.NoError(t, DB.Create(factor).Error)
	require.NoError(t, CreateBackupCodes(factor.UserId, []string{"ABCD-1234"}))
	return factor
}

func TestChannelKeyBackupCodeRollsBackWithFailedProof(t *testing.T) {
	factor := channelKeyBackupFactor(t)
	session := channelKeyTestNonce(7)
	require.NoError(t, DB.Exec(`CREATE TRIGGER reject_backup_proof BEFORE INSERT ON channel_key_proofs
		WHEN EXISTS (SELECT 1 FROM channel_key_proofs WHERE used = 1)
		BEGIN SELECT RAISE(ABORT, 'proof storage unavailable'); END`).Error)
	proof, err := factor.VerifyChannelKeyCode(8, session, "abcd1234")
	require.ErrorContains(t, err, "proof storage unavailable")
	assert.Empty(t, proof)
	unused, err := GetUnusedBackupCodeCount(factor.UserId)
	require.NoError(t, err)
	assert.Equal(t, 1, unused)
	stored, err := GetTwoFAByUserId(factor.UserId)
	require.NoError(t, err)
	assert.Nil(t, stored.LastUsedAt)
	assert.Equal(t, 2, stored.FailedAttempts)

	require.NoError(t, DB.Exec("DROP TRIGGER reject_backup_proof").Error)
	proof, err = factor.VerifyChannelKeyCode(8, session, "ABCD-1234")
	require.NoError(t, err)
	require.NoError(t, ConsumeChannelKeyProof(factor.UserId, 8, session, proof))
	stored, err = GetTwoFAByUserId(factor.UserId)
	require.NoError(t, err)
	assert.NotNil(t, stored.LastUsedAt)
	assert.Zero(t, stored.FailedAttempts)
}

func TestChannelKeyBackupCodeOnlyIssuesOneConcurrentProof(t *testing.T) {
	factor := channelKeyBackupFactor(t)
	proofs := make([]string, 2)
	raceChannelKeyRequests(t, ErrChannelKeyCodeInvalid, func(i int) error {
		requestFactor := *factor
		proof, err := requestFactor.VerifyChannelKeyCode(8+i, channelKeyTestNonce(byte(i)), "ABCD-1234")
		proofs[i] = proof
		return err
	})
	for i, proof := range proofs {
		if proof != "" {
			assert.NoError(t, ConsumeChannelKeyProof(factor.UserId, 8+i, channelKeyTestNonce(byte(i)), proof))
		}
	}
	unused, err := GetUnusedBackupCodeCount(factor.UserId)
	require.NoError(t, err)
	assert.Zero(t, unused)
}

func TestChannelKeyBackupCodeHonorsFactorLockout(t *testing.T) {
	factor := channelKeyBackupFactor(t)
	factor.FailedAttempts = common.MaxFailAttempts - 1
	require.NoError(t, factor.Update())
	session := channelKeyTestNonce(7)
	_, err := factor.VerifyChannelKeyCode(8, session, "WRNG-9999")
	require.ErrorIs(t, err, ErrChannelKeyCodeInvalid)
	current, err := GetTwoFAByUserId(factor.UserId)
	require.NoError(t, err)
	assert.Equal(t, common.MaxFailAttempts, current.FailedAttempts)
	require.True(t, current.IsLocked())
	_, err = current.VerifyChannelKeyCode(8, session, "ABCD-1234")
	require.ErrorIs(t, err, ErrChannelKeyCodeInvalid)
	unused, err := GetUnusedBackupCodeCount(factor.UserId)
	require.NoError(t, err)
	assert.Equal(t, 1, unused)
}
