package model

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentOrderUnknownRetryAndDelivery(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "3000")
	in := ParentOrderInput{RequestID: "client-stable-id", Action: "issue_code", RateVersion: ParentRateVersion()}
	for i := 0; i < 5; i++ {
		in.Items = append(in.Items, ParentOrderLine{Points: "600", Note: fmt.Sprintf("gift %d", i)})
	}
	first, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	again, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	assert.Equal(t, first.OrderID, again.OrderID)
	in.Items[0].Points = "601"
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentOrder)
	_, err = CommitParentOrder(p, first.OrderID, "invalid")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	assertLedgerBalances(t, p, 25000000, 0, 0)
	receipt, err := CommitParentOrder(p, first.OrderID, ledgerPassword)
	require.NoError(t, err)
	replay, err := CommitParentOrder(p, first.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, receipt.OrderID, replay.OrderID)
	assertLedgerBalances(t, p, 0, 0, 25000000)
	for _, item := range replay.Items {
		assert.Zero(t, item.ExtractedAt)
	}
	second := ledgerSecret(t, p, receipt, 1)
	require.NotEmpty(t, second)
	extracted, err := LookupParentOrder(p.ParentID, receipt.OrderID)
	require.NoError(t, err)
	raw, err := common.Marshal(extracted)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), second)
	require.Positive(t, extracted.Items[1].ExtractedAt)
	for _, i := range []int{0, 2, 3, 4} {
		assert.Zero(t, extracted.Items[i].ExtractedAt)
	}
	ex := ParentExtraction{OrderID: receipt.OrderID, ItemIDs: []int{receipt.Items[1].ID}}
	secrets, err := ExtractParentOrder(p, ex)
	require.ErrorIs(t, err, ErrParentFundsDenied)
	assert.Empty(t, secrets)
	ex.Password = ledgerPassword
	secrets, err = ExtractParentOrder(p, ex)
	require.NoError(t, err)
	assert.Equal(t, second, secrets[0].Secret)
	require.NoError(t, DB.Model(&ParentOrder{}).Where("order_id = ?", receipt.OrderID).Update("posted_at", common.GetTimestamp()-600).Error)
	_, err = ExtractParentOrder(p, ParentExtraction{OrderID: receipt.OrderID, ItemIDs: []int{receipt.Items[2].ID}})
	require.ErrorIs(t, err, ErrParentFundsDenied)
	var lines []ParentOrderLine
	for _, item := range receipt.Items {
		lines = append(lines, ParentOrderLine{CodeID: item.CodeID})
	}
	cancelled := ledgerOrder(t, p, "void", lines...)
	assert.Equal(t, "excluded", cancelled.Items[1].Status)
	assert.Equal(t, 1, cancelled.ExcludedCount)
	assert.Equal(t, 4, cancelled.Count-cancelled.ExcludedCount)
	assert.Equal(t, int64(20000000), cancelled.TotalQuota)
	assertLedgerBalances(t, p, 20000000, 0, 5000000)
	after, err := LookupParentOrder(p.ParentID, receipt.OrderID)
	require.NoError(t, err)
	assert.Zero(t, after.Items[0].DeliveryUntil)
	assert.Positive(t, after.Items[1].DeliveryUntil)
	force, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: "void", Force: true, RateVersion: ParentRateVersion(), Items: []ParentOrderLine{lines[1]}})
	require.NoError(t, err)
	_, err = CommitParentOrder(p, force.OrderID, ledgerPassword)
	require.NoError(t, err)
	_, err = ExtractParentOrder(p, ex)
	require.Error(t, err)
	assertLedgerBalances(t, p, 25000000, 0, 0)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
	in.Items[0].Points = "600"
	in.RequestID = common.GetUUID()
	before, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	closed, err := CloseParentOrder(p, before.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "closed", closed.Status)
	_, err = CommitParentOrder(p, before.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentOrder)
}

