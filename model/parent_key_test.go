package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentDelegatedOrdersDebitOnlySelectedIssuer(t *testing.T) {
	a := setupParentLedger(t)
	b := createLedgerPrincipal(t, 2)
	depositLedger(t, a, "900")
	depositLedger(t, b, "1200")
	// 超管用户编号刻意与母账号编号相同。
	root, err := ParentRootPrincipal(a.ParentID, "browser", a.ParentID, a.Version)
	require.NoError(t, err)
	issued := ledgerOrder(t, root, "issue_key", ParentOrderLine{Points: "600"})
	item := issued.Items[0]
	require.NotEmpty(t, item.ConfigVersion)
	topUp := ParentOrderInput{Action: "add", RateVersion: ParentRateVersion(), RequestID: common.GetUUID(), Items: []ParentOrderLine{{TokenID: item.TokenID, Points: "300"}}}
	quote, err := PrepareParentOrder(root, topUp)
	require.NoError(t, err)
	_, err = PrepareParentOrder(a, topUp)
	require.ErrorIs(t, err, ErrParentOrder)
	_, err = CommitParentOrder(a, quote.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentOrder)
	_, err = CloseParentOrder(a, quote.OrderID)
	require.ErrorIs(t, err, ErrParentOrder)
	other, err := ParentRootPrincipal(a.ParentID, "browser", b.ParentID, b.Version)
	require.NoError(t, err)
	_, err = CommitParentOrder(other, quote.OrderID, "")
	require.Error(t, err)
	_, err = PrepareParentOrder(other, topUp)
	require.ErrorIs(t, err, ErrParentAsset)
	for range 2 {
		posted, err := CommitParentOrder(root, quote.OrderID, "")
		require.NoError(t, err)
		assert.Equal(t, "root", posted.ActorType)
		assert.Equal(t, a.ParentID, posted.ActorID)
		assert.Equal(t, int64(0), posted.AvailableAfter)
	}
	for _, action := range []string{"issue_key", "add"} {
		line := ParentOrderLine{Points: "60"}
		if action == "add" {
			line.TokenID = item.TokenID
		}
		_, err = PrepareParentOrder(root, ParentOrderInput{Action: action, RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{line}})
		require.ErrorIs(t, err, ErrParentShortfall)
	}
	pause := ledgerOrder(t, a, "pause", ParentOrderLine{TokenID: item.TokenID})
	for _, row := range []struct{ id, kind string }{{issued.OrderID, "root"}, {quote.OrderID, "root"}, {pause.OrderID, "parent"}} {
		var entry ParentEntry
		require.NoError(t, DB.Where("order_id = ?", row.id).Take(&entry).Error)
		var audit ParentAudit
		require.NoError(t, DB.Where("target = ? AND result = ?", row.id, "posted").Take(&audit).Error)
		assert.Equal(t, row.kind, entry.ActorType)
		assert.Equal(t, row.kind, audit.ActorType)
		assert.Equal(t, a.ParentID, entry.ActorID)
		assert.Equal(t, a.ParentID, audit.ActorID)
	}
	assertLedgerBalances(t, a, 0, 7500000, 0)
	assertLedgerBalances(t, b, 10000000, 0, 0)
	assert.Equal(t, 7500000, ledgerKey(t, item.TokenID).RemainQuota)
}

