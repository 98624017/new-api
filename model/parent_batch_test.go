package model

import (
	"errors"
	"math"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParentOrdinaryBatchBalanceDuringLookupFailure(t *testing.T) {
	setupParentLedger(t)
	oldBatch := common.BatchUpdateEnabled
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	common.BatchUpdateEnabled = true
	t.Cleanup(batchUpdate)
	user := User{Id: 56, Username: "batch", AffCode: "batch", Status: common.UserStatusEnabled, Quota: 100}
	key := Token{Id: 56, UserId: user.Id, Key: common.GetUUID(), RemainQuota: 100}
	other := Token{Id: 57, UserId: user.Id, Key: common.GetUUID(), RemainQuota: 100}
	require.NoError(t, DB.Create(&user).Error)
	require.NoError(t, DB.Create(&key).Error)
	require.NoError(t, DB.Create(&other).Error)
	var unavailable string
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:lookup_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == unavailable {
			tx.AddError(errors.New("temporary lookup failure"))
		}
	}))
	check := func(balance, used int) {
		t.Helper()
		require.NoError(t, DB.First(&user, user.Id).Error)
		assert.Equal(t, balance, user.Quota)
		got := ledgerKey(t, key.Id)
		assert.Equal(t, balance, got.RemainQuota)
		assert.Equal(t, used, got.UsedQuota)
		assert.Equal(t, 100, ledgerKey(t, other.Id).RemainQuota)
	}

	unavailable = "parent_accounts"
	assert.NoError(t, SettleRelayWallet(user.Id, 12, false))
	unavailable = "tokens"
	assert.NoError(t, DecreaseTokenQuota(key.Id, key.Key, 12))
	unavailable = ""
	check(100, 0)
	batchUpdate()
	check(88, 12)

	unavailable = "users"
	assert.NoError(t, IncreaseUserQuota(user.Id, 3, false))
	assert.NoError(t, IncreaseTokenQuota(key.Id, key.Key, 3))
	unavailable = ""
	batchUpdate()
	check(91, 9)
}

func TestParentBatchBillsManagedWithoutAllowingAdminCredit(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, order.Items[0].TokenID)
	oldBatch := common.BatchUpdateEnabled
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	common.BatchUpdateEnabled = true
	t.Cleanup(batchUpdate)
	require.ErrorIs(t, IncreaseUserQuota(key.UserId, 12, true), ErrParentManagedUser)
	require.NoError(t, SettleRelayWallet(key.UserId, 15, true))
	assertLedgerBalances(t, p, 0, 499985, 0)
	require.NoError(t, SettleRelayWallet(key.UserId, -3, true))
	require.NoError(t, DecreaseTokenQuota(key.Id, key.Key, 12))
	assertLedgerBalances(t, p, 0, 499988, 0)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, key.Id).RemainQuota)
	batchUpdate()
	assertLedgerBalances(t, p, 0, 499988, 0)
	assert.Equal(t, key.RemainQuota-12, ledgerKey(t, key.Id).RemainQuota)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}

func TestParentRelaySettlementGuards(t *testing.T) {
	p := setupParentLedger(t)
	for _, tc := range []struct {
		name         string
		remain, used int
		delta        int
	}{
		{"remaining overflow", math.MaxInt, 1, -1},
		{"remaining underflow", math.MinInt, 0, 1},
		{"used overflow", 1, math.MaxInt, 1},
		{"used underflow", 0, math.MinInt, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := Token{UserId: p.BillingUserID, ParentID: p.ParentID, Key: common.GetUUID(), ManagedStatus: "active",
				Status: common.TokenStatusEnabled, RemainQuota: tc.remain, UsedQuota: tc.used, ExpiredTime: -1}
			require.NoError(t, DB.Create(&key).Error)
			require.ErrorIs(t, SettleParentRelay(key.UserId, key.Id, tc.delta), ErrTaskTokenQuota)
			got := ledgerKey(t, key.Id)
			assert.Equal(t, tc.remain, got.RemainQuota)
			assert.Equal(t, tc.used, got.UsedQuota)
			wallet, err := GetUserQuota(key.UserId, true)
			require.NoError(t, err)
			assert.Zero(t, wallet)
		})
	}
}

func TestParentRelaySettlementKeyState(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, o.Items[0].TokenID)
	other := createLedgerPrincipal(t, 2)
	require.ErrorIs(t, SettleParentRelay(other.BillingUserID, key.Id, 10), ErrTaskTokenQuota)
	wallet, err := GetUserQuota(other.BillingUserID, true)
	require.NoError(t, err)
	assert.Zero(t, wallet)

	require.NoError(t, SettleParentRelay(key.UserId, key.Id, key.RemainQuota))
	require.NoError(t, DB.Model(&key).Update("status", common.TokenStatusExhausted).Error)
	require.NoError(t, SettleParentRelay(key.UserId, key.Id, -10))
	assert.Equal(t, common.TokenStatusEnabled, ledgerKey(t, key.Id).Status)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: key.Id})
	require.NoError(t, SettleParentRelay(key.UserId, key.Id, -5))
	require.NoError(t, DB.Model(&key).Update("managed_status", "closed").Error)
	require.ErrorIs(t, SettleParentRelay(key.UserId, key.Id, 1), ErrTaskTokenQuota)
	got := ledgerKey(t, key.Id)
	assert.Equal(t, common.TokenStatusDisabled, got.Status)
	assert.Equal(t, 15, got.RemainQuota)
	assert.Equal(t, key.RemainQuota-15, got.UsedQuota)
	assertLedgerBalances(t, p, 0, 15, 0)
}
