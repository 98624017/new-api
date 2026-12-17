package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentUsageProjectsEachChargeAndRefundOnce(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "120")
	receipt := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	key := ledgerKey(t, receipt.Items[0].TokenID)
	now := common.GetTimestamp()
	var tasks []Task
	for i, fixture := range []struct {
		id       string
		final    int
		adjusted bool
	}{
		{"partial", 60, true}, {"additional", 175, true}, {"failure", 0, true}, {"wallet-only", 0, false},
	} {
		at := now + int64(i)*2
		task := Task{TaskID: fixture.id, TokenId: key.Id, UserId: key.UserId, Quota: max(100, fixture.final), CreatedAt: at, FinishTime: at + 1, Status: TaskStatusSuccess,
			Properties: Properties{OriginModelName: "model-1", Input: "admin-only"}, PrivateData: TaskPrivateData{TokenId: key.Id, Key: "sensitive", Settlement: &TaskSettlement{OriginalQuota: 100, FinalQuota: fixture.final, TokenAdjusted: fixture.adjusted}}}
		if fixture.final == 0 {
			task.Status = TaskStatusFailure
		}
		tasks = append(tasks, task)
	}
	require.NoError(t, DB.Create(&tasks).Error)
	// 不完整日志、重复退款日志都不能改变主库回执，其他 Token 或同 ID 错误用户不能混入。
	require.NoError(t, LOG_DB.Create(&[]Log{
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeConsume, RequestId: "partial", Quota: 100, CreatedAt: now},
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeRefund, RequestId: "partial", Quota: 40, CreatedAt: now + 1},
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeRefund, RequestId: "partial", Quota: 40, CreatedAt: now + 1},
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeConsume, RequestId: "chat", Quota: 35, CreatedAt: now + 9, PromptTokens: 42, Content: "admin-only", Other: "sensitive", ModelName: "model-1"},
		{UserId: key.UserId + 1, TokenId: key.Id, Type: LogTypeConsume, RequestId: "wrong-user", Quota: 200, CreatedAt: now + 10},
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeError, RequestId: "error", Content: "admin-only", CreatedAt: now + 10},
	}).Error)
	rows, err := GetParentUsageByToken(key.Id, 0, 0, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, 8)
	used := int64(0)
	for i, row := range rows {
		assert.Equal(t, i+1, row.Id)
		assert.Equal(t, "model-1", row.ModelName)
		assert.Equal(t, "500000", row.QuotaPerUnit)
		assert.Equal(t, ParentPointsPerUnit, row.PointsPerUnit)
		assert.Equal(t, []string{"charge", "charge", "refund", "charge", "additional", "charge", "refund", "charge"}[i], row.UsageKind)
		assert.Equal(t, []int64{35, 100, 100, 100, 75, 100, 40, 100}[i], row.Quota)
		switch row.Type {
		case LogTypeRefund:
			used -= row.Quota
		case LogTypeConsume:
			used += row.Quota
		default:
			require.Fail(t, "unexpected log type")
		}
	}
	assert.Equal(t, int64(370), used)
	require.NotNil(t, rows[0].PromptTokens)
	assert.Equal(t, 42, *rows[0].PromptTokens)
	assert.Nil(t, rows[2].PromptTokens)
	encoded, err := common.Marshal(rows)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "admin-only")
	assert.NotContains(t, string(encoded), "sensitive")
	assert.NotContains(t, string(encoded), key.Key)
	next, err := GetParentUsageByToken(key.Id, now, 0, 2, 2)
	require.NoError(t, err)
	assert.Equal(t, rows[2:4], next)
	first, err := GetParentUsageByToken(key.Id, now+1, now+1, 0, 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "partial", first[0].OrderID)
	assert.Equal(t, "refund", first[0].UsageKind)
	other, err := GetParentUsageByToken(receipt.Items[1].TokenID, 0, 0, 0, 100)
	require.NoError(t, err)
	assert.Empty(t, other)
	filter := ParentListFilter{ParentID: p.ParentID, TokenID: key.Id, Page: 1, Limit: 10}
	report, err := filter.List("tasks")
	require.NoError(t, err)
	require.EqualValues(t, 5, report.Total)
	items := report.Items.([]ParentTaskView)
	assert.Empty(t, items[0].Result)
	assert.Equal(t, "chat", items[0].OrderID)
	assert.Equal(t, "failed", items[1].Result)
	assert.Zero(t, items[1].RefundedQuota)
	assert.EqualValues(t, 100, items[2].RefundedQuota)
	assert.EqualValues(t, 175, items[3].ChargedQuota)
	assert.EqualValues(t, 40, items[4].RefundedQuota)
	for _, item := range items {
		assert.Equal(t, item.NetQuota, item.ChargedQuota-item.RefundedQuota)
	}
	encoded, err = common.Marshal(items)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "admin-only")
	assert.NotContains(t, string(encoded), "sensitive")
}

