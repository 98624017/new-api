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
	// Active sudo window allows repeat extract without retyping password.
	secrets, err := ExtractParentOrder(p, ex)
	require.NoError(t, err)
	assert.Equal(t, second, secrets[0].Secret)
	// Once sudo is locked, repeat extract requires explicit password again.
	require.NoError(t, LockParentFunds(p))
	secrets, err = ExtractParentOrder(p, ex)
	require.ErrorIs(t, err, ErrParentFundsDenied)
	assert.Empty(t, secrets)
	ex.Password = ledgerPassword
	secrets, err = ExtractParentOrder(p, ex)
	require.NoError(t, err)
	assert.Equal(t, second, secrets[0].Secret)
	require.NoError(t, LockParentFunds(p))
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
	codes, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 5}).List("codes")
	require.NoError(t, err)
	for _, row := range codes.Items.([]ParentCodeView) {
		assert.Equal(t, row.ID != receipt.Items[1].CodeID, row.Refunded)
	}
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

func TestParentCodeRefundAfterRecovery(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	code := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "60"}).Items[0]
	require.NoError(t, DB.Model(&Redemption{}).Where("id = ?", code.CodeID).Update("expired_time", common.GetTimestamp()-1).Error)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 1, Status: "expired"}
	list, err := filter.List("codes")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.False(t, list.Items.([]ParentCodeView)[0].Refunded)
	assertLedgerBalances(t, p, 0, 0, 500000)
	require.NoError(t, RecoverParentLedger(t.Context()))
	list, err = filter.List("codes")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.True(t, list.Items.([]ParentCodeView)[0].Refunded)
	assertLedgerBalances(t, p, 500000, 0, 0)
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

func TestParentActionTiersAndSudoWindow(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "6000")

	// L2 requires password before sudo is unlocked.
	keyOrder, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "issue_key",
		Items: []ParentOrderLine{{Points: "600", Note: "初始客户"}},
	})
	require.NoError(t, err)
	_, err = CommitParentOrder(p, keyOrder.OrderID, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)

	// Entering password commits L2 and unlocks 15-minute sudo window.
	issued, err := CommitParentOrder(p, keyOrder.OrderID, ledgerPassword)
	require.NoError(t, err)
	keyItem := issued.Items[0]

	// L2 follow-ups succeed without password while sudo is active.
	codeOrder, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "issue_code",
		Items: []ParentOrderLine{{Points: "600"}, {Points: "600"}},
	})
	require.NoError(t, err)
	issuedCodes, err := CommitParentOrder(p, codeOrder.OrderID, "")
	require.NoError(t, err)

	copied, err := CopyParentKey(p, keyItem.TokenID, keyItem.ConfigVersion, "")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(copied.Key, "sk-"))

	// L3 (reset key) ALWAYS requires explicit password even while sudo is active.
	resetOrder, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reset",
		Items: []ParentOrderLine{{TokenID: keyItem.TokenID, ConfigVersion: keyItem.ConfigVersion}},
	})
	require.NoError(t, err)
	_, err = CommitParentOrder(p, resetOrder.OrderID, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	_, err = CloseParentOrder(p, resetOrder.OrderID)
	require.NoError(t, err)

	// Lock sudo immediately.
	require.NoError(t, LockParentFunds(p))

	// Fresh batch first-extract still works without password within first_extract_until.
	batchSecrets, err := ExtractParentOrder(p, ParentExtraction{
		OrderID: issuedCodes.OrderID,
		ItemIDs: []int{issuedCodes.Items[0].ID, issuedCodes.Items[1].ID},
	})
	require.NoError(t, err)
	assert.Len(t, batchSecrets, 2)

	// After locking sudo, CopyParentKey and L2 commit reject empty password.
	_, err = CopyParentKey(p, keyItem.TokenID, keyItem.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	addOrder, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "add",
		Items: []ParentOrderLine{{TokenID: keyItem.TokenID, Points: "600"}},
	})
	require.NoError(t, err)
	_, err = CommitParentOrder(p, addOrder.OrderID, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	_, err = CloseParentOrder(p, addOrder.OrderID)
	require.NoError(t, err)

	// L0/L1 (edit, pause, resume, archive, unarchive) work without password even when sudo is locked.
	currentVersion := keyItem.ConfigVersion
	for _, step := range []struct {
		action string
		line   ParentOrderLine
	}{
		{"edit", ParentOrderLine{TokenID: keyItem.TokenID, ConfigVersion: keyItem.ConfigVersion, Note: "新备注", Group: "VIP"}},
		{"pause", ParentOrderLine{TokenID: keyItem.TokenID}},
		{"resume", ParentOrderLine{TokenID: keyItem.TokenID}},
		{"archive", ParentOrderLine{TokenID: keyItem.TokenID}},
		{"unarchive", ParentOrderLine{TokenID: keyItem.TokenID}},
	} {
		q, err := PrepareParentOrder(p, ParentOrderInput{
			RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: step.action,
			Items: []ParentOrderLine{step.line},
		})
		require.NoError(t, err, step.action)
		posted, err := CommitParentOrder(p, q.OrderID, "")
		require.NoError(t, err, step.action)
		assert.Equal(t, "posted", posted.Status, step.action)
		if step.action == "edit" {
			currentVersion = posted.Items[0].ConfigVersion
		}
	}

	// Re-unlock sudo and verify L3 forced void still rejects empty password.
	list, err := (ParentListFilter{ParentID: p.ParentID, TokenID: keyItem.TokenID, Page: 1, Limit: 1}).List("keys")
	require.NoError(t, err)
	currentVersion = list.Items.([]ParentKeyView)[0].ConfigVersion
	_, err = CopyParentKey(p, keyItem.TokenID, currentVersion, ledgerPassword)
	require.NoError(t, err)
	forceVoid, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "void", Force: true,
		Items: []ParentOrderLine{{CodeID: issuedCodes.Items[0].CodeID}},
	})
	require.NoError(t, err)
	_, err = CommitParentOrder(p, forceVoid.OrderID, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
	postedForce, err := CommitParentOrder(p, forceVoid.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, "posted", postedForce.Status)
}

