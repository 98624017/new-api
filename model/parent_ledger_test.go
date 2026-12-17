package model

import (
	"encoding/base64"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const ledgerPassword = "synthetic-funds-pass"

func setupParentLedger(t *testing.T) ParentPrincipal {
	t.Helper()
	t.Setenv("PARENT_MANAGE_ORIGIN", parentTestOrigin)
	previous, previousLog := DB, LOG_DB
	db := openParentLedgerFixture(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		sqlDB.SetMaxOpenConns(1)
	} else {
		sqlDB.SetMaxOpenConns(5)
	}
	DB = db
	LOG_DB = db
	t.Cleanup(func() { DB, LOG_DB = previous, previousLog; require.NoError(t, sqlDB.Close()) })
	models := []any{&User{}, &Token{}, &Redemption{}, &Log{}, &Task{}, &Midjourney{}}
	models = append(models, ParentAccessModels()...)
	models = append(models, ParentTaskModels()...)
	models = append(models, ParentLedgerModels()...)
	require.NoError(t, db.AutoMigrate(models...))
	require.NoError(t, db.AutoMigrate(models...))
	t.Setenv("PARENT_DELIVERY_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 32))))
	require.NoError(t, db.Create(&ParentEntrance{Origin: parentTestOrigin, Audience: "test-parent", ServiceID: "test-service", Version: 1, Enabled: true}).Error)
	return createLedgerPrincipal(t, 1)
}

func createLedgerPrincipal(t *testing.T, id int) ParentPrincipal {
	t.Helper()
	hash, err := common.Password2Hash(ledgerPassword)
	require.NoError(t, err)
	email := fmt.Sprintf("billing-%d@example.test", id)
	require.NoError(t, DB.Create(&User{Id: id, ParentID: id, Username: fmt.Sprintf("managed-%d", id), Status: common.UserStatusEnabled, AffCode: fmt.Sprintf("P%d", id)}).Error)
	require.NoError(t, DB.Create(&ParentAccount{ID: id, BillingUserID: id, Email: email, Name: email, Version: 1, EmailVersion: 1, BrandVersion: 1, MaxBatch: MaxParentBatch, PasswordHash: hash, FundsVersion: 1}).Error)
	p, _, _, err := OpenParentSession(ParentIdentity{Origin: parentTestOrigin, Email: email, Audience: "test-parent", ServiceID: "test-service", VerifiedAt: common.GetTimestamp()}, true, false)
	require.NoError(t, err)
	return p
}

func depositLedger(t *testing.T, p ParentPrincipal, points string) {
	t.Helper()
	in := ParentAdjustment{Action: "deposit", ParentID: p.ParentID, Reference: common.GetUUID(), Points: points, Reason: "test receipt", RateVersion: ParentRateVersion()}
	require.NoError(t, AdjustParentBalance(7, in))
	require.NoError(t, AdjustParentBalance(7, in))
	in.Points = "1"
	require.Error(t, AdjustParentBalance(7, in))
}

func ledgerOrder(t *testing.T, p ParentPrincipal, action string, items ...ParentOrderLine) *ParentOrder {
	t.Helper()
	in := ParentOrderInput{RequestID: common.GetUUID(), Action: action, Items: items, RateVersion: ParentRateVersion()}
	prepared, err := PrepareParentOrder(p, in)
	require.NoError(t, err)
	receipt, err := CommitParentOrder(p, prepared.OrderID, ledgerPassword)
	require.NoError(t, err)
	require.Equal(t, "posted", receipt.Status)
	return receipt
}

func ledgerKey(t *testing.T, id int) Token {
	t.Helper()
	var key Token
	require.NoError(t, DB.First(&key, id).Error)
	return key
}

func ledgerSecret(t *testing.T, p ParentPrincipal, o *ParentOrder, idx int) string {
	t.Helper()
	secrets, err := ExtractParentOrder(p, ParentExtraction{OrderID: o.OrderID, ItemIDs: []int{o.Items[idx].ID}})
	require.NoError(t, err)
	require.Len(t, secrets, 1)
	return secrets[0].Secret
}

func assertLedgerBalances(t *testing.T, p ParentPrincipal, available, wallet, pending int64) {
	t.Helper()
	var b ParentBalance
	require.NoError(t, DB.First(&b, p.ParentID).Error)
	var u User
	require.NoError(t, DB.First(&u, p.BillingUserID).Error)
	assert.Equal(t, available, b.AvailableQuota, "available")
	assert.Equal(t, wallet, int64(u.Quota), "wallet")
	assert.Equal(t, pending, b.PendingQuota, "pending")
}

func TestParentQuotaPrecisionAndOverflow(t *testing.T) {
	for _, tt := range []struct {
		points string
		amount int64
	}{
		{"1", 8333}, {"100", 833333}, {"80", 666667}, {"300", 2500000}, {"240", 2000000},
		{"0.010", 83}, {"0.011", 92}, {"0.06", 500}, {"0.6", 5000}, {"1.5", 12500},
		{"119.4", 995000}, {"599.400", 4995000}, {"1199.4", 9995000}, {"6000", 50000000},
		{"500", 4166667}, {"499.98", 4166500}, {"1106804644422573.096", math.MaxInt64 - 7},
	} {
		q, err := quoteParentPoints(tt.points, "500000")
		require.NoError(t, err)
		assert.Equal(t, tt.amount, q)
	}
	half, err := quoteParentPoints("3", "10")
	require.NoError(t, err)
	assert.Equal(t, int64(1), half)
	highRate, err := quoteParentPoints("59.999", "9007199254740991")
	require.NoError(t, err)
	assert.EqualValues(t, 9007049134753412, highRate)
	for _, bad := range []string{"", "0", "0.000", "0.009", "-1", "+1", "1.", ".5", "1.5000", "1,5", "1e2", "01", "00.1", "1 ", "１２", "9000000000000000000", "1106804644422573.097"} {
		_, err := quoteParentPoints(bad, "500000")
		require.Error(t, err, bad)
	}
	p := setupParentLedger(t)
	depositLedger(t, p, "900000")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "900000"})
	key := ledgerKey(t, o.Items[0].TokenID)
	require.Equal(t, 7500000000, key.RemainQuota)
	for i := 0; i < 2; i++ {
		require.NoError(t, (TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id}).Adjust(1500000000))
		UpdateUserUsedQuotaAndRequestCount(key.UserId, 1500000000)
	}
	key = ledgerKey(t, key.Id)
	assert.Equal(t, 3000000000, key.UsedQuota)
	assertLedgerBalances(t, p, 0, 4500000000, 0)
	var u User
	require.NoError(t, DB.First(&u, p.BillingUserID).Error)
	assert.Equal(t, 3000000000, u.UsedQuota)
	require.NoError(t, DB.Model(&ParentBalance{}).Where("parent_id = ?", p.ParentID).Update("available_quota", int64(math.MaxInt64)).Error)
	require.Error(t, AdjustParentBalance(7, ParentAdjustment{ParentID: p.ParentID, Reference: common.GetUUID(), Points: "3", Reason: "overflow", Action: "credit", RateVersion: ParentRateVersion()}))
	assertLedgerBalances(t, p, math.MaxInt64, 4500000000, 0)
}