func setupSeparateParentLogs(t *testing.T) {
	t.Helper()
	primary := LOG_DB
	LOG_DB = openParentLedgerFixture(t)
	handle, err := LOG_DB.DB()
	require.NoError(t, err)
	handle.SetMaxOpenConns(1)
	t.Cleanup(func() { LOG_DB = primary; require.NoError(t, handle.Close()) })
	require.NoError(t, LOG_DB.AutoMigrate(&Log{}))
}

func TestParentReportSeparateLogDatabaseIgnoresLateTaskRefund(t *testing.T) {
	p := setupParentLedger(t)
	setupSeparateParentLogs(t)
	today := parentDay(common.GetTimestamp())*parentDaySeconds - parentDayOffset
	key := Token{UserId: p.BillingUserID, ParentID: p.ParentID, CreatedTime: today - 100, Key: common.GetUUID(), ManagedStatus: "active"}
	require.NoError(t, DB.Create(&key).Error)
	id := GenerateTaskID()
	task := Task{UserId: key.UserId, TokenId: key.Id, TaskID: id, Status: TaskStatusFailure, Quota: 100, CreatedAt: today - 3, UpdatedAt: today - 1, FinishTime: today - 1,
		PrivateData: TaskPrivateData{TokenId: key.Id, Settlement: &TaskSettlement{OriginalQuota: 100, TokenAdjusted: true}}}
	require.NoError(t, DB.Create(&task).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeRefund, Quota: 100, CreatedAt: today, RequestId: id},
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeConsume, Quota: 19, CreatedAt: today, RequestId: "chat-only"},
	}).Error)
	summary, err := GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.EqualValues(t, 19, summary.TodayUsedQuota)
	rows, err := GetParentUsageByToken(key.Id, today, 0, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "chat-only", rows[0].OrderID)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, From: today}
	list, err := filter.List("tasks")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.Equal(t, "chat-only", list.Items.([]ParentTaskView)[0].OrderID)
}