func TestParentFundsLockoutRevokesAllSessions(t *testing.T) {
	p := setupParentLedger(t)
	other, _, _, err := OpenParentSession(ParentIdentity{Origin: parentTestOrigin, Email: "billing-1@example.test", Audience: "test-parent", ServiceID: "test-service", VerifiedAt: common.GetTimestamp() - 60}, true, false)
	require.NoError(t, err)
	depositLedger(t, p, "120")
	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := issued.Items[0]
	_, err = CopyParentKey(other, key.TokenID, key.ConfigVersion, ledgerPassword)
	require.NoError(t, err)
	proof, err := AuthorizeParentFunds(other, "order", "digest", ledgerPassword)
	require.NoError(t, err)
	add, err := PrepareParentOrder(other, ParentOrderInput{RequestID: common.GetUUID(), Action: "add", RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{TokenID: key.TokenID, Points: "10"}}})
	require.NoError(t, err)
	reset, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: "reset", Items: []ParentOrderLine{{TokenID: key.TokenID, ConfigVersion: key.ConfigVersion}}})
	require.NoError(t, err)
	for i := 0; i < 4; i++ {
		_, err = CommitParentOrder(p, reset.OrderID, "incorrect")
		require.ErrorIs(t, err, ErrParentFundsDenied)
	}
	_, err = CommitParentOrder(p, reset.OrderID, "incorrect")
	var locked *ParentFundsLockedError
	require.ErrorAs(t, err, &locked)
	require.Greater(t, locked.Until, common.GetTimestamp())
	var unlocked int64
	require.NoError(t, DB.Model(&ParentSession{}).Where("parent_id = ? AND funds_unlocked_until > 0", p.ParentID).Count(&unlocked).Error)
	assert.Zero(t, unlocked)
	_, err = CommitParentOrder(other, add.OrderID, "")
	require.ErrorIs(t, err, ErrParentRateLimited)
	require.ErrorIs(t, ConsumeParentFunds(DB, other, "order", "digest", proof), ErrParentRateLimited)
	copy, err := CopyParentKey(other, key.TokenID, key.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentRateLimited)
	assert.Nil(t, copy)
	secrets, err := ExtractParentOrder(p, ParentExtraction{OrderID: issued.OrderID, ItemIDs: []int{key.ID}})
	require.ErrorIs(t, err, ErrParentRateLimited)
	assert.Empty(t, secrets)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: key.TokenID})
	assertLedgerBalances(t, p, 500000, 500000, 0)
}