func TestParentFractionalFundingAndReservation(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "0.06")
	adjust := ParentAdjustment{ParentID: p.ParentID, Action: "debit", Reason: "test",
		RateVersion: ParentRateVersion(), Reference: common.GetUUID(), Points: "0.009"}
	require.ErrorIs(t, AdjustParentBalance(7, adjust), ErrParentAmount)
	adjust.Points = "0.011"
	require.NoError(t, AdjustParentBalance(7, adjust))
	require.NoError(t, AdjustParentBalance(7, adjust))
	assertLedgerBalances(t, p, 408, 0, 0)

	issued := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "0.01", LowPoints: "0.001"})
	key := ledgerKey(t, issued.Items[0].TokenID)
	assert.Equal(t, "0.001", key.LowPoints)
	ledgerOrder(t, p, "add", ParentOrderLine{TokenID: key.Id, Points: "0.011"})
	assert.Equal(t, 175, ledgerKey(t, key.Id).RemainQuota)

	// 两张码各 83 quota，若按 0.02 积分合并换算则会多扣 1 quota。
	codes := ledgerOrder(t, p, "issue_code", ParentOrderLine{Points: "0.010"}, ParentOrderLine{Points: "0.01"})
	assert.EqualValues(t, 166, codes.TotalQuota)
	assertLedgerBalances(t, p, 67, 175, 166)
	_, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: "issue_key",
		RateVersion: ParentRateVersion(), Items: []ParentOrderLine{{Points: "0.01"}}})
	require.ErrorIs(t, err, ErrParentShortfall)
	void := ledgerOrder(t, p, "void", ParentOrderLine{CodeID: codes.Items[0].CodeID}, ParentOrderLine{CodeID: codes.Items[1].CodeID})
	_, err = CommitParentOrder(p, void.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.EqualValues(t, 166, void.TotalQuota)
	assertLedgerBalances(t, p, 233, 175, 0)
}

