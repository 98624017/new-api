package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentLedgerRedemptionSettlementAndArchive(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "12000")
	keys := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "3000"}, ParentOrderLine{Points: "3000"})
	first := ledgerKey(t, keys.Items[0].TokenID)
	second := ledgerKey(t, keys.Items[1].TokenID)
	codes := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "600"}, ParentOrderLine{Points: "600"})
	code := ledgerSecret(t, p, codes, 0)
	require.NoError(t, DB.Create(&User{Id: 20, Username: "legacy", AffCode: "leg", Status: common.UserStatusEnabled}).Error)
	require.NoError(t, DB.Create(&Token{Id: 20, UserId: 20, Key: "legacy-token", Status: common.TokenStatusExhausted, ExpiredTime: -1}).Error)
	_, err := Redeem(code, 20)
	require.Error(t, err)
	for i := 0; i < 2; i++ {
		amount, err := RedeemByTokenAttempt(code, 20, 20, "legacy-token", "token-attempt")
		require.NoError(t, err)
		assert.Equal(t, 5000000, amount)
	}
	assert.Equal(t, common.TokenStatusEnabled, ledgerKey(t, 20).Status)
	assert.Equal(t, 5000000, ledgerKey(t, 20).RemainQuota)
	ledgerOrder(t, p, "void", ParentOrderLine{CodeID: codes.Items[1].CodeID})
	assertLedgerBalances(t, p, 45000000, 50000000, 0)
	require.NoError(t, DB.Create(&Redemption{Key: "external-code", Quota: 5000000}).Error)
	_, err = RedeemByToken("external-code", p.BillingUserID, first.Id, first.Key)
	require.NoError(t, err)
	task := debitParentTestTask(t, first, 7500000)
	assertLedgerBalances(t, p, 45000000, 47500000, 0)
	task.Status = TaskStatusSuccess
	won, err := task.CommitSettlement(TaskStatusInProgress, 6000000, true)
	require.NoError(t, err)
	require.True(t, won)
	won, err = task.CommitSettlement(TaskStatusInProgress, 6000000, true)
	require.NoError(t, err)
	assert.False(t, won)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: first.Id})
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: first.Id})
	current := ledgerKey(t, first.Id)
	assert.True(t, current.Archived)
	assert.Equal(t, 24000000, current.RemainQuota)
	assert.Equal(t, 25000000, ledgerKey(t, second.Id).RemainQuota)
	assertLedgerBalances(t, p, 45000000, 49000000, 0)
	ledgerOrder(t, p, "unarchive", ParentOrderLine{TokenID: first.Id})
	current = ledgerKey(t, first.Id)
	assert.False(t, current.Archived)
	assert.Equal(t, "paused", current.ManagedStatus)
	_, err = ValidateUserToken(first.Key)
	assert.Error(t, err)
	ledgerOrder(t, p, "resume", ParentOrderLine{TokenID: first.Id})
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: first.Id})
	current = ledgerKey(t, first.Id)
	assert.True(t, current.Archived)
	assert.Equal(t, "active", current.ManagedStatus)
	_, err = ValidateUserToken(first.Key)
	require.NoError(t, err)
	assertLedgerBalances(t, p, 45000000, 49000000, 0)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}

func TestParentRefundRecoversExhaustedKeyOnlyAfterRestrictionsEnd(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "180")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	expiring := ledgerKey(t, order.Items[0].TokenID)
	disabled := ledgerKey(t, order.Items[1].TokenID)
	paused := ledgerKey(t, order.Items[2].TokenID)
	tasks := make(map[int]Task)
	for _, key := range []Token{expiring, disabled, paused} {
		tasks[key.Id] = debitParentTestTask(t, key, key.RemainQuota)
		require.NoError(t, DB.Model(&Token{}).Where("id = ?", key.Id).Update("status", common.TokenStatusExhausted).Error)
	}
	refund := func(id int) {
		task := tasks[id]
		task.Status = TaskStatusFailure
		won, err := task.CommitSettlement(TaskStatusInProgress, 0, true)
		require.NoError(t, err)
		require.True(t, won)
	}
	require.NoError(t, DB.Model(&expiring).Update("expired_time", common.GetTimestamp()-1).Error)
	refund(expiring.Id)
	_, err := ValidateUserToken(expiring.Key)
	require.Error(t, err)
	current := ledgerKey(t, expiring.Id)
	version, err := parentKeyConfigVersion(&current)
	require.NoError(t, err)
	ledgerOrder(t, p, "edit", ParentOrderLine{TokenID: expiring.Id, ConfigVersion: version, ExpiresAt: common.GetTimestamp() + 3600})
	_, err = ValidateUserToken(expiring.Key)
	assert.NoError(t, err)

	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: paused.Id})
	change := ParentChange{ParentProfile: ParentProfile{Name: "A", Email: "billing-1@example.test", MaxBatch: 10},
		ParentID: p.ParentID, Version: p.Version, TokensDisabled: true, ConfirmDisable: true}
	a, err := UpdateParentAccount(7, change)
	require.NoError(t, err)
	for _, key := range []Token{disabled, paused} {
		refund(key.Id)
		after := ledgerKey(t, key.Id)
		assert.Error(t, CheckManagedToken(&after))
	}
	change.TokensDisabled = false
	change.Version = a.Version
	_, err = UpdateParentAccount(7, change)
	require.NoError(t, err)
	_, err = ValidateUserToken(disabled.Key)
	assert.NoError(t, err)
	_, err = ValidateUserToken(paused.Key)
	assert.Error(t, err)
	assertLedgerBalances(t, p, 0, 1500000, 0)
}

