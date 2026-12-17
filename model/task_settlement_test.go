package model

import (
	"errors"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 模拟早期 026 留存的表。新安装不创建，生产恢复只处理有可信凭据的历史记录。
type legacyTaskCharge struct {
	ID        int
	TokenID   int
	OrderID   string
	Status    string
	NetQuota  int64
	Async     bool
	UpdatedAt int64
}

func (legacyTaskCharge) TableName() string { return "parent_charges" }

func TestTaskSettlementManagedRecoveryRetriesKnownFailure(t *testing.T) {
	p := setupParentLedger(t)
	require.False(t, DB.Migrator().HasTable("parent_charges"))
	require.NoError(t, recoverParentCharges(t.Context()))
	require.NoError(t, DB.AutoMigrate(&legacyTaskCharge{}))
	depositLedger(t, p, "60")
	order := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	token := ledgerKey(t, order.Items[0].TokenID)
	task := debitParentTestTask(t, token, 12)
	task.Status, task.PrivateData.ManagedOutcome = TaskStatusFailure, "refunded"
	require.NoError(t, task.Update())
	charge := legacyTaskCharge{TokenID: token.Id, OrderID: task.TaskID, Async: true, Status: "pending", NetQuota: 12}
	require.NoError(t, DB.Create(&charge).Error)
	probeErr := errors.New("private metadata error")
	require.NoError(t, DB.Callback().Row().Before("gorm:row").Register("test:legacy_probe", func(tx *gorm.DB) {
		tx.AddError(probeErr)
	}))
	err := RecoverParentLedger(t.Context())
	require.NoError(t, DB.Callback().Row().Remove("test:legacy_probe"))
	require.ErrorIs(t, err, probeErr)
	assert.Contains(t, err.Error(), "检查历史扣款表")
	assert.NotContains(t, err.Error(), probeErr.Error())
	require.NoError(t, DB.First(&charge, charge.ID).Error)
	assert.Equal(t, "pending", charge.Status)
	assert.Equal(t, token.RemainQuota-12, ledgerKey(t, token.Id).RemainQuota)

	require.NoError(t, DB.Model(&token).Update("parent_id", p.ParentID+1).Error)
	for range 2 {
		err := recoverParentCharges(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "历史任务")
		assert.Contains(t, err.Error(), "task_id="+strconv.FormatInt(task.ID, 10))
		assert.NotContains(t, err.Error(), token.Key)
		assert.Equal(t, token.RemainQuota-12, ledgerKey(t, token.Id).RemainQuota)
	}
	require.NoError(t, DB.Model(&token).Update("parent_id", p.ParentID).Error)
	for range 2 {
		require.NoError(t, recoverParentCharges(t.Context()))
		assert.Equal(t, token.RemainQuota, ledgerKey(t, token.Id).RemainQuota)
	}
	require.NoError(t, DB.First(&charge, charge.ID).Error)
	assert.Equal(t, "refunded", charge.Status)
	assert.Zero(t, charge.NetQuota)
	assertLedgerBalances(t, p, 0, 500000, 0)
}

func TestTaskSettlementConcurrentTerminalWriters(t *testing.T) {
	setupParentLedger(t)
	u := User{Id: 48, Username: "task", AffCode: "task", Quota: 88}
	k := Token{Id: 48, UserId: u.Id, Key: common.GetUUID(), RemainQuota: 88, UsedQuota: 12}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&k).Error)
	task := Task{TaskID: "local", UserId: u.Id, TokenId: k.Id, Status: TaskStatusInProgress, Quota: 12,
		PrivateData: TaskPrivateData{TokenId: k.Id, BillingSource: "wallet"}}
	require.NoError(t, DB.Create(&task).Error)
	type outcome struct {
		won bool
		err error
	}
	start, finished := make(chan struct{}), make(chan outcome, 2)
	for range 2 {
		go func(next Task) {
			<-start
			next.Status = TaskStatusFailure
			won, err := next.CommitSettlement(TaskStatusInProgress, 0, true)
			finished <- outcome{won, err}
		}(task)
	}
	close(start)
	first, second := <-finished, <-finished
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	assert.NotEqual(t, first.won, second.won)
	var saved Task
	require.NoError(t, DB.First(&saved, task.ID).Error)
	assert.EqualValues(t, TaskStatusFailure, saved.Status)
	require.NotNil(t, saved.PrivateData.Settlement)
	assert.Equal(t, 12, saved.PrivateData.Settlement.OriginalQuota)
	assert.True(t, saved.PrivateData.Settlement.TokenAdjusted)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 100, u.Quota)
	assert.Equal(t, 100, ledgerKey(t, k.Id).RemainQuota)
	assert.Zero(t, ledgerKey(t, k.Id).UsedQuota)
}

func TestTaskSettlementCachePreservesPendingBatch(t *testing.T) {
	setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	u := User{Id: 49, Username: "cached", Quota: 88}
	k := Token{Id: 49, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, RemainQuota: 88, UsedQuota: 12}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&k).Error)
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeUserQuota, u.Id, "", -7))
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, k.Id, k.Key, -7))
	task := Task{TaskID: "cached", UserId: u.Id, TokenId: k.Id, Status: TaskStatusInProgress, Quota: 12}
	require.NoError(t, DB.Create(&task).Error)
	task.Status = TaskStatusFailure
	stale := task
	won, err := task.CommitSettlement(TaskStatusInProgress, 0, true)
	require.NoError(t, err)
	require.True(t, won)
	won, err = stale.CommitSettlement(TaskStatusInProgress, 0, true)
	require.NoError(t, err)
	require.False(t, won)
	wallet, err := cacheGetUserBase(u.Id)
	require.NoError(t, err)
	token, err := cacheGetTokenByKey(k.Key)
	require.NoError(t, err)
	assert.Equal(t, 93, wallet.Quota)
	assert.Equal(t, 93, token.RemainQuota)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 100, u.Quota)
	assert.Equal(t, 100, ledgerKey(t, k.Id).RemainQuota)
}