func TestParentCopyAfterDeliveryWindowAndAuditRollback(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "180")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	voucher := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "60"})
	valid, item := order.Items[0], order.Items[1]
	original := ledgerKey(t, item.TokenID)
	assert.Equal(t, order.PostedAt+86400, item.DeliveryUntil)
	assert.Equal(t, voucher.PostedAt+86400, voucher.Items[0].DeliveryUntil)
	getBatch := ParentExtraction{OrderID: order.OrderID, ItemIDs: []int{valid.ID, item.ID}, Password: ledgerPassword}
	batch, err := ExtractParentOrder(p, getBatch)
	require.NoError(t, err)
	require.Len(t, batch, 2)
	assert.Equal(t, "sk-"+original.Key, batch[1].Secret)
	expired := []int{item.ID, voucher.Items[0].ID}
	require.NoError(t, DB.Model(&ParentDelivery{}).Where("item_id IN ?", expired).Update("expires_at", common.GetTimestamp()).Error)
	after, err := LookupParentOrder(p.ParentID, order.OrderID)
	require.NoError(t, err)
	assert.Empty(t, after.Items[1].ConfigVersion)
	assert.Zero(t, after.Items[1].DeliveryUntil)
	assert.NotEmpty(t, after.Items[0].ConfigVersion)
	require.NoError(t, LockParentFunds(p))
	batch, err = ExtractParentOrder(p, getBatch)
	require.ErrorIs(t, err, ErrParentDelivery)
	assert.Empty(t, batch)
	_, err = CopyParentKey(p, valid.TokenID, valid.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	_, err = ExtractParentOrder(p, ParentExtraction{OrderID: voucher.OrderID, ItemIDs: []int{voucher.Items[0].ID}, Password: ledgerPassword})
	require.ErrorIs(t, err, ErrParentDelivery)
	require.NoError(t, RecoverParentLedger(t.Context()))
	var remaining int64
	require.NoError(t, DB.Model(&ParentDelivery{}).Where("item_id IN ?", expired).Count(&remaining).Error)
	assert.Zero(t, remaining)
	_, err = ExtractParentOrder(p, ParentExtraction{OrderID: order.OrderID, ItemIDs: []int{item.ID}, Password: ledgerPassword})
	require.ErrorIs(t, err, ErrParentDelivery)
	_, err = CopyParentKey(p, item.TokenID, item.ConfigVersion, "incorrect")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	_, err = CopyParentKey(p, item.TokenID, valid.ConfigVersion, ledgerPassword)
	require.ErrorIs(t, err, ErrParentAsset)
	_, err = CopyParentKey(p, item.TokenID, item.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	secret, err := CopyParentKey(p, item.TokenID, item.ConfigVersion, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, "sk-"+original.Key, secret.Key)
	assert.Equal(t, original.CredentialVersion, ledgerKey(t, item.TokenID).CredentialVersion)
	var audit ParentAudit
	require.NoError(t, DB.Where("action = ?", "key-copy").Take(&audit).Error)
	assert.Equal(t, "parent", audit.ActorType)
	assert.NotContains(t, audit.Target, original.Key)
	root, err := ParentRootPrincipal(91, "session", p.ParentID, p.Version)
	require.NoError(t, err)
	ready := ledgerKey(t, valid.TokenID)
	quote, err := PrepareParentOrder(root, ParentOrderInput{Action: "reset", RateVersion: ParentRateVersion(), RequestID: common.GetUUID(), Items: []ParentOrderLine{{TokenID: valid.TokenID, ConfigVersion: valid.ConfigVersion}}})
	require.NoError(t, err)
	require.NoError(t, DB.Migrator().DropTable(&ParentAudit{}))
	secret, err = CopyParentKey(root, item.TokenID, item.ConfigVersion, "")
	require.Error(t, err)
	assert.Nil(t, secret)
	_, err = CommitParentOrder(root, quote.OrderID, "")
	require.Error(t, err)
	assert.Equal(t, ready.Key, ledgerKey(t, valid.TokenID).Key)
	require.NoError(t, DB.Model(&ParentDelivery{}).Where("item_id = ?", valid.ID).Count(&remaining).Error)
	assert.Equal(t, int64(1), remaining)
	lookup, err := LookupParentOrder(p.ParentID, quote.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "prepared", lookup.Status)
}

func TestParentCopyRacingResetCannotRevealAnotherVersion(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	item := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60", Models: []string{"model-A"}}).Items[0]
	old := ledgerKey(t, item.TokenID)
	ledgerOrder(t, p, "archive", ParentOrderLine{TokenID: old.Id})
	require.NoError(t, DecreaseUserQuota(old.UserId, 500010, false))
	require.NoError(t, DecreaseTokenQuota(old.Id, TokenQuotaKey(old.Id, old.Key, true), 500010))
	root, err := ParentRootPrincipal(7, "session", p.ParentID, p.Version)
	require.NoError(t, err)
	quote, err := PrepareParentOrder(root, ParentOrderInput{Action: "reset", RateVersion: ParentRateVersion(),
		RequestID: common.GetUUID(), Items: []ParentOrderLine{{TokenID: old.Id, ConfigVersion: item.ConfigVersion}}})
	require.NoError(t, err)
	start, done := make(chan struct{}), make(chan error, 1)
	go func() {
		<-start
		_, err := CommitParentOrder(root, quote.OrderID, "")
		done <- err
	}()
	close(start)
	key, copyErr := CopyParentKey(root, old.Id, item.ConfigVersion, "")
	require.NoError(t, <-done)
	var events []ParentAudit
	require.NoError(t, DB.Where("action IN ?", []string{"key-copy", "reset"}).Order("id").Find(&events).Error)
	if copyErr == nil {
		require.Len(t, events, 2)
		assert.Equal(t, "key-copy", events[0].Action)
		assert.Equal(t, "sk-"+old.Key, key.Key)
	} else {
		require.ErrorIs(t, copyErr, ErrParentAsset)
		assert.Nil(t, key)
		require.Len(t, events, 1)
	}
	assert.Equal(t, "reset", events[len(events)-1].Action)
	key, err = CopyParentKey(root, old.Id, item.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentAsset)
	assert.Nil(t, key)
	current := ledgerKey(t, old.Id)
	assert.NotEqual(t, old.Key, current.Key)
	assert.True(t, current.Archived)
	assert.Equal(t, old.ModelLimits, current.ModelLimits)
	assert.Equal(t, -10, current.RemainQuota)
	assertLedgerBalances(t, p, 0, -10, 0)
}

func TestParentFreezeBlocksPendingDelegationAndRevealButAllowsPause(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	item := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	key := ledgerKey(t, item.TokenID)
	root, err := ParentRootPrincipal(7, "session", p.ParentID, p.Version)
	require.NoError(t, err)
	add := ParentOrderInput{Action: "add", RateVersion: ParentRateVersion(), RequestID: common.GetUUID(), Items: []ParentOrderLine{{TokenID: item.TokenID, Points: "60"}}}
	pending, err := PrepareParentOrder(root, add)
	require.NoError(t, err)
	require.NoError(t, DB.Model(&ParentAccount{}).Where("id = ?", p.ParentID).Updates(map[string]any{"frozen": true, "version": 2}).Error)
	_, err = CommitParentOrder(root, pending.OrderID, "")
	require.ErrorIs(t, err, ErrParentChanged)
	frozen, err := ParentRootPrincipal(7, "session", p.ParentID, 2)
	require.NoError(t, err)
	_, err = CopyParentKey(p, item.TokenID, item.ConfigVersion, ledgerPassword)
	require.ErrorIs(t, err, ErrParentAccessDenied)
	_, err = CopyParentKey(frozen, item.TokenID, item.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentFrozen)
	for _, action := range []string{"issue_key", "add", "reset", "resume", "archive"} {
		add.Action = action
		_, err = PrepareParentOrder(frozen, add)
		require.ErrorIs(t, err, ErrParentFrozen, action)
	}
	_, err = ValidateUserToken(key.Key)
	require.NoError(t, err)
	ledgerOrder(t, frozen, "pause", ParentOrderLine{TokenID: item.TokenID})
	require.NoError(t, DB.Model(&ParentAccount{}).Where("id = ?", p.ParentID).Updates(map[string]any{"frozen": false, "version": 3}).Error)
	_, err = ValidateUserToken(key.Key)
	assert.Error(t, err)
	assert.Equal(t, "paused", ledgerKey(t, item.TokenID).ManagedStatus)
	assertLedgerBalances(t, p, 500000, 500000, 0)
}

func TestParentUnfreezeKeepsLinkedTokenDisable(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	key := ledgerKey(t, ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0].TokenID)
	change := ParentChange{ParentProfile: ParentProfile{Name: "A", Email: "billing-1@example.test", MaxBatch: 10},
		ParentID: p.ParentID, Version: p.Version, Frozen: true, TokensDisabled: true, ConfirmDisable: true}
	frozen, err := UpdateParentAccount(7, change)
	require.NoError(t, err)
	change.Version, change.Frozen, change.TokensDisabled = frozen.Version, false, false
	_, err = UpdateParentAccount(7, change)
	require.ErrorIs(t, err, ErrParentInvalid)
	change.TokensDisabled = true
	unfrozen, err := UpdateParentAccount(7, change)
	require.NoError(t, err)
	assert.False(t, unfrozen.Frozen)
	assert.True(t, unfrozen.TokensDisabled)
	token, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	require.ErrorIs(t, CheckManagedToken(token), errParentGrant)
	change.Version, change.TokensDisabled = unfrozen.Version, false
	_, err = UpdateParentAccount(7, change)
	require.NoError(t, err)
	token, err = ValidateUserToken(key.Key)
	require.NoError(t, err)
	require.NoError(t, CheckManagedToken(token))
}
