package model

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const parentTestOrigin = "https://partners.example.test"

func setupParentAccess(t *testing.T) (ParentIdentity, *ParentAccount) {
	t.Helper()
	t.Setenv("PARENT_MANAGE_ORIGIN", parentTestOrigin)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "parent.db")+"?_pragma=busy_timeout(3000)"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous; assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(append(ParentAccessModels(), &User{})...))
	entry := ParentEntrance{Origin: parentTestOrigin, Audience: "management", ServiceID: "portal", Enabled: true, Version: 1}
	require.NoError(t, db.Create(&entry).Error)
	a, err := CreateParentAccount(7, ParentProfile{Name: "A", Email: " A@Example.com ", MaxBatch: 100})
	require.NoError(t, err)
	id := ParentIdentity{Email: "a@example.com", Origin: parentTestOrigin, ServiceID: "portal", Audience: "management", VerifiedAt: time.Now().Unix() - 30}
	_, _, _, err = OpenParentSession(id, true, false)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	require.NoError(t, db.Model(a).Update("verified_after", 0).Error)
	require.NoError(t, SyncParentDirectory(func(emails []string) error {
		require.Equal(t, []string{"a@example.com"}, emails)
		return nil
	}))
	require.NoError(t, ConfirmParentAuthority(a))
	require.NoError(t, db.First(a, a.ID).Error)
	return id, a
}

func TestParentManagementOriginChange(t *testing.T) {
	id, _ := setupParentAccess(t)
	p, _, session, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	id.Session = session
	const next = "https://partners-2.example.test"
	t.Setenv("PARENT_MANAGE_ORIGIN", next)
	_, _, _, err = OpenParentSession(id, false, false)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	_, err = LockParentAccount(DB, p)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	entry := ParentEntrance{Origin: id.Origin, ServiceID: id.ServiceID, Audience: id.Audience, Enabled: true}
	require.ErrorIs(t, SetParentEntrance(7, entry), ErrParentInvalid)
	entry.Origin = next
	require.NoError(t, SetParentEntrance(7, entry))
	var saved ParentEntrance
	require.NoError(t, DB.First(&saved, "origin = ?", next).Error)
	assert.Equal(t, 1, saved.Version)
	assert.True(t, saved.Enabled)

	// 切回原域名时，停用、重新启用均推进版本，旧业务会话不能重新生效。
	t.Setenv("PARENT_MANAGE_ORIGIN", id.Origin)
	entry.Origin, entry.Version, entry.Enabled = id.Origin, p.EntryVersion, false
	require.NoError(t, SetParentEntrance(7, entry))
	entry.Version++
	entry.Enabled = true
	require.NoError(t, SetParentEntrance(7, entry))
	_, err = LockParentAccount(DB, p)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	_, _, _, err = OpenParentSession(id, false, false)
	require.ErrorIs(t, err, ErrParentAccessDenied)

	t.Setenv("PARENT_CONSOLE_ORIGIN", "https://ops.example.test")
	for _, origin := range []string{"", "http://partners.example.test", next + "/", next + ":443", next + "?x=1", next + "#test",
		"https://*.example.test", "https://name@example.test", "https://example..test", "https://ops.example.test", "https://127.0.0.1"} {
		t.Setenv("PARENT_MANAGE_ORIGIN", origin)
		entry.Origin = origin
		assert.ErrorIs(t, SetParentEntrance(7, entry), ErrParentInvalid, origin)
	}
}

func TestParentSessionFixedWindowAndRevocation(t *testing.T) {
	id, a := setupParentAccess(t)
	now := time.Now().Unix()
	id.VerifiedAt = now - 72*3600
	_, _, _, err := OpenParentSession(id, true, false)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	id.VerifiedAt = now - 72*3600 + 60
	p, _, raw, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	assert.Equal(t, now+60, p.ExpiresAt)
	assert.Equal(t, a.ID, p.ParentID)
	_, _, _, err = OpenParentSession(id, true, false)
	assert.ErrorIs(t, err, ErrParentAccessDenied, "clear cookie cannot restart OTP")
	id.Session = raw
	resumed, _, _, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	require.Equal(t, p, resumed)
	_, _, _, err = OpenParentSession(id, false, true)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	id.CSRF = id.CSRFToken()
	_, _, _, err = OpenParentSession(id, false, true)
	require.NoError(t, err)
	for _, modify := range []func(*ParentIdentity){
		func(x *ParentIdentity) { x.Origin = "https://other.example" },
		func(x *ParentIdentity) { x.Audience = "admin" },
		func(x *ParentIdentity) { x.ServiceID = "ops" },
		func(x *ParentIdentity) { x.Email = "b@example.com" },
		func(x *ParentIdentity) { x.VerifiedAt = now },
	} {
		wrong := id
		modify(&wrong)
		_, _, _, err := OpenParentSession(wrong, true, false)
		assert.ErrorIs(t, err, ErrParentAccessDenied)
	}
	require.NoError(t, CloseParentSession(p))
	_, _, _, err = OpenParentSession(id, true, false)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	id.Session = ""
	_, _, _, err = OpenParentSession(id, true, false)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
}