func TestParentReclaimUnusedKey(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "6000")
	require.NoError(t, DB.Model(&ParentAccount{}).Where("id = ?", p.ParentID).Update("max_order_quota", 5000000).Error)
	_, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: "issue_key", RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{Points: "601"}}})
	require.ErrorIs(t, err, ErrParentAmount)

	// 1. Fresh unused key (even after top-up and pause) can be reclaimed in full.
	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "600", Note: "误开客户"})
	keyID := issued.Items[0].TokenID
	ledgerOrder(t, p, "add", ParentOrderLine{TokenID: keyID, Points: "300"})
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: keyID})
	list, err := (ParentListFilter{ParentID: p.ParentID, TokenID: keyID, Page: 1, Limit: 1}).List("keys")
	require.NoError(t, err)
	version := list.Items.([]ParentKeyView)[0].ConfigVersion
	assert.True(t, list.Items.([]ParentKeyView)[0].CanReclaim)
	assertLedgerBalances(t, p, 42500000, 7500000, 0)

	// Reclaim in active sudo window (no password retype needed after prior ledgerOrder).
	reclaimQuote, err := PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reclaim",
		Items: []ParentOrderLine{{TokenID: keyID, ConfigVersion: version}},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(7500000), reclaimQuote.TotalQuota)
	assert.Equal(t, int64(50000000), reclaimQuote.AvailableAfter)
	reclaimed, err := CommitParentOrder(p, reclaimQuote.OrderID, "")
	require.NoError(t, err)
	assert.Equal(t, "posted", reclaimed.Status)
	assertLedgerBalances(t, p, 50000000, 0, 0)
	closed := ledgerKey(t, keyID)
	assert.Equal(t, "closed", closed.ManagedStatus)
	assert.Equal(t, common.TokenStatusDisabled, closed.Status)
	assert.Zero(t, closed.RemainQuota)
	require.ErrorIs(t, RecordParentKeyUse(closed.UserId, keyID, closed.Key), ErrParentAsset)
	require.NoError(t, DB.Create(&Redemption{Key: "post-close", Quota: 500, Status: common.RedemptionCodeStatusEnabled}).Error)
	_, err = RedeemByToken("post-close", closed.UserId, keyID, closed.Key)
	require.ErrorIs(t, err, ErrRedeemFailed)
	assertLedgerBalances(t, p, 50000000, 0, 0)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))

	// Closed key can no longer be extracted, copied, or reclaimed again.
	_, err = ExtractParentOrder(p, ParentExtraction{OrderID: issued.OrderID, ItemIDs: []int{issued.Items[0].ID}, Password: ledgerPassword})
	require.Error(t, err)
	_, err = CopyParentKey(p, keyID, version, ledgerPassword)
	require.Error(t, err)
	_, err = PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reclaim",
		Items: []ParentOrderLine{{TokenID: keyID, ConfigVersion: version}},
	})
	require.Error(t, err)

	// 2. Key with any task record cannot be reclaimed.
	withTask := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "600", Note: "有任务"})
	taskKey := ledgerKey(t, withTask.Items[0].TokenID)
	require.NoError(t, DB.Create(&Task{TaskID: GenerateTaskID(), UserId: taskKey.UserId, TokenId: taskKey.Id, Status: TaskStatusFailure, Quota: 0}).Error)
	_, err = PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reclaim",
		Items: []ParentOrderLine{{TokenID: taskKey.Id, ConfigVersion: withTask.Items[0].ConfigVersion}},
	})
	require.ErrorIs(t, err, ErrParentKeyUsed)

	// 3. Key with any consume log cannot be reclaimed.
	withLog := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "600", Note: "有日志"})
	logKey := ledgerKey(t, withLog.Items[0].TokenID)
	require.NoError(t, LOG_DB.Create(&Log{UserId: logKey.UserId, TokenId: logKey.Id, Type: LogTypeConsume, Quota: 10}).Error)
	_, err = PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reclaim",
		Items: []ParentOrderLine{{TokenID: logKey.Id, ConfigVersion: withLog.Items[0].ConfigVersion}},
	})
	require.ErrorIs(t, err, ErrParentKeyUsed)

	// 4. Key with an external redemption code cannot be reclaimed.
	withRedeem := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "600", Note: "外部兑入"})
	redeemKey := ledgerKey(t, withRedeem.Items[0].TokenID)
	require.NoError(t, DB.Create(&Redemption{Key: "ext-reclaim-test", Quota: 500000, Status: common.RedemptionCodeStatusEnabled}).Error)
	_, err = RedeemByToken("ext-reclaim-test", redeemKey.UserId, redeemKey.Id, redeemKey.Key)
	require.NoError(t, err)
	list, err = (ParentListFilter{ParentID: p.ParentID, TokenID: redeemKey.Id, Page: 1, Limit: 1}).List("keys")
	require.NoError(t, err)
	assert.False(t, list.Items.([]ParentKeyView)[0].CanReclaim)
	_, err = PrepareParentOrder(p, ParentOrderInput{
		RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Action: "reclaim",
		Items: []ParentOrderLine{{TokenID: redeemKey.Id, ConfigVersion: list.Items.([]ParentKeyView)[0].ConfigVersion}},
	})
	require.ErrorIs(t, err, ErrParentKeyUsed)
	require.NoError(t, ReconcileParentLedger(p.ParentID, 7))
}

