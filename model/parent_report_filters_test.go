package model

import (
	"database/sql"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentReportRetainsPreDispatchFailure(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, o.Items[0].TokenID)
	in := ParentTaskControlRequest{Action: "register", TaskID: "img_1111222233334444", Model: "mock-studio",
		Path: "/v1/images/generations", BodyHash: strings.Repeat("8", 64), ExpiresAt: common.GetTimestamp() + 600}
	_, err := ResolveParentTask(key.Key, in)
	require.NoError(t, err)
	_, err = ChangeParentGrant(in.TaskID, "accept")
	require.NoError(t, err)
	_, err = ChangeParentGrant(in.TaskID, "cancel")
	require.NoError(t, err)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10}
	list, err := filter.List("tasks")
	require.NoError(t, err)
	require.Zero(t, list.Total, "an unreported cancellation is not proof of a failed task")
	for range 2 {
		_, err = RecordParentGrantResult(ParentTaskControlRequest{TaskID: in.TaskID, Result: "failed", FailureReason: "insufficient_balance"})
		require.NoError(t, err)
	}
	for _, f := range []ParentListFilter{filter, {Root: true, Page: 1, Limit: 1, Status: "failed", TokenID: key.Id, Model: in.Model}} {
		list, err = f.List("tasks")
		require.NoError(t, err)
		require.EqualValues(t, 1, list.Total)
		row := list.Items.([]ParentTaskView)[0]
		assert.Equal(t, in.TaskID, row.OrderID)
		assert.Equal(t, "failed", row.Status)
		assert.Equal(t, "failed", row.Result)
		assert.Equal(t, "insufficient_balance", row.FailureReason)
		assert.Zero(t, row.ChargedQuota)
		assert.Zero(t, row.RefundedQuota)
		assert.Zero(t, row.NetQuota)
	}
	filter.Status = "in_flight"
	list, err = filter.List("tasks")
	require.NoError(t, err)
	assert.Zero(t, list.Total)
	filter.ParentID, filter.Status = p.ParentID+1, ""
	list, err = filter.List("tasks")
	require.NoError(t, err)
	assert.Zero(t, list.Total)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, key.Id).RemainQuota)
}

func TestParentReportAssetSuffixOnlySearchesVisibleCharacters(t *testing.T) {
	p := setupParentLedger(t)
	const suffix = "ab21"
	for i := 1; i <= 2; i++ {
		r := Redemption{UserId: i, ParentID: i, Key: strconv.Itoa(i) + "f23456789abcdef123456789abc" + suffix, Quota: 500000, Status: common.RedemptionCodeStatusEnabled}
		require.NoError(t, DB.Create(&r).Error)
	}
	key := Token{UserId: 91, Key: "native-platform-secret-" + suffix, RemainQuota: 120}
	require.NoError(t, DB.Create(&key).Error)
	for _, test := range []struct {
		resource string
		filter   ParentListFilter
	}{
		{"codes", ParentListFilter{ParentID: p.ParentID}},
		{"keys", ParentListFilter{Root: true, Source: "platform"}},
	} {
		f := test.filter
		f.Page, f.Limit, f.Q = 1, 20, suffix
		list, err := f.List(test.resource)
		require.NoError(t, err)
		require.EqualValues(t, 1, list.Total)
		if test.resource == "codes" {
			row := list.Items.([]ParentCodeView)[0]
			assert.Equal(t, p.ParentID, row.ParentID)
			assert.True(t, strings.HasSuffix(row.Mask, suffix))
		} else {
			assert.Equal(t, MaskTokenKey(key.Key), list.Items.([]ParentKeyView)[0].Mask)
		}
		for _, q := range []string{"b21", "_b21", "%b21", "cab21", "-ab21", "ret-"} {
			f.Q = q
			list, err = f.List(test.resource)
			require.NoError(t, err)
			assert.Zero(t, list.Total, q)
		}
	}
}

