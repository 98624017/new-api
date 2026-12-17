package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentAccessSetupIsolationAndConcurrentUse(t *testing.T) {
	id, a := setupParentAccess(t)
	p, _, _, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	b, err := CreateParentAccount(7, ParentProfile{Email: "b@example.com", Name: "B", MaxBatch: 100})
	require.NoError(t, err)
	foreign, _, err := IssueParentSetupCode(b.ID, b.Version, 7)
	require.NoError(t, err)
	require.ErrorIs(t, SetParentPassword(p, foreign, "test passphrase"), ErrParentFundsDenied)
	expired, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.NoError(t, err)
	require.NoError(t, DB.Model(a).Update("setup_expires_at", time.Now().Unix()).Error)
	require.ErrorIs(t, SetParentPassword(p, expired, "test passphrase"), ErrParentFundsDenied)
	code, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- SetParentPassword(p, code, "test passphrase") }()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-results; err == nil {
			wins++
		}
	}
	require.Equal(t, 1, wins)
	var saved ParentAccount
	require.NoError(t, DB.First(&saved, a.ID).Error)
	assert.Empty(t, saved.SetupDigest)
	assert.Equal(t, 1, saved.FundsVersion)
	var audits []ParentAudit
	require.NoError(t, DB.Where("parent_id = ? AND action = ? AND result = ?", a.ID, "parent.setup.consume", "ok").Find(&audits).Error)
	assert.Len(t, audits, 1)
}

func TestParentSetupRequiresTheVerifiedRecipientVersion(t *testing.T) {
	_, a := setupParentAccess(t)
	updated, err := UpdateParentAccount(7, ParentChange{
		ParentID: a.ID, Version: a.Version,
		ParentProfile: ParentProfile{Name: a.Name, Email: "new@example.com", MaxBatch: 10},
	})
	require.NoError(t, err)
	code, _, err := IssueParentSetupCode(a.ID, updated.Version, 7)
	require.NoError(t, err)
	staleCode, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.ErrorIs(t, err, ErrParentChanged)
	assert.Empty(t, staleCode)
	var stored ParentAccount
	require.NoError(t, DB.First(&stored, a.ID).Error)
	assert.Equal(t, stored.setupCodeDigest(code), stored.SetupDigest)
}

func TestParentAccessAttemptLimits(t *testing.T) {
	id, _ := setupParentAccess(t)
	other := id
	other.Email = "unknown@example.com"
	for range parentLoginFailures {
		_, _, _, err := OpenParentSession(other, true, false)
		require.ErrorIs(t, err, ErrParentAccessDenied)
	}
	_, _, _, err := OpenParentSession(other, true, false)
	assert.ErrorIs(t, err, ErrParentRateLimited)
	p, _, _, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	for range parentAttemptLimit - 1 {
		_, err = AuthorizeParentFunds(p, "order", "digest", "invalid")
		require.ErrorIs(t, err, ErrParentFundsDenied)
	}
	before := time.Now().Add(parentLockout).Unix()
	_, err = AuthorizeParentFunds(p, "order", "digest", "invalid")
	var locked *ParentFundsLockedError
	require.ErrorAs(t, err, &locked)
	require.GreaterOrEqual(t, locked.Until, before)
	require.LessOrEqual(t, locked.Until, time.Now().Add(parentLockout).Unix())
	until := locked.Until
	_, err = AuthorizeParentFunds(p, "order", "digest", "invalid")
	assert.ErrorIs(t, err, ErrParentRateLimited)
	require.ErrorAs(t, err, &locked)
	assert.Equal(t, until, locked.Until)
}