func TestParentReclaimChecksSharedWallet(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			testParentSharedWalletShortfall(t, batch)
		})
	}
}

func testParentSharedWalletShortfall(t *testing.T, batch bool) {
	p := setupParentLedger(t)
	oldBatch := common.BatchUpdateEnabled
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	common.BatchUpdateEnabled = batch
	t.Cleanup(batchUpdate)
	depositLedger(t, p, "120")
	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	key, other := issued.Items[0], issued.Items[1]
	require.NoError(t, LockParentFunds(p))
	in := ParentOrderInput{RequestID: common.GetUUID(), Action: "reclaim", RateVersion: ParentRateVersion(),
		Items: []ParentOrderLine{{TokenID: key.TokenID, ConfigVersion: key.ConfigVersion}}}
	quote, err := PrepareParentOrder(p, in)
	require.NoError(t, err)

	// 另一把 Key 在报价后结算产生欠费，本把仍未使用。
	token := ledgerKey(t, other.TokenID)
	require.NoError(t, DecreaseTokenQuota(token.Id, TokenQuotaKey(token.Id, token.Key, true), 600000))
	require.NoError(t, DecreaseUserQuota(token.UserId, 600000, false))
	list, err := (ParentListFilter{ParentID: p.ParentID, TokenID: key.TokenID, Page: 1, Limit: 1}).List("keys")
	require.NoError(t, err)
	view := list.Items.([]ParentKeyView)[0]
	assert.False(t, view.CanReclaim)
	assert.True(t, view.ReclaimWalletShortfall)
	in.RequestID = common.GetUUID()
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentWalletShortfall)
	_, err = CommitParentOrder(p, quote.OrderID, ledgerPassword)
	require.ErrorIs(t, err, ErrParentWalletShortfall)
	batchUpdate()
	assertLedgerBalances(t, p, 0, 400000, 0)
	assert.Equal(t, 500000, ledgerKey(t, key.TokenID).RemainQuota)
	assert.Equal(t, -100000, ledgerKey(t, other.TokenID).RemainQuota)
	_, err = CopyParentKey(p, key.TokenID, key.ConfigVersion, "")
	require.ErrorIs(t, err, ErrParentFundsDenied)
}

