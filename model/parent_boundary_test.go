package model

import (
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentDispatchChecksCapBeforeConsumingGrant(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, order.Items[0].TokenID)
	require.NoError(t, DB.Model(&ParentAccount{}).Where("id = ?", p.ParentID).Update("max_order_quota", 10000).Error)
	req := ParentTaskControlRequest{Action: "register", TaskID: "img_fdfdfdfdfdfdfdfd", Model: "gpt-image-1", Path: "/v1/images/generations", BodyHash: strings.Repeat("c", 64), ExpiresAt: common.GetTimestamp() + 600}
	_, err := ResolveParentTask(key.Key, req)
	require.NoError(t, err)
	_, err = ChangeParentGrant(req.TaskID, "accept")
	require.NoError(t, err)
	require.Error(t, DispatchParentGrant(req.TaskID, key.Id, 10001))
	assertLedgerBalances(t, p, 0, 500000, 0)
	require.NoError(t, DispatchParentGrant(req.TaskID, key.Id, 8000))
	require.Error(t, DispatchParentGrant(req.TaskID, key.Id, 8000))
	assertLedgerBalances(t, p, 0, 500000, 0)
}

func TestParentIndependentRedemptionsAndCompetingVoid(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "300")
	keys := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	first := ledgerKey(t, keys.Items[0].TokenID)
	second := ledgerKey(t, keys.Items[1].TokenID)
	codes := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	a, b, c := ledgerSecret(t, p, codes, 0), ledgerSecret(t, p, codes, 1), ledgerSecret(t, p, codes, 2)
	for _, key := range []Token{first, second} {
		require.NoError(t, (TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id}).Adjust(key.RemainQuota))
		_, err := ValidateUserToken(key.Key)
		require.Error(t, err)
	}
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, key := range []Token{first, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = RedeemByTokenAttempt([]string{a, b}[i], key.UserId, key.Id, key.Key, common.GetUUID())
		}()
	}
	wg.Wait()
	require.NoError(t, results[0])
	require.NoError(t, results[1])
	for _, key := range []Token{first, second} {
		require.Equal(t, common.TokenStatusEnabled, ledgerKey(t, key.Id).Status)
		require.NoError(t, (TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id}).Adjust(100))
	}
	assertLedgerBalances(t, p, 0, 999800, 500000)
	cancel, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: "void", Force: true, RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{CodeID: codes.Items[2].CodeID}}})
	require.NoError(t, err)
	wg.Add(2)
	go func() { defer wg.Done(); _, results[0] = CommitParentOrder(p, cancel.OrderID, ledgerPassword) }()
	go func() {
		defer wg.Done()
		_, results[1] = RedeemByTokenAttempt(c, second.UserId, second.Id, second.Key, common.GetUUID())
	}()
	wg.Wait()
	require.NotEqual(t, results[0] == nil, results[1] == nil)
	if results[0] == nil {
		assertLedgerBalances(t, p, 500000, 999800, 0)
	} else {
		assertLedgerBalances(t, p, 0, 1499800, 0)
	}
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
	after, err := LookupParentOrder(p.ParentID, codes.OrderID)
	require.NoError(t, err)
	for _, item := range after.Items {
		assert.Zero(t, item.DeliveryUntil)
	}
}

func TestParentLegacyRedemptionCannotBeReopenedOrCleanedAfterManagedCredit(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, order.Items[0].TokenID)
	code := Redemption{Key: "legacy-managed", Quota: 10000}
	require.NoError(t, DB.Create(&code).Error)
	original, err := GetRedemptionById(code.Id)
	require.NoError(t, err)
	_, err = RedeemByTokenAttempt(code.Key, key.UserId, key.Id, key.Key, "first-receipt")
	require.NoError(t, err)

	// 运营页面可能在核销前就已打开，提交时重新检查目标。
	original.Status = common.RedemptionCodeStatusEnabled
	original.Quota = 50000
	assert.ErrorIs(t, original.Update(), ErrParentAsset)
	assert.ErrorIs(t, original.SelectUpdate(), ErrParentAsset)
	_, err = RedeemByToken(code.Key, key.UserId, key.Id, key.Key)
	assert.ErrorIs(t, err, ErrRedeemFailed)
	assert.ErrorIs(t, DeleteRedemptionById(code.Id), ErrParentAsset)
	require.NoError(t, DB.Create(&Redemption{Key: "ordinary-cleanup", Status: common.RedemptionCodeStatusUsed}).Error)
	count, err := DeleteInvalidRedemptions()
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	amount, err := RedeemByTokenAttempt(code.Key, key.UserId, key.Id, key.Key, "first-receipt")
	require.NoError(t, err)
	assert.Equal(t, code.Quota, amount)
	assertLedgerBalances(t, p, 0, 510000, 0)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}