func TestParentOrderKeyAndRedemptionTarget(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "180")
	keys := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	key := ledgerKey(t, keys.Items[0].TokenID)
	codes := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "60"})
	_, err := RedeemByToken(ledgerSecret(t, p, codes, 0), key.UserId, key.Id, key.Key)
	require.NoError(t, err)
	filter := ParentListFilter{Root: true, ParentID: p.ParentID, Page: 1, Limit: 10, TokenID: key.Id}
	orders, err := filter.List("orders")
	require.NoError(t, err)
	require.EqualValues(t, 1, orders.Total)
	assert.Equal(t, keys.OrderID, (*orders.Items.(*[]ParentOrder))[0].OrderID)
	redeemed, err := filter.List("codes")
	require.NoError(t, err)
	rows := redeemed.Items.([]ParentCodeView)
	require.Len(t, rows, 1)
	assert.Equal(t, key.Id, rows[0].TargetTokenID)
	assert.Equal(t, codes.OrderID, rows[0].OrderID)
	filter.TokenID = keys.Items[1].TokenID
	other, err := filter.List("codes")
	require.NoError(t, err)
	assert.Zero(t, other.Total)
}

func TestParentRecoveryAndAccountIsolation(t *testing.T) {
	p := setupParentLedger(t)
	other := createLedgerPrincipal(t, 2)
	depositLedger(t, p, "600")
	depositLedger(t, other, "300")
	keys := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "300"}, ParentOrderLine{Points: "300"})
	first := ledgerKey(t, keys.Items[0].TokenID)
	second := ledgerKey(t, keys.Items[1].TokenID)
	foreign := ledgerOrder(t, other, "issue_key", ParentOrderLine{Points: "300"})
	_, err := LookupParentOrder(other.ParentID, keys.OrderID)
	require.Error(t, err)
	_, err = PrepareParentOrder(p, ParentOrderInput{Action: "add", RateVersion: ParentRateVersion(), RequestID: common.GetUUID(), Items: []ParentOrderLine{{TokenID: foreign.Items[0].TokenID, Points: "1"}}})
	require.ErrorIs(t, err, ErrParentAsset)
	assertLedgerBalances(t, p, 0, 5000000, 0)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: second.Id})
	summary, err := GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.Equal(t, int64(2500000), summary.UsableQuota)
	assert.Equal(t, int64(5000000), summary.WalletQuota)
	list, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, Status: "active"}).List("keys")
	require.NoError(t, err)
	assert.Equal(t, int64(1), list.Total)
	raw, err := common.Marshal(list)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), first.Key)
	assert.NotContains(t, string(raw), foreign.OrderID)
	for _, resource := range []string{"orders", "entries", "tasks", "codes", "keys"} {
		result, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 20, Q: "mock"}).List(resource)
		require.NoError(t, err, resource)
		raw, err := common.Marshal(result)
		require.NoError(t, err)
		assert.False(t, strings.Contains(string(raw), foreign.OrderID))
	}
	require.NoError(t, DB.Model(&User{}).Where("id = ?", p.BillingUserID).Update("quota", 1).Error)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
	require.NoError(t, DB.Model(&ParentBalance{}).Where("parent_id = ?", p.ParentID).Update("available_quota", 1).Error)
	require.ErrorIs(t, ReconcileParentLedger(p.ParentID, 7), ErrParentBlocked)
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: second.Id})
	require.NoError(t, ReconcileParentLedger(other.ParentID, 7))
}

func TestParentConcurrentCommitFinalQuota(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "100")
	var orders []string
	for i := 0; i < 2; i++ {
		o, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "issue_key", Items: []ParentOrderLine{{Points: "100"}}})
		require.NoError(t, err)
		orders = append(orders, o.OrderID)
	}
	var wg sync.WaitGroup
	results := make([]error, len(orders))
	for i, id := range orders {
		wg.Add(1)
		go func() { defer wg.Done(); _, results[i] = CommitParentOrder(p, id, ledgerPassword) }()
	}
	wg.Wait()
	assert.NotEqual(t, results[0] == nil, results[1] == nil)
	assertLedgerBalances(t, p, 0, 833333, 0)
	var count int64
	require.NoError(t, DB.Model(&Token{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
