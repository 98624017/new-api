package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentResetPreservesHistoryAndInvalidatesPriorDelivery(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "1000")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "120"})
	id := order.Items[0].TokenID
	old := ledgerKey(t, id)
	task := Task{TaskID: "owned", TokenId: id, UserId: p.BillingUserID}
	require.NoError(t, task.Insert())
	line := ParentOrderLine{TokenID: id, ConfigVersion: order.Items[0].ConfigVersion}
	reset := ledgerOrder(t, p, "reset", line)
	again, err := CommitParentOrder(p, reset.OrderID, ledgerPassword)
	require.NoError(t, err)
	require.Equal(t, reset.Items[0].ConfigVersion, again.Items[0].ConfigVersion)
	current := ledgerKey(t, id)
	assert.Equal(t, old.CredentialVersion+1, current.CredentialVersion)
	assert.NotEqual(t, old.Key, current.Key)
	assert.Equal(t, old.RemainQuota, current.RemainQuota)
	assert.Equal(t, current.ManagedMask, reset.Items[0].Mask)
	assertLedgerBalances(t, p, 6833333, 1500000, 0)
	_, err = GetTokenByKey(old.Key, true)
	assert.Error(t, err)
	_, err = CopyParentKey(p, id, line.ConfigVersion, ledgerPassword)
	assert.ErrorIs(t, err, ErrParentAsset)
	_, err = ExtractParentOrder(p, ParentExtraction{OrderID: order.OrderID, ItemIDs: []int{order.Items[0].ID}, Password: ledgerPassword})
	assert.Error(t, err)
	_, ok, err := GetAuthorizedTask(p.BillingUserID, id, true, "owned")
	require.NoError(t, err)
	assert.True(t, ok)
	_, ok, err = GetAuthorizedTask(p.BillingUserID, order.Items[1].TokenID, true, "owned")
	require.NoError(t, err)
	assert.False(t, ok)
	list, err := GetAuthorizedTasks(p.BillingUserID, order.Items[1].TokenID, true, []any{"owned"})
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestParentGrantSurvivesRotationAndPauseOnce(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "500")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "120"})
	id := o.Items[0].TokenID
	key := ledgerKey(t, id)
	in := ParentTaskControlRequest{Action: "register", TaskID: "img_aaaaaaaaaaaaaaaa", Model: "gpt-image-1", Path: "/v1/images/generations", BodyHash: strings.Repeat("a", 64), ExpiresAt: common.GetTimestamp() + 3600}
	_, err := ResolveParentTask(key.Key, in)
	require.NoError(t, err)
	pending, err := HasParentGrant(DB, id)
	require.NoError(t, err)
	assert.True(t, pending)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, id).RemainQuota)
	_, err = ChangeParentGrant(in.TaskID, "accept")
	require.NoError(t, err)
	ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: id, ConfigVersion: o.Items[0].ConfigVersion})
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: id})
	_, err = ResolveParentTask(key.Key, ParentTaskControlRequest{Action: "resolve"})
	assert.Error(t, err)
	_, err = ParentDispatchToken(in.TaskID, in.Path, in.Query, strings.Repeat("b", 64), in.Model)
	require.Error(t, err)
	_, err = ParentDispatchToken(in.TaskID, in.Path, in.Query, in.BodyHash, "changed")
	require.Error(t, err)
	_, err = ParentDispatchToken(in.TaskID, in.Path, in.Query, in.BodyHash, in.Model)
	require.NoError(t, err)
	require.Error(t, DispatchParentGrant(in.TaskID, id+1, 100))
	require.NoError(t, DispatchParentGrant(in.TaskID, id, 0))
	require.Error(t, DispatchParentGrant(in.TaskID, id, 0))
	report := ParentTaskControlRequest{TaskID: in.TaskID, Result: "uncertain", FailureReason: "transport_unknown"}
	for i := 0; i < 2; i++ {
		_, err = RecordParentGrantResult(report)
		require.NoError(t, err)
	}
	_, err = RecordParentGrantResult(ParentTaskControlRequest{TaskID: in.TaskID, Result: "succeeded"})
	assert.Error(t, err)
	_, err = RecordParentGrantResult(ParentTaskControlRequest{TaskID: in.TaskID, Result: "failed", FailureReason: "https://example.test/private"})
	assert.Error(t, err)
	summary, err := ParentGrantResults([]string{in.TaskID})
	require.NoError(t, err)
	assert.Equal(t, ParentTaskResult{TokenID: id, Result: "uncertain", FailureReason: "transport_unknown"}, summary[in.TaskID])
	require.NoError(t, ExpireParentGrants())
	assert.Equal(t, key.RemainQuota, ledgerKey(t, id).RemainQuota)
	_, err = ChangeParentGrant(in.TaskID, "cancel")
	assert.Error(t, err)
}

