package model

import (
	"errors"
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

	unavailable = "tokens"
	assert.NoError(t, DecreaseUserQuota(user.Id, 12, false))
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
	require.NoError(t, DecreaseUserQuota(key.UserId, 12, false))
	require.NoError(t, DecreaseTokenQuota(key.Id, key.Key, 12))
	batchUpdate()
	assertLedgerBalances(t, p, 0, 499988, 0)
	assert.Equal(t, key.RemainQuota-12, ledgerKey(t, key.Id).RemainQuota)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}