func TestParentKeyStatusFilterMatchesDisplay(t *testing.T) {
	p := setupParentLedger(t)
	for _, tc := range []struct {
		managed string
		status  int
		expiry  int64
		want    string
	}{
		{"lost", common.TokenStatusDisabled, 1, "lost"},
		{"active", common.TokenStatusDisabled, 1, "paused"},
		{"active", common.TokenStatusExhausted, 1, "expired"},
		{"active", common.TokenStatusEnabled, -1, "exhausted"},
	} {
		token := Token{ParentID: p.ParentID, UserId: p.BillingUserID, Key: "status-" + tc.want,
			ManagedStatus: tc.managed, Status: tc.status, ExpiredTime: tc.expiry}
		require.NoError(t, DB.Create(&token).Error)
		filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, Status: tc.want}
		list, err := filter.List("keys")
		require.NoError(t, err)
		require.EqualValues(t, 1, list.Total, tc.want)
		rows := list.Items.([]ParentKeyView)
		require.Len(t, rows, 1)
		assert.Equal(t, token.Id, rows[0].ID)
		assert.Equal(t, tc.want, rows[0].Status)
	}
}

func TestParentReportQuotaRangeAndLowBalance(t *testing.T) {
	p := setupParentLedger(t)
	const large = 8333333333333333333
	var records []Token
	for i, fixture := range []struct {
		quota int
		low   string
		state string
	}{
		{large, "1000000000000000", "active"},
		{large + 1, "1000000000000000", "active"},
		{500000, "60", "active"},
		{0, "1", "active"},
		{1, "0", "active"},
		{1, "", "active"},
		{1, "60", "paused"},
		{1, "60", "expired"},
		{666667, "80", "active"},
		{666668, "80", "active"},
	} {
		token := Token{ParentID: p.ParentID, UserId: p.BillingUserID, Key: "quota-sample-" + strconv.Itoa(i),
			ManagedStatus: fixture.state, LowPoints: fixture.low, Status: common.TokenStatusEnabled,
			RemainQuota: fixture.quota, ExpiredTime: -1}
		if fixture.quota == 0 {
			token.Status = common.TokenStatusExhausted
		}
		if fixture.state == "expired" {
			token.ManagedStatus = "active"
			token.ExpiredTime = common.GetTimestamp() - 1
		}
		require.NoError(t, DB.Create(&token).Error)
		records = append(records, token)
	}
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10, LowBalance: true}
	list, err := filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 4, list.Total)
	rows := list.Items.([]ParentKeyView)
	require.Len(t, rows, 4)
	assert.Equal(t, records[8].Id, rows[0].ID)
	assert.Equal(t, records[3].Id, rows[1].ID)
	assert.Equal(t, records[2].Id, rows[2].ID)
	assert.Equal(t, records[0].Id, rows[3].ID)
	filter.MinQuota, filter.MaxQuota = "500000", "500000"
	list, err = filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.Equal(t, records[2].Id, list.Items.([]ParentKeyView)[0].ID)
	filter.MinQuota, filter.MaxQuota = "", "0"
	list, err = filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.Equal(t, records[3].Id, list.Items.([]ParentKeyView)[0].ID)
	filter.LowBalance = false
	filter.MinQuota, filter.MaxQuota = strconv.Itoa(large+1), ""
	list, err = filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.Equal(t, records[1].Id, list.Items.([]ParentKeyView)[0].ID)
	for _, value := range []string{"-0", "-01", "-9223372036854775809", "1.2", "+1", "01", "9223372036854775808", "101"} {
		filter.MinQuota, filter.MaxQuota = value, "100"
		_, err = filter.List("keys")
		require.ErrorIs(t, err, ErrParentRequest)
	}
	filter.MinQuota, filter.MaxQuota, filter.LowBalance = "", "", true
	require.NoError(t, DB.Model(&ParentAccount{}).Where("id = ?", p.ParentID).Update("tokens_disabled", true).Error)
	list, err = filter.List("keys")
	require.NoError(t, err)
	assert.Zero(t, list.Total)
}