func TestParentCombinedCreditAndSignedBalance(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "160")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "100"}, ParentOrderLine{Points: "60"})
	key, other := ledgerKey(t, o.Items[0].TokenID), ledgerKey(t, o.Items[1].TokenID)
	require.NoError(t, DB.Create(&Redemption{Key: "external", Quota: 666667}).Error)
	_, err := RedeemByToken("external", key.UserId, key.Id, key.Key)
	require.NoError(t, err)
	task := debitParentTestTask(t, key, 1250000)
	task.Status = TaskStatusSuccess
	won, err := task.CommitSettlement(TaskStatusInProgress, 583333, true)
	require.NoError(t, err)
	require.True(t, won)
	assert.Equal(t, 916667, ledgerKey(t, key.Id).RemainQuota)
	require.NoError(t, DecreaseUserQuota(key.UserId, 916677, false))
	require.NoError(t, DecreaseTokenQuota(key.Id, TokenQuotaKey(key.Id, key.Key, true), 916677))
	for i, delta := range []int{6, 9} {
		current := ledgerKey(t, key.Id)
		assert.Equal(t, []int{-10, -4}[i], current.RemainQuota)
		require.NoError(t, CheckManagedToken(&current))
		_, err := ValidateUserToken(key.Key)
		require.Error(t, err)
		code := Redemption{Key: common.GetUUID(), Quota: delta}
		require.NoError(t, DB.Create(&code).Error)
		_, err = RedeemByToken(code.Key, key.UserId, key.Id, key.Key)
		require.NoError(t, err)
	}
	got, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	assert.Equal(t, 5, got.RemainQuota)
	assert.Equal(t, other.RemainQuota, ledgerKey(t, other.Id).RemainQuota)
	assertLedgerBalances(t, p, 0, 500005, 0)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}

func TestParentBulkAddPreservesDebitAndResetReceivesOriginalRefund(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "1800")
	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "368"}, ParentOrderLine{Points: "60"})
	first, second := issued.Items[0], issued.Items[1]
	input := ParentOrderInput{Action: "add", RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{
		{TokenID: first.TokenID, Points: "500"}, {TokenID: second.TokenID, Points: "500"},
	}}
	quote, err := PrepareParentOrder(p, input)
	require.NoError(t, err)
	require.Equal(t, int64(8333334), quote.TotalQuota)
	assert.Equal(t, int64(3066667), quote.Items[0].RemainQuota)
	// 报价后消费。提交时按实际余额追加，禁止用待确认单中的余额覆盖消费。
	task := debitParentTestTask(t, ledgerKey(t, first.TokenID), 500000)
	_, err = CommitParentOrder(p, quote.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, 6733334, ledgerKey(t, first.TokenID).RemainQuota)
	assert.Equal(t, 4666667, ledgerKey(t, second.TokenID).RemainQuota)
	assertLedgerBalances(t, p, 3099999, 11400001, 0)
	ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: first.TokenID, ConfigVersion: first.ConfigVersion})
	task.Status = TaskStatusFailure
	for _, want := range []bool{true, false} {
		won, err := task.CommitSettlement(TaskStatusInProgress, 0, true)
		require.NoError(t, err)
		assert.Equal(t, want, won)
	}
	assert.Equal(t, 7233334, ledgerKey(t, first.TokenID).RemainQuota)
	assert.Equal(t, 4666667, ledgerKey(t, second.TokenID).RemainQuota)
	assertLedgerBalances(t, p, 3099999, 11900001, 0)
}