func TestParentReclaimRequiresTrackedIssue(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	key := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	in := ParentOrderInput{RequestID: common.GetUUID(), Action: "reclaim", RateVersion: ParentRateVersion(),
		Items: []ParentOrderLine{{TokenID: key.TokenID, ConfigVersion: key.ConfigVersion}}}
	quote, err := PrepareParentOrder(p, in)
	require.NoError(t, err)

	// 模拟升级前的开通单，免费直连可能没有消费日志或额度变化。
	require.NoError(t, DB.Where("action = ?", "track_use").Delete(&ParentReceipt{}).Error)
	list, err := (ParentListFilter{ParentID: p.ParentID, TokenID: key.TokenID, Page: 1, Limit: 1}).List("keys")
	require.NoError(t, err)
	view := list.Items.([]ParentKeyView)[0]
	assert.False(t, view.CanReclaim)
	assert.False(t, view.ReclaimWalletShortfall)
	_, err = CommitParentOrder(p, quote.OrderID, "")
	require.ErrorIs(t, err, ErrParentKeyUsed)
	ledgerOrder(t, p, "add", ParentOrderLine{TokenID: key.TokenID, Points: "60"})
	in.RequestID = common.GetUUID()
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentKeyUsed)
	assertLedgerBalances(t, p, 0, 1000000, 0)
}

func TestParentConcurrentFirstUse(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	first := ledgerKey(t, order.Items[0].TokenID)
	second := ledgerKey(t, order.Items[1].TokenID)
	start := make(chan struct{})
	results := make(chan error, 3)
	for _, key := range []Token{first, second, first} {
		go func() {
			<-start
			results <- RecordParentKeyUse(key.UserId, key.Id, key.Key)
		}()
	}
	close(start)
	for range 3 {
		assert.NoError(t, <-results)
	}
	var count int64
	require.NoError(t, DB.Model(&ParentReceipt{}).Where("action = ?", "first_use").Count(&count).Error)
	assert.EqualValues(t, 2, count)
	list, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 2}).List("keys")
	require.NoError(t, err)
	rows := list.Items.([]ParentKeyView)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.False(t, row.CanReclaim)
	}
}

func TestParentReclaimBeforeBatchFlush(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	oldBatch, oldLogs := common.BatchUpdateEnabled, common.LogConsumeEnabled
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = oldBatch, oldLogs })
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(batchUpdate)
	for i, item := range order.Items {
		key := ledgerKey(t, item.TokenID)
		reclaim := ParentOrderInput{RequestID: common.GetUUID(), Action: "reclaim", RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{TokenID: key.Id, ConfigVersion: item.ConfigVersion}}}
		quote, err := PrepareParentOrder(p, reclaim)
		require.NoError(t, err)
		if i == 0 {
			// 信任免预扣时，连内存队列都可能还没有扣款。
			require.NoError(t, RecordParentKeyUse(key.UserId, key.Id, key.Key))
			require.NoError(t, RecordParentKeyUse(key.UserId, key.Id, key.Key))
		} else {
			require.NoError(t, DecreaseTokenQuota(key.Id, TokenQuotaKey(key.Id, key.Key, true), 12))
			require.NoError(t, DecreaseUserQuota(key.UserId, 12, false))
		}
		_, err = CommitParentOrder(p, quote.OrderID, "")
		require.ErrorIs(t, err, ErrParentKeyUsed)
		reclaim.RequestID = common.GetUUID()
		_, err = PrepareParentOrder(p, reclaim)
		require.ErrorIs(t, err, ErrParentKeyUsed)
	}
	list, err := (ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 2}).List("keys")
	require.NoError(t, err)
	for _, row := range list.Items.([]ParentKeyView) {
		assert.False(t, row.CanReclaim)
	}
	batchUpdate()
	assertLedgerBalances(t, p, 0, 999988, 0)
}
