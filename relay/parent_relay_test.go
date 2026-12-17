package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func managedRelayDB(t *testing.T) *gorm.DB {
	t.Helper()
	old, oldLog := model.DB, model.LOG_DB
	originalRedis := common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	model.DB = db
	model.LOG_DB = db
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = old, oldLog
		common.RedisEnabled = originalRedis
		require.NoError(t, conn.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.ParentAccount{}, &model.UserSubscription{}, &model.Task{}, &model.Channel{}, &model.Log{}, &model.Redemption{}))
	require.NoError(t, db.Create(&model.ParentAccount{ID: 1, BillingUserID: 1}).Error)
	require.NoError(t, db.Create(&model.User{Id: 1, ParentID: 1, Username: "managed", Quota: 1000}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 1, ParentID: 1, UserId: 1, CredentialVersion: 1, ManagedStatus: "active", Status: common.TokenStatusEnabled, Key: "testkey", RemainQuota: 1000, ExpiredTime: -1}).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "ordinary-comparison", AffCode: "test", Quota: 1000, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: 2, Key: "ordinary-comparison", RemainQuota: 1000, Status: common.TokenStatusEnabled, ExpiredTime: -1}).Error)
	service.InitHttpClient()
	return db
}