func TestParentAccessBindingIntentAndReplay(t *testing.T) {
	_, a := setupParentAccess(t)
	change := ParentChange{ParentID: a.ID, Version: a.Version, ParentProfile: ParentProfile{Name: a.Name, Email: a.Email, MaxBatch: 10, ChannelID: "channel-1", ChannelVersion: 3}}
	next, err := UpdateParentAccount(7, change)
	require.NoError(t, err)
	require.NotEmpty(t, next.PendingChannelRequest)
	req := ParentBindingRequest{ParentID: a.ID, ActorID: 7, RequestID: next.PendingChannelRequest, ChannelID: next.PendingChannelID, ExpectedVersion: next.PendingChannelVersion}
	_, err = BeginParentBinding(req)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	require.NoError(t, ConfirmParentAuthority(next))
	require.NoError(t, SyncParentDirectory(func([]string) error { return nil }))
	first, err := BeginParentBinding(req)
	require.NoError(t, err)
	// 绑定请求已发出，回执丢失。另一位超管只改限额后，仍应重放原单。
	next, err = UpdateParentAccount(9, ParentChange{ParentID: a.ID, Version: next.Version,
		ParentProfile: ParentProfile{Name: a.Name, Email: a.Email, MaxBatch: 12}})
	require.NoError(t, err)
	require.NoError(t, ConfirmParentAuthority(next))
	require.NoError(t, SyncParentDirectory(func([]string) error { return nil }))
	require.NoError(t, DB.First(next, a.ID).Error)
	retry, err := next.PendingBinding()
	require.NoError(t, err)
	assert.Equal(t, req, retry)
	replayed, err := BeginParentBinding(retry)
	require.NoError(t, err)
	assert.Equal(t, first.RequestID, replayed.RequestID)
	require.NoError(t, FinishParentBinding(*first, 4))
	again, err := BeginParentBinding(req)
	require.NoError(t, err)
	assert.Equal(t, 4, again.Version)
	require.NoError(t, DB.First(next, a.ID).Error)
	assert.Empty(t, next.PendingChannelID)
	wrong := req
	wrong.ChannelID = "channel-2"
	_, err = BeginParentBinding(wrong)
	assert.ErrorIs(t, err, ErrParentChanged)
}

func TestParentAccessBindingConflictNeedsFreshConfirmation(t *testing.T) {
	_, a := setupParentAccess(t)
	a.setPendingChannel(ParentProfile{ChannelID: "channel-1", ChannelVersion: 3})
	require.NoError(t, DB.Save(a).Error)
	original := ParentBindingRequest{ParentID: a.ID, ActorID: 7, RequestID: a.PendingChannelRequest, ChannelID: a.PendingChannelID, ExpectedVersion: 3}
	req, err := BeginParentBinding(original)
	require.NoError(t, err)
	again, err := BeginParentBinding(original)
	require.NoError(t, err)
	assert.Equal(t, req.RequestID, again.RequestID)
	require.NoError(t, RejectParentBinding(*req))
	require.NoError(t, DB.First(a, a.ID).Error)
	assert.True(t, a.ChannelConflict)
	assert.Equal(t, "channel-1", a.PendingChannelID)
	a, err = UpdateParentAccount(9, ParentChange{ParentID: a.ID, Version: a.Version,
		ParentProfile: ParentProfile{Name: "Edited", Email: a.Email, MaxBatch: 15}})
	require.NoError(t, err)
	require.True(t, a.ChannelConflict)
	assert.Equal(t, original.RequestID, a.PendingChannelRequest)
	assert.Equal(t, original.ChannelID, a.PendingChannelID)
	assert.Equal(t, original.ExpectedVersion, a.PendingChannelVersion)
	require.NoError(t, ConfirmParentAuthority(a))
	require.NoError(t, SyncParentDirectory(func([]string) error { return nil }))
	require.NoError(t, DB.First(a, a.ID).Error)
	_, err = a.PendingBinding()
	require.ErrorIs(t, err, ErrParentChanged)
	_, err = BeginParentBinding(original)
	require.ErrorIs(t, err, ErrParentChanged)
	confirmed, err := BeginParentBinding(ParentBindingRequest{ParentID: a.ID, ActorID: 9, RequestID: "reviewed", ChannelID: "channel-1", ExpectedVersion: 4})
	require.NoError(t, err)
	require.NoError(t, FinishParentBinding(*confirmed, 5))
	require.NoError(t, DB.First(a, a.ID).Error)
	assert.False(t, a.ChannelConflict)
	assert.Empty(t, a.PendingChannelID)
	assert.Empty(t, a.PendingChannelRequest)
	a.setPendingChannel(ParentProfile{ChannelID: "channel-1", ChannelVersion: 5})
	require.NoError(t, DB.Save(a).Error)
	late, err := BeginParentBinding(ParentBindingRequest{ParentID: a.ID, ActorID: 9, RequestID: "slow-response", ChannelID: "channel-1", ExpectedVersion: 5})
	require.NoError(t, err)
	a.setPendingChannel(ParentProfile{ChannelID: "channel-1", ChannelVersion: 6})
	current := a.PendingChannelRequest
	require.NoError(t, DB.Save(a).Error)
	require.NoError(t, FinishParentBinding(*late, 6))
	require.NoError(t, DB.First(a, a.ID).Error)
	assert.Equal(t, current, a.PendingChannelRequest)
}