func TestParentFractionalLowBalancePages(t *testing.T) {
	p := setupParentLedger(t)
	var matches []int
	for _, tc := range []struct {
		low     string
		quota   int
		matches bool
	}{
		{"0.001", 7, true}, {"0.001", 8, true}, {"0.001", 9, false},
		{"0.01", 83, true}, {"0.01", 84, false},
		{"0.011", 92, true}, {"0.011", 93, false},
		{"60.1", 500833, true}, {"60.1", 500834, false},
		{"60", 500000, true}, {"60", 500001, false},
		{"1106804644422573.096", math.MaxInt64 - 7, true},
		{"1106804644422573.096", math.MaxInt64 - 6, false},
		{"0.001", math.MinInt64, true},
	} {
		key := Token{ParentID: p.ParentID, UserId: p.BillingUserID, Key: common.GetUUID(),
			ManagedStatus: "active", LowPoints: tc.low, Status: common.TokenStatusEnabled,
			RemainQuota: tc.quota, ExpiredTime: -1}
		require.NoError(t, DB.Create(&key).Error)
		if tc.matches {
			matches = append(matches, key.Id)
		}
	}
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 3, LowBalance: true}
	var got []int
	for ; len(got) < len(matches); filter.Page++ {
		list, err := filter.List("keys")
		require.NoError(t, err)
		require.EqualValues(t, len(matches), list.Total)
		rows := list.Items.([]ParentKeyView)
		require.Len(t, rows, min(filter.Limit, len(matches)-len(got)))
		for _, row := range rows {
			got = append(got, row.ID)
		}
	}
	assert.ElementsMatch(t, matches, got)
}

func TestParentReportPlatformLastUseExcludesRedemption(t *testing.T) {
	setupParentLedger(t)
	user := User{Id: 77, Username: "platform", AffCode: "platform", Status: common.UserStatusEnabled}
	key := Token{UserId: user.Id, Key: common.GetUUID(), CreatedTime: 100, AccessedTime: 100, Status: common.TokenStatusEnabled}
	code := Redemption{Key: common.GetUUID(), Quota: 600}
	require.NoError(t, DB.Create(&user).Error)
	require.NoError(t, DB.Create(&key).Error)
	require.NoError(t, DB.Create(&code).Error)
	_, err := RedeemByToken(code.Key, user.Id, key.Id, key.Key)
	require.NoError(t, err)
	filter := ParentListFilter{Root: true, Source: "platform", TokenID: key.Id, Page: 1, Limit: 10}
	list, err := filter.List("keys")
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Zero(t, list.Items.([]ParentKeyView)[0].LastUsedAt)

	// 历史充值及退款也会刷新 accessed_time，不能据此推算消费时间。
	require.NoError(t, LOG_DB.Create(&[]Log{
		{UserId: user.Id, TokenId: key.Id, Type: LogTypeConsume, CreatedAt: 120},
		{UserId: user.Id, TokenId: key.Id, Type: LogTypeRefund, CreatedAt: 160},
		{UserId: user.Id, TokenId: key.Id + 1, Type: LogTypeConsume, CreatedAt: 180},
		{UserId: user.Id + 1, TokenId: key.Id, Type: LogTypeConsume, CreatedAt: 200},
	}).Error)
	list, err = filter.List("keys")
	require.NoError(t, err)
	assert.EqualValues(t, 120, list.Items.([]ParentKeyView)[0].LastUsedAt)
}

func TestParentReclaimListByActor(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	key := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	// 只读事务会拒绝列表查询中的 FOR UPDATE。
	readOnly := DB.Begin(&sql.TxOptions{ReadOnly: true})
	require.NoError(t, readOnly.Error)
	t.Cleanup(func() { require.NoError(t, readOnly.Rollback().Error) })
	DB, LOG_DB = readOnly, readOnly
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 1, TokenID: key.TokenID}
	for _, root := range []bool{false, true} {
		filter.Root = root
		list, err := filter.List("keys")
		require.NoError(t, err)
		require.Len(t, list.Items, 1)
		data, err := common.Marshal(list.Items)
		require.NoError(t, err)
		if root {
			assert.NotContains(t, string(data), `"can_reclaim"`)
			assert.NotContains(t, string(data), `"reclaim_wallet_shortfall"`)
		} else {
			assert.Contains(t, string(data), `"can_reclaim":true`)
			assert.Contains(t, string(data), `"reclaim_wallet_shortfall":false`)
		}
	}
}