func TestParentImageReportAcrossDays(t *testing.T) {
	p := setupParentLedger(t)
	setupSeparateParentLogs(t)
	const midnight = int64(1735660800) // 北京时间 2025-01-01 00:00
	key := Token{UserId: p.BillingUserID, ParentID: p.ParentID, CreatedTime: midnight - 3600, Key: common.GetUUID(), ManagedStatus: "active"}
	require.NoError(t, DB.Create(&key).Error)
	const id = "img_aabbccddeeff1122"
	grant := ParentGrant{TaskID: id, TokenID: key.Id, ParentID: p.ParentID, Model: "studio", Status: grantDispatched,
		Result: "succeeded", CreatedAt: midnight - 60, UpdatedAt: midnight + 60}
	require.NoError(t, DB.Create(&grant).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeConsume, Quota: 140, CreatedAt: midnight + 60, RequestId: id},
		{TokenId: key.Id, UserId: key.UserId + 1, Type: LogTypeConsume, Quota: 999, CreatedAt: midnight + 60, RequestId: id},
	}).Error)
	filter := ParentListFilter{ParentID: p.ParentID, TokenID: key.Id, Page: 1, Limit: 10}
	for _, tc := range []struct {
		from, to int64
		want     int
	}{
		{midnight - 86400, midnight - 1, 1},
		{midnight, midnight + 86399, 0},
		{midnight - 86400, midnight + 86399, 1},
		{0, 0, 1},
	} {
		filter.From, filter.To = tc.from, tc.to
		list, err := filter.List("tasks")
		require.NoError(t, err)
		rows := list.Items.([]ParentTaskView)
		require.Len(t, rows, tc.want)
		assert.EqualValues(t, tc.want, list.Total)
		if tc.want > 0 {
			assert.Equal(t, id, rows[0].OrderID)
			assert.Equal(t, grant.CreatedAt, rows[0].CreatedAt)
			assert.Equal(t, "settled", rows[0].Status)
			assert.Equal(t, "succeeded", rows[0].Result)
			assert.EqualValues(t, 140, rows[0].NetQuota)
		}
	}
	first, err := parentDailyUsage(p.ParentID, key.UserId, midnight-86400, midnight-1)
	require.NoError(t, err)
	assert.Zero(t, first)
	second, err := parentDailyUsage(p.ParentID, key.UserId, midnight, midnight+86399)
	require.NoError(t, err)
	assert.EqualValues(t, 140, second)
	usage, err := GetParentUsageByToken(key.Id, midnight, midnight+86399, 0, 10)
	require.NoError(t, err)
	require.Len(t, usage, 1)
	assert.EqualValues(t, 140, usage[0].Quota)

	// 退款晚于网关回报且不再更新授权。第三天不能产生独立的负数任务。
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeRefund, Quota: 140, CreatedAt: midnight + 86400, RequestId: id},
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeConsume, Quota: 9, CreatedAt: midnight - 1, RequestId: "chat"},
	}).Error)
	filter.From, filter.To = midnight+86400, 0
	list, err := filter.List("tasks")
	require.NoError(t, err)
	assert.Zero(t, list.Total)
	filter.From, filter.To, filter.Limit, filter.Page = 0, midnight-1, 1, 2
	list, err = filter.List("tasks")
	require.NoError(t, err)
	require.EqualValues(t, 2, list.Total)
	rows := list.Items.([]ParentTaskView)
	require.Len(t, rows, 1)
	refund := rows[0]
	assert.Equal(t, id, refund.OrderID)
	assert.Equal(t, "refunded", refund.Status)
	assert.EqualValues(t, 140, refund.ChargedQuota)
	assert.EqualValues(t, 140, refund.RefundedQuota)
	assert.Zero(t, refund.NetQuota)
	filter.Page, filter.Status, filter.Batch, filter.Root = 1, "refunded", id, true
	list, err = filter.List("tasks")
	require.NoError(t, err)
	assert.EqualValues(t, 1, list.Total)
	assert.Equal(t, []ParentTaskView{refund}, list.Items)

	// 另一把 Key 上相同请求号的独立日志仍按自身记账日展示。
	other := Token{UserId: key.UserId, ParentID: p.ParentID, CreatedTime: key.CreatedTime, Key: common.GetUUID(), ManagedStatus: "active"}
	require.NoError(t, DB.Create(&other).Error)
	require.NoError(t, LOG_DB.Create(&Log{TokenId: other.Id, UserId: key.UserId, Type: LogTypeConsume, Quota: 23,
		CreatedAt: midnight + 10, RequestId: id}).Error)
	filter = ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, From: midnight, Batch: id}
	list, err = filter.List("tasks")
	require.NoError(t, err)
	rows = list.Items.([]ParentTaskView)
	require.Len(t, rows, 1)
	assert.Equal(t, other.Id, rows[0].TokenID)
	assert.EqualValues(t, 23, rows[0].NetQuota)
	filter.From, filter.To = 0, midnight-1
	list, err = filter.List("tasks")
	require.NoError(t, err)
	assert.Equal(t, []ParentTaskView{refund}, list.Items)
}

func TestParentImageReportPartialRefundAfterWindow(t *testing.T) {
	p := setupParentLedger(t)
	key := Token{UserId: p.BillingUserID, ParentID: p.ParentID, CreatedTime: 1, Key: common.GetUUID(), ManagedStatus: "active"}
	require.NoError(t, DB.Create(&key).Error)
	const id = "img_1234567890abcdef"
	require.NoError(t, DB.Create(&ParentGrant{TaskID: id, TokenID: key.Id, ParentID: p.ParentID, Model: "studio",
		Status: grantDispatched, Result: "succeeded", CreatedAt: 10, UpdatedAt: 20}).Error)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeConsume, Quota: 140, CreatedAt: 20, RequestId: id},
		{UserId: key.UserId, TokenId: key.Id, Type: LogTypeRefund, Quota: 30, CreatedAt: 21, RequestId: id},
	}).Error)
	filter := ParentListFilter{ParentID: p.ParentID, From: 10, To: 20, Page: 1, Limit: 10, Model: "studio"}
	list, err := filter.List("tasks")
	require.NoError(t, err)
	rows := list.Items.([]ParentTaskView)
	require.Len(t, rows, 1)
	assert.Equal(t, "settled", rows[0].Status)
	assert.EqualValues(t, 140, rows[0].ChargedQuota)
	assert.EqualValues(t, 30, rows[0].RefundedQuota)
	assert.EqualValues(t, 110, rows[0].NetQuota)
	assert.EqualValues(t, 21, rows[0].UpdatedAt)
	filter.To = 0
	combined, err := filter.List("tasks")
	require.NoError(t, err)
	assert.Equal(t, list, combined)
}
