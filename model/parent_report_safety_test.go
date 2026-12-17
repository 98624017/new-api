package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentReportsQueuedAndChargedAsOneTask(t *testing.T) {
	p := setupParentLedger(t)
	other := createLedgerPrincipal(t, 2)
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, order.Items[0].TokenID)
	in := ParentTaskControlRequest{Action: "register", TaskID: "img_aabbccddeeff1122", Model: "mock-studio", Path: "/v1/images/generations", BodyHash: strings.Repeat("3", 64), ExpiresAt: common.GetTimestamp() + 3600}
	_, err := ResolveParentTask(key.Key, in)
	require.NoError(t, err)
	filter := ParentListFilter{ParentID: p.ParentID, TokenID: key.Id, Page: 1, Limit: 1}
	check := func(status string, held, spent int64, inFlight bool) {
		t.Helper()
		assets, err := filter.List("keys")
		require.NoError(t, err)
		keys := assets.Items.([]ParentKeyView)
		require.Len(t, keys, 1)
		assert.Equal(t, held, keys[0].HeldQuota)
		assert.Equal(t, spent, keys[0].UsedQuota)
		assert.Equal(t, inFlight, keys[0].InFlight)
		report, err := filter.List("tasks")
		require.NoError(t, err)
		require.Equal(t, int64(1), report.Total)
		rows := report.Items.([]ParentTaskView)
		require.Len(t, rows, 1)
		assert.Equal(t, in.TaskID, rows[0].OrderID)
		assert.Equal(t, key.Id, rows[0].TokenID)
		assert.Equal(t, status, rows[0].Status)
		assert.Equal(t, held+spent, rows[0].NetQuota)
		assert.Positive(t, rows[0].CreatedAt)
		raw, err := common.Marshal(report)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), key.Key)
		assert.NotContains(t, string(raw), "request_hash")
		assert.NotContains(t, string(raw), "price_version")
		pending := filter
		pending.Status, pending.Q, pending.Model = "in_flight", "aabb", in.Model
		active, err := pending.List("tasks")
		require.NoError(t, err)
		assert.Equal(t, inFlight, active.Total == 1)
		pending.ParentID = other.ParentID
		foreign, err := pending.List("tasks")
		require.NoError(t, err)
		assert.Zero(t, foreign.Total)
	}
	check("queued", 0, 0, true)
	_, err = ChangeParentGrant(in.TaskID, "accept")
	require.NoError(t, err)
	check("queued", 0, 0, true)
	require.NoError(t, DB.Model(&ParentGrant{}).Where("task_id = ?", in.TaskID).Update("status", grantDispatched).Error)
	check("pending", 0, 0, true)
	require.NoError(t, LOG_DB.Create(&Log{UserId: key.UserId, TokenId: key.Id, Type: LogTypeConsume, RequestId: in.TaskID, Quota: 140, CreatedAt: common.GetTimestamp(), Content: "private-prompt"}).Error)
	require.NoError(t, DB.Model(&key).Updates(map[string]any{"used_quota": 140, "remain_quota": key.RemainQuota - 140}).Error)
	_, err = RecordParentGrantResult(ParentTaskControlRequest{TaskID: in.TaskID, Result: "succeeded"})
	require.NoError(t, err)
	check("settled", 0, 140, false)
	report, err := filter.List("tasks")
	require.NoError(t, err)
	assert.Equal(t, "succeeded", report.Items.([]ParentTaskView)[0].Result)
	raw, err := common.Marshal(report.Items)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private-prompt")
}

func TestParentReportMissingSubmittedTaskKeepsChargeUnresolved(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	key := ledgerKey(t, ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0].TokenID)
	id := GenerateTaskID()
	require.NoError(t, LOG_DB.Create(&Log{
		Type: LogTypeConsume, TokenId: key.Id, UserId: key.UserId,
		RequestId: id, Quota: 40, CreatedAt: common.GetTimestamp(),
	}).Error)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, Status: "in_flight"}
	report, err := filter.List("tasks")
	require.NoError(t, err)
	rows := report.Items.([]ParentTaskView)
	require.Len(t, rows, 1)
	assert.Equal(t, id, rows[0].OrderID)
	assert.Equal(t, "unknown", rows[0].Status)
	assert.Empty(t, rows[0].Result)
	assert.True(t, rows[0].Async)
	assert.EqualValues(t, 40, rows[0].NetQuota)
	assert.Zero(t, rows[0].RefundedQuota)
}