func TestParentFractionalThresholdEditPreservesOriginalOrder(t *testing.T) {
	p := setupParentLedger(t)
	depositLedger(t, p, "1.011")
	original := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "1", LowPoints: "1"})
	id := original.Items[0].TokenID
	for _, tc := range []struct{ input, want string }{{"0.001", "0.001"}, {"0.000", "0"}} {
		key := ledgerKey(t, id)
		version, err := parentKeyConfigVersion(&key)
		require.NoError(t, err)
		ledgerOrder(t, p, "edit", ParentOrderLine{TokenID: id, ConfigVersion: version, LowPoints: tc.input})
		assert.Equal(t, tc.want, ledgerKey(t, id).LowPoints)
	}
	ledgerOrder(t, p, "add", ParentOrderLine{TokenID: id, Points: "0.011"})
	assertLedgerBalances(t, p, 0, 8425, 0)

	previousRate := common.QuotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = previousRate })
	common.QuotaPerUnit = 1000000
	receipt, err := LookupParentOrder(p.ParentID, original.OrderID)
	require.NoError(t, err)
	assert.Equal(t, "500000", receipt.RateVersion)
	assert.Equal(t, "1", receipt.Items[0].Points)
	assert.Equal(t, "1", receipt.Items[0].LowPoints)
	assert.EqualValues(t, 8333, receipt.TotalQuota)
}

func TestParentFractionalAmountStorageAndLimits(t *testing.T) {
	const maximum = "1106804644422573.096"
	p := setupParentLedger(t)
	depositLedger(t, p, maximum)
	for _, tc := range []struct {
		action string
		items  []ParentOrderLine
	}{
		{"issue_code", []ParentOrderLine{{Points: "1080863910568.919"}}},
		{"issue_key", []ParentOrderLine{{Points: maximum}, {Points: "0.01"}}},
		{"issue_key", []ParentOrderLine{{Points: "0.009"}}},
		{"issue_key", []ParentOrderLine{{Points: "0.01", LowPoints: "0.0001"}}},
		{"issue_key", []ParentOrderLine{{Points: "0.01", LowPoints: "1106804644422573.097"}}},
	} {
		_, err := PrepareParentOrder(p, ParentOrderInput{RequestID: common.GetUUID(), Action: tc.action, Items: tc.items, RateVersion: ParentRateVersion()})
		require.ErrorIs(t, err, ErrParentAmount)
	}
	assertLedgerBalances(t, p, math.MaxInt64-7, 0, 0)
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: maximum, LowPoints: maximum})
	item := order.Items[0]
	assert.Equal(t, maximum, item.Points)
	assert.Equal(t, maximum, item.LowPoints)
	assert.Equal(t, maximum, ledgerKey(t, item.TokenID).LowPoints)
	assert.EqualValues(t, math.MaxInt64-7, item.Quota)
	assertLedgerBalances(t, p, 0, math.MaxInt64-7, 0)
}

func debitParentTestTask(t *testing.T, key Token, amount int) Task {
	t.Helper()
	task := Task{TaskID: common.GetUUID(), UserId: key.UserId, TokenId: key.Id, Quota: amount, Status: TaskStatusInProgress, PrivateData: TaskPrivateData{ManagedToken: true, TokenId: key.Id, BillingSource: "wallet"}}
	require.NoError(t, (TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id, TokenKey: TokenQuotaKey(key.Id, key.Key, true)}).Adjust(amount))
	require.NoError(t, task.Insert())
	return task
}