func TestParentFundsOrderBindingAndReset(t *testing.T) {
	id, a := setupParentAccess(t)
	p, _, raw, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	id.Session = raw
	code, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.NoError(t, err)
	next, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.NoError(t, err)
	require.ErrorIs(t, SetParentPassword(p, code, "old password"), ErrParentFundsDenied)
	require.NoError(t, SetParentPassword(p, next, "old password"))
	require.Error(t, SetParentPassword(p, next, "old password"))
	p, _, _, err = OpenParentSession(id, false, false)
	require.NoError(t, err)
	proof, err := AuthorizeParentFunds(p, "order-1", "key:600", "old password")
	require.NoError(t, err)
	require.ErrorIs(t, ConsumeParentFunds(DB, p, "order-2", "key:600", proof), ErrParentFundsDenied)
	require.ErrorIs(t, ConsumeParentFunds(DB, p, "order-1", "key:200", proof), ErrParentFundsDenied)
	revert := errors.New("ledger rejected")
	err = DB.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, ConsumeParentFunds(tx, p, "order-1", "key:600", proof))
		return revert
	})
	require.ErrorIs(t, err, revert)
	require.NoError(t, ConsumeParentFunds(DB, p, "order-1", "key:600", proof))
	require.ErrorIs(t, ConsumeParentFunds(DB, p, "order-1", "key:600", proof), ErrParentFundsDenied)
	unspent, err := AuthorizeParentFunds(p, "order-2", "code:600", "old password")
	require.NoError(t, err)
	reset, _, err := IssueParentSetupCode(a.ID, a.Version, 7)
	require.NoError(t, err)
	require.NoError(t, SetParentPassword(p, reset, "new password"))
	require.ErrorIs(t, ConsumeParentFunds(DB, p, "order-2", "code:600", unspent), ErrParentAccessDenied)
	p, _, _, err = OpenParentSession(id, false, false)
	require.NoError(t, err)
	_, err = AuthorizeParentFunds(p, "order-3", "key:600", "old password")
	assert.ErrorIs(t, err, ErrParentFundsDenied)
	_, err = AuthorizeParentFunds(p, "order-3", "key:600", "new password")
	assert.NoError(t, err)
}

func TestParentAccessNativeUserCannotBeOperated(t *testing.T) {
	_, a := setupParentAccess(t)
	user, err := GetUserById(a.BillingUserID, true)
	require.NoError(t, err)
	assert.Equal(t, a.ID, user.ParentID)
	assert.Empty(t, user.Email)
	assert.Empty(t, user.Password)
	assert.Zero(t, user.Quota)
	assert.Equal(t, common.RoleCommonUser, user.Role)
	hash, err := common.Password2Hash("test synthetic")
	require.NoError(t, err)
	require.NoError(t, DB.Model(user).Updates(map[string]any{"password": hash, "access_token": "synthetic", "email": "pay@example.com"}).Error)
	login := User{Username: user.Username, Password: "test synthetic"}
	assert.ErrorIs(t, login.ValidateAndFill(), ErrInvalidCredentials)
	assert.ErrorIs(t, ResetUserPasswordByEmail("pay@example.com", "test synthetic"), ErrEmailNotFound)
	token, err := ValidateAccessToken("synthetic")
	assert.NoError(t, err)
	assert.Nil(t, token)
	user.ParentID = 0
	assert.ErrorIs(t, user.Edit(false), ErrParentManagedUser)
	assert.ErrorIs(t, user.Update(false), ErrParentManagedUser)
	assert.ErrorIs(t, user.Delete(), ErrParentManagedUser)
	assert.ErrorIs(t, HardDeleteUserById(user.Id), ErrParentManagedUser)
}

func TestParentAccessFreezeAndEntrance(t *testing.T) {
	id, a := setupParentAccess(t)
	p, _, raw, err := OpenParentSession(id, true, false)
	require.NoError(t, err)
	id.Session = raw
	profile := ParentProfile{Name: a.Name, Email: a.Email, MaxBatch: 10}
	change := ParentChange{ParentProfile: profile, ParentID: a.ID, Version: 1, Frozen: true}
	updated, err := UpdateParentAccount(7, change)
	require.NoError(t, err)
	assert.False(t, updated.AccessEnabled())
	assert.False(t, updated.TokensDisabled)
	_, err = LockParentAccount(DB, p)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	_, _, _, err = OpenParentSession(id, true, false)
	assert.ErrorIs(t, err, ErrParentAccessDenied)
	_, err = UpdateParentAccount(7, change)
	assert.ErrorIs(t, err, ErrParentChanged)
	require.NoError(t, SyncParentDirectory(func(emails []string) error {
		assert.Empty(t, emails)
		return nil
	}))
	require.NoError(t, ConfirmParentAuthority(updated))
	require.ErrorIs(t, ConfirmParentAuthority(a), ErrParentChanged)
}

func TestParentRootScopeAndReplay(t *testing.T) {
	setupParentAccess(t)
	now := time.Now().Unix()
	proof, err := CreateParentRootProof(7, "s", "/api/root/parent/adjust", "100", now)
	require.NoError(t, err)
	_, err = CreateParentRootProof(7, "s", "/api/root/parent/adjust", "100", now)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	require.ErrorIs(t, ConsumeParentRootProof(7, "s", "/api/root/parent/adjust", "200", proof), ErrParentAccessDenied)
	require.ErrorIs(t, ConsumeParentRootProof(7, "t", "/api/root/parent/adjust", "100", proof), ErrParentAccessDenied)
	require.NoError(t, ConsumeParentRootProof(7, "s", "/api/root/parent/adjust", "100", proof))
	require.ErrorIs(t, ConsumeParentRootProof(7, "s", "/api/root/parent/adjust", "100", proof), ErrParentAccessDenied)
}