func TestParentDailyUsageAndAvailableTrend(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "300")
	// 历史入账仍影响今天的余额，但不应单列为今天的交易。
	yesterday := parentDay(common.GetTimestamp())*parentDaySeconds - parentDayOffset - 1
	require.NoError(t, DB.Model(&ParentEntry{}).Where("parent_id = ?", p.ParentID).Update("created_at", yesterday).Error)
	issue := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	key := ledgerKey(t, issue.Items[0].TokenID)
	depositLedger(t, p, "60")
	codes := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "60"})
	var code Redemption
	require.NoError(t, DB.First(&code, codes.Items[0].CodeID).Error)
	require.NoError(t, DB.Model(&code).Update("expired_time", common.GetTimestamp()-1).Error)
	require.NoError(t, expireParentCode(code))
	require.NoError(t, AdjustParentBalance(7, ParentAdjustment{ParentID: p.ParentID, Action: "debit", Reference: common.GetUUID(), Reason: "correction", Points: "60", RateVersion: ParentRateVersion()}))
	orderID := GenerateTaskID()
	task := Task{TaskID: orderID, UserId: key.UserId, TokenId: key.Id, Status: TaskStatusInProgress, Quota: 400, CreatedAt: common.GetTimestamp()}
	require.NoError(t, DB.Create(&task).Error)
	require.NoError(t, DB.Model(&key).Update("used_quota", 400).Error)
	require.NoError(t, LOG_DB.Create(&Log{Type: LogTypeConsume, TokenId: key.Id, UserId: key.UserId, Quota: 400, CreatedAt: task.CreatedAt, RequestId: orderID}).Error)
	summary, err := GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.Equal(t, []string{"1500000", "2000000", "1500000", "2000000", "1500000"}, summary.AvailableTrend)
	assert.Equal(t, int64(1500000), summary.AvailableQuota)
	assert.Zero(t, summary.TodayUsedQuota)
	assert.Equal(t, int64(400), summary.HeldQuota)
	assert.Equal(t, yesterday+1, summary.DayStart)
	assert.GreaterOrEqual(t, summary.AsOf, summary.DayStart)
	assert.Less(t, summary.AsOf, summary.DayStart+86400)
	task.Status, task.Quota, task.FinishTime = TaskStatusSuccess, 350, common.GetTimestamp()
	task.PrivateData.Settlement = &TaskSettlement{OriginalQuota: 400, FinalQuota: 350, TokenAdjusted: true}
	require.NoError(t, DB.Save(&task).Error)
	require.NoError(t, DB.Model(&key).Update("used_quota", 350).Error)
	for range 2 {
		require.NoError(t, LOG_DB.Create(&Log{Type: LogTypeRefund, TokenId: key.Id, UserId: key.UserId, Quota: 50, CreatedAt: task.FinishTime, RequestId: orderID}).Error)
	}
	summary, err = GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.EqualValues(t, 350, summary.UsedQuota)
	assert.EqualValues(t, 350, summary.TodayUsedQuota)
	assert.Zero(t, summary.HeldQuota)
	// 同一计费用户的其他 Key 不能把无归属日志计入本母号。
	require.NoError(t, LOG_DB.Create(&[]Log{
		{Type: LogTypeConsume, TokenId: key.Id, UserId: key.UserId, Quota: 50, CreatedAt: task.FinishTime, RequestId: common.GetUUID()},
		{Type: LogTypeRefund, TokenId: key.Id, UserId: key.UserId, Quota: 450, CreatedAt: task.FinishTime, RequestId: common.GetUUID()},
		{Type: LogTypeConsume, TokenId: key.Id + 20, UserId: key.UserId, Quota: 500, CreatedAt: task.FinishTime, RequestId: common.GetUUID()},
	}).Error)
	summary, err = GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.EqualValues(t, -50, summary.TodayUsedQuota)
}
