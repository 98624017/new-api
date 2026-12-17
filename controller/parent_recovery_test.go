package controller

import (
	"bytes"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentRecoveryFailureDiagnostics(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.ParentGrant{},
		&model.ParentOrder{}, &model.ParentDelivery{}, &model.Redemption{}, &model.ParentBalance{}))
	require.NoError(t, db.Create(&model.ParentGrant{TaskID: "img_test", Status: "accepted", ExpiresAt: 1}).Error)
	require.NoError(t, db.Create(&model.ParentDelivery{ItemID: 1, ExpiresAt: 1, Ciphertext: []byte("private-copy")}).Error)
	require.NoError(t, db.Exec("CREATE TRIGGER grant_fault BEFORE UPDATE ON parent_grants BEGIN SELECT RAISE(ABORT, 'private-key'); END").Error)
	require.NoError(t, db.Exec("CREATE TRIGGER delivery_fault BEFORE DELETE ON parent_deliveries BEGIN SELECT RAISE(ABORT, 'private-copy'); END").Error)

	var diagnostic bytes.Buffer
	common.LogWriterMu.Lock()
	previous := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &diagnostic
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previous
		common.LogWriterMu.Unlock()
	})
	handler := parentRecoveryHandler{}
	run := func() *model.SystemTask {
		t.Helper()
		task, err := model.CreateSystemTask(handler.Type(), nil, nil)
		require.NoError(t, err)
		claimed, ok, err := model.ClaimSystemTask(task.ID, task.Type, "recovery-test", common.GetTimestamp()+60)
		require.NoError(t, err)
		require.True(t, ok)
		handler.Run(t.Context(), claimed, "recovery-test")
		saved, err := model.GetSystemTaskByTaskID(task.TaskID)
		require.NoError(t, err)
		require.NotNil(t, saved)
		return saved
	}
	both := run()
	assert.Equal(t, model.SystemTaskStatusFailed, both.Status)
	assert.Contains(t, both.Error, "派发授权")
	assert.Contains(t, both.Error, "交付副本")
	assert.Contains(t, both.Error, "存储")
	assert.Contains(t, diagnostic.String(), both.TaskID)
	for _, secret := range []string{"private-key", "private-copy", "UPDATE ", "DELETE "} {
		assert.NotContains(t, both.Error+both.Result+diagnostic.String(), secret)
	}
	// 扫描列表晚于清理步骤，读取故障也要保留前面的诊断。
	require.NoError(t, db.Migrator().DropTable(&model.ParentBalance{}))
	scan := run()
	assert.Contains(t, scan.Error, "派发授权")
	assert.Contains(t, scan.Error, "交付副本")
	assert.Contains(t, scan.Error, "读取待对账母账号")
	assert.NotContains(t, scan.Error, "no such table")
	require.NoError(t, db.AutoMigrate(&model.ParentBalance{}))
	require.NoError(t, db.Exec("DROP TRIGGER grant_fault").Error)
	one := run()
	assert.Equal(t, model.SystemTaskStatusFailed, one.Status)
	assert.NotContains(t, one.Error, "派发授权")
	assert.Contains(t, one.Error, "交付副本")
	require.NoError(t, db.Exec("DROP TRIGGER delivery_fault").Error)
	last := run()
	assert.Equal(t, model.SystemTaskStatusSucceeded, last.Status)
	assert.Empty(t, last.Error)
	var grant model.ParentGrant
	require.NoError(t, db.First(&grant).Error)
	assert.Equal(t, "cancelled", grant.Status)
	var remaining int64
	require.NoError(t, db.Model(&model.ParentDelivery{}).Count(&remaining).Error)
	assert.Zero(t, remaining)
}