func TestParentGrantRechecksAtAcceptanceAndExpiresWithoutCharging(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "500")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "120"})
	key := ledgerKey(t, o.Items[0].TokenID)
	in := ParentTaskControlRequest{Action: "register", TaskID: "img_bbbbbbbbbbbbbbbb", Model: "gpt-image-1", Path: "/v1/images/generations", BodyHash: strings.Repeat("a", 64), ExpiresAt: common.GetTimestamp() + 3600}
	_, err := ResolveParentTask(key.Key, in)
	require.NoError(t, err)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: key.Id})
	_, err = ChangeParentGrant(in.TaskID, "accept")
	require.Error(t, err)
	require.NoError(t, DB.Model(&ParentGrant{}).Where("task_id = ?", in.TaskID).Update("expires_at", common.GetTimestamp()).Error)
	require.NoError(t, ExpireParentGrants())
	pending, err := HasParentGrant(DB, key.Id)
	require.NoError(t, err)
	assert.False(t, pending)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, key.Id).RemainQuota)
}

func TestParentRotationAndGrantConcurrentCallsHaveOneWinner(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "500")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "120"})
	key := ledgerKey(t, o.Items[0].TokenID)
	root, err := ParentRootPrincipal(7, "root-session", p.ParentID, p.Version)
	require.NoError(t, err)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, actor := range []ParentPrincipal{p, root} {
		order, err := PrepareParentOrder(actor, ParentOrderInput{Action: "reset", RequestID: common.GetUUID(), RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{TokenID: key.Id, ConfigVersion: o.Items[0].ConfigVersion}}})
		require.NoError(t, err)
		go func() {
			<-start
			_, err := CommitParentOrder(actor, order.OrderID, ledgerPassword)
			results <- err
		}()
	}
	close(start)
	assert.ElementsMatch(t, []error{nil, ErrParentAsset}, []error{<-results, <-results})
	current := ledgerKey(t, key.Id)
	require.Equal(t, key.CredentialVersion+1, current.CredentialVersion)
	key = current

	now := common.GetTimestamp()
	in := ParentTaskControlRequest{Action: "register", TaskID: "img_cccccccccccccccc", Model: "gpt-image-1", Path: "/v1/images/generations", BodyHash: strings.Repeat("a", 64), ExpiresAt: now + 6*3600 + 2}
	_, err = ResolveParentTask(key.Key, in)
	require.NoError(t, err)
	var grant ParentGrant
	require.NoError(t, DB.First(&grant, "task_id = ?", in.TaskID).Error)
	assert.LessOrEqual(t, grant.ExpiresAt, common.GetTimestamp()+6*3600)
	_, err = ChangeParentGrant(in.TaskID, "accept")
	require.NoError(t, err)

	start = make(chan struct{})
	for range 2 {
		go func() {
			<-start
			results <- DispatchParentGrant(in.TaskID, key.Id, 200)
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, key.Id).RemainQuota)
}