func TestParentReclaimListWithEarlierConsumeLog(t *testing.T) {
	p := setupParentLedger(t)
	setupSeparateParentLogs(t)
	depositLedger(t, p, "60")
	item := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	key := ledgerKey(t, item.TokenID)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 1, TokenID: key.Id}
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: key.Id, UserId: key.UserId + 1, Type: LogTypeConsume, CreatedAt: key.CreatedTime},
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeRefund, CreatedAt: key.CreatedTime},
	}).Error)
	list, err := filter.List("keys")
	require.NoError(t, err)
	require.True(t, list.Items.([]ParentKeyView)[0].CanReclaim)
	in := ParentOrderInput{RequestID: common.GetUUID(), Action: "reclaim", RateVersion: ParentRateVersion(),
		Items: []ParentOrderLine{{TokenID: key.Id, ConfigVersion: item.ConfigVersion}}}
	quote, err := PrepareParentOrder(p, in)
	require.NoError(t, err)

	require.NoError(t, LOG_DB.Create(&Log{TokenId: key.Id, UserId: key.UserId, Type: LogTypeConsume, CreatedAt: key.CreatedTime - 1}).Error)
	list, err = filter.List("keys")
	require.NoError(t, err)
	view := list.Items.([]ParentKeyView)[0]
	assert.Zero(t, view.LastUsedAt)
	assert.False(t, view.CanReclaim)
	assert.False(t, view.ReclaimWalletShortfall)
	in.RequestID = common.GetUUID()
	_, err = PrepareParentOrder(p, in)
	require.ErrorIs(t, err, ErrParentKeyUsed)
	_, err = CommitParentOrder(p, quote.OrderID, "")
	require.ErrorIs(t, err, ErrParentKeyUsed)
	assertLedgerBalances(t, p, 0, 500000, 0)
}

func TestParentReportLastUseTracksRequestsNotIssuanceOrRefund(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "60")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, o.Items[0].TokenID)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10}
	list, err := filter.List("keys")
	require.NoError(t, err)
	require.Zero(t, list.Items.([]ParentKeyView)[0].LastUsedAt)
	at := key.CreatedTime + 1
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeConsume, CreatedAt: at, Quota: 200},
		{TokenId: key.Id, UserId: key.UserId, Type: LogTypeRefund, CreatedAt: at + 1, Quota: 200},
		{TokenId: key.Id, UserId: key.UserId + 1, Type: LogTypeConsume, CreatedAt: at + 2, Quota: 700},
	}).Error)
	list, err = filter.List("keys")
	require.NoError(t, err)
	assert.Equal(t, at, list.Items.([]ParentKeyView)[0].LastUsedAt)
}

func TestParentReportArchivedAndSignedBalances(t *testing.T) {
	p := setupParentLedger(t)
	legacy := Token{ParentID: p.ParentID, UserId: p.BillingUserID, Key: common.GetUUID(), ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: 100}
	debt := Token{ParentID: p.ParentID, UserId: p.BillingUserID, Key: common.GetUUID(), ManagedStatus: "active", Status: common.TokenStatusExhausted, RemainQuota: -10, LowPoints: "1", Archived: true}
	for _, token := range []*Token{&legacy, &debt} {
		require.NoError(t, DB.Create(token).Error)
	}
	require.NoError(t, DB.Model(&legacy).Update("archived", nil).Error)
	filter := ParentListFilter{ParentID: p.ParentID, Page: 1, Limit: 10}
	list, err := filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	assert.Equal(t, legacy.Id, list.Items.([]ParentKeyView)[0].ID)
	assert.False(t, list.Items.([]ParentKeyView)[0].Archived)
	filter.Archived, filter.LowBalance, filter.MinQuota, filter.MaxQuota = true, true, "-9223372036854775808", "-1"
	list, err = filter.List("keys")
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	row := list.Items.([]ParentKeyView)[0]
	assert.True(t, row.Archived)
	assert.Equal(t, "exhausted", row.Status)
	encoded, err := common.Marshal(row)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"remain_quota":"-10"`)
	for _, column := range []string{"direct_quota", "redeemed_quota", "sealed_quota"} {
		assert.NotContains(t, string(encoded), column)
	}
	require.NoError(t, DB.Model(&debt).Update("managed_status", "paused").Error)
	list, err = filter.List("keys")
	require.NoError(t, err)
	assert.Zero(t, list.Total)
	summary, err := GetParentSummary(p.ParentID)
	require.NoError(t, err)
	assert.EqualValues(t, 90, summary.KeyQuota)
	assert.EqualValues(t, 100, summary.UsableQuota)
}
