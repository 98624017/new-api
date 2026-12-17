package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentLookupOnlyReportsPersistedClosure(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	in := ParentOrderInput{Action: "issue_code", RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{Points: "60"}}}
	prepared, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	// 查单已读取待确认的头表，提交先于期限成功，明细读取时已跨过期限。
	_, err = CommitParentOrder(p, prepared.OrderID, ledgerPassword)
	require.NoError(t, err)
	prepared.ExpiresAt = common.GetTimestamp() - 1
	require.NoError(t, loadParentItems(DB, prepared))
	assert.NotEqual(t, "closed", prepared.Status)
	posted, err := CloseParentOrder(p, prepared.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "posted", posted.Status)

	in.RequestID = common.GetUUID()
	next, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	require.NoError(t, DB.Model(next).Update("expires_at", common.GetTimestamp()-1).Error)
	detail, err := LookupParentOrder(p.ParentID, next.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "prepared", detail.Status)
	list, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, Batch: next.OrderID}).List("orders")
	require.NoError(t, err)
	rows := *list.Items.(*[]ParentOrder)
	require.Len(t, rows, 1)
	assert.Equal(t, "prepared", rows[0].Status)
	_, err = CommitParentOrder(p, next.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentOrder)
	require.NoError(t, RecoverParentLedger(context.Background()))
	detail, err = LookupParentOrder(p.ParentID, next.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "closed", detail.Status)
	assertLedgerBalances(t, p, 500000, 0, 500000)
}

func TestParentRejectsObsoleteOperationsAtPrepareAndCommit(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "180")
	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	id := issued.Items[0].TokenID
	for _, action := range []string{"recover", "transfer", "close", "claim", "reverse", "lost"} {
		in := ParentOrderInput{RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: action, Items: []ParentOrderLine{{TokenID: id}}}
		_, err := PrepareParentOrder(p, in)
		require.ErrorIs(t, err, ErrParentRequest)
		in.Action = "add"
		in.Items[0].Points = "1"
		o, err := PrepareParentOrder(p, in)
		require.NoError(t, err)
		require.NoError(t, DB.Model(o).Update("action", action).Error)
		_, err = CommitParentOrder(p, o.OrderID, ledgerPassword)
		require.Error(t, err)
	}
	_, err := (ParentOrderLine{Points: "60", AllDirect: true}).prepare("add", ParentRateVersion(), common.GetTimestamp())
	require.ErrorIs(t, err, ErrParentRequest)
	assertLedgerBalances(t, p, 500000, 1000000, 0)
	assert.Equal(t, 500000, ledgerKey(t, id).RemainQuota)
}

func TestParentEditCannotRestorePreviousRestrictions(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	id := order.Items[0].TokenID
	list, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 1, TokenID: id}).List("keys")
	require.NoError(t, err)
	keys := list.Items.([]ParentKeyView)
	require.Len(t, keys, 1)
	require.NotEmpty(t, keys[0].ConfigVersion)
	line := ParentOrderLine{TokenID: id, Note: "old form", ConfigVersion: keys[0].ConfigVersion}
	in := ParentOrderInput{RequestID: common.GetUUID(), Action: "edit", Items: []ParentOrderLine{line}, RateVersion: ParentRateVersion()}
	pending, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	line.Note = "restricted"
	line.Models = []string{"approved"}
	line.ExpiresAt = common.GetTimestamp() + 3600
	ledgerOrder(t, p, "edit", line)
	_, err = CommitParentOrder(p, pending.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentAsset)
	in.RequestID = common.GetUUID()
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentAsset)
	in.Items[0].ConfigVersion = ""
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentRequest)
	updated := ledgerKey(t, id)
	assert.Equal(t, "approved", updated.ModelLimits)
	assert.Equal(t, line.ExpiresAt, updated.ExpiredTime)
	assert.Equal(t, "restricted", updated.Name)
}

func TestParentLostExpiredKeyRequiresResetRenewalAndResume(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	issue := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	old := ledgerKey(t, issue.Items[0].TokenID)
	require.NoError(t, DB.Create(&Redemption{Key: "holder-credit", Quota: 10}).Error)
	_, err := RedeemByToken("holder-credit", old.UserId, old.Id, old.Key)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&old).Updates(map[string]any{"managed_status": "lost", "status": common.TokenStatusDisabled, "expired_time": common.GetTimestamp() - 1}).Error)
	old = ledgerKey(t, old.Id)
	original, err := parentKeyConfigVersion(&old)
	require.NoError(t, err)
	_, err = PrepareParentOrder(p, ParentOrderInput{Action: "resume", RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{TokenID: old.Id}}})
	require.ErrorIs(t, err, ErrParentAsset)
	ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: old.Id, ConfigVersion: original})
	now := ledgerKey(t, old.Id)
	assert.Equal(t, "paused", now.ManagedStatus)
	assert.Equal(t, common.TokenStatusDisabled, now.Status)
	assert.Equal(t, old.ExpiredTime, now.ExpiredTime)
	assert.Equal(t, 500010, now.RemainQuota)
	_, err = ValidateUserToken(now.Key)
	require.Error(t, err)
	version, err := parentKeyConfigVersion(&now)
	require.NoError(t, err)
	ledgerOrder(t, p, "edit", ParentOrderLine{TokenID: old.Id, ExpiresAt: common.GetTimestamp() + 3600, ConfigVersion: version})
	_, err = ValidateUserToken(old.Key)
	require.Error(t, err)
	_, err = ValidateUserToken(now.Key)
	require.Error(t, err)
	ledgerOrder(t, p, "resume", ParentOrderLine{TokenID: old.Id})
	_, err = ValidateUserToken(now.Key)
	require.NoError(t, err)
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: old.Id})
	assertLedgerBalances(t, p, 0, 500010, 0)
}

func TestParentIncompatibleRateRejectsIssuanceButPreservesOrders(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "300")
	issue := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	in := ParentOrderInput{Action: "issue_code", RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{Points: "60"}}}
	prepared, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	original := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = original })
	common.QuotaPerUnit = 600000
	summary, err := GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.False(t, summary.IssuanceEnabled)
	assert.False(t, summary.RateCompatible)
	_, err = CommitParentOrder(p, prepared.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentRate)
	in.RequestID, in.RateVersion = common.GetUUID(), summary.RateVersion
	for _, action := range []string{"issue_key", "issue_code", "add"} {
		in.Action = action
		_, err = PrepareParentOrder(p, in)
		require.ErrorIs(t, err, ErrParentRate)
	}
	receipt, err := CommitParentOrder(p, issue.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, issue.RateVersion, receipt.RateVersion)
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: issue.Items[0].TokenID})
	assertLedgerBalances(t, p, 2000000, 500000, 0)
}
