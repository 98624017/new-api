package model

import (
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// 默认完全内存运行。可选后端只连接显式提供的临时本机端口，不解析应用 SQL_DSN。
func openParentLedgerFixture(t *testing.T) *gorm.DB {
	t.Helper()
	engine := os.Getenv("PARENT_TEST_ENGINE")
	if engine == "" {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		return db
	}
	port, err := strconv.ParseUint(os.Getenv("PARENT_TEST_PORT"), 10, 16)
	require.NoError(t, err)
	require.Greater(t, port, uint64(1024))
	password := os.Getenv("PARENT_TEST_PASSWORD")
	require.Regexp(t, "^[a-f0-9]{48}$", password)
	var format, systemDB string
	switch engine {
	case "postgres":
		format = "postgres://postgres:%s@127.0.0.1:%d/%s?sslmode=disable"
		systemDB = "postgres"
	case "mysql":
		format = "root:%s@tcp(127.0.0.1:%d)/%s?parseTime=true"
		systemDB = "mysql"
	default:
		require.FailNow(t, "invalid temporary engine")
	}
	const env = "PARENT_TEST_EPHEMERAL_URL"
	t.Setenv(env, fmt.Sprintf(format, password, port, systemDB))
	admin, kind, err := chooseDB(env, false)
	require.NoError(t, err)
	adminSQL, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, adminSQL.Close()) })
	name := "ledger_" + common.GetUUID()
	require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })
	t.Setenv(env, fmt.Sprintf(format, password, port, name))
	db, _, err := chooseDB(env, false)
	require.NoError(t, err)
	previous, logKind := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(kind, kind)
	initCol()
	t.Cleanup(func() { common.SetDatabaseTypes(previous, logKind); initCol() })
	return db
}

type legacyLedgerUser struct {
	Id          int
	Username    string  `gorm:"unique;index"`
	Password    string  `gorm:"not null"`
	AccessToken *string `gorm:"type:char(32);column:access_token;uniqueIndex"`
	AffCode     string  `gorm:"type:varchar(32);column:aff_code;uniqueIndex"`
	Quota       int     `gorm:"type:int;default:0"`
	UsedQuota   int     `gorm:"type:int;default:0"`
}

func (legacyLedgerUser) TableName() string { return "users" }

type legacyLedgerToken struct {
	Id          int
	UserId      int
	Key         string `gorm:"type:varchar(128);uniqueIndex"`
	RemainQuota int    `gorm:"type:int;default:0"`
	UsedQuota   int    `gorm:"type:int;default:0"`
}

func (legacyLedgerToken) TableName() string { return "tokens" }

type legacyLedgerCode struct {
	Id    int
	Key   string `gorm:"type:char(32);uniqueIndex"`
	Quota int    `gorm:"type:int;default:100"`
}

func (legacyLedgerCode) TableName() string { return "redemptions" }

func TestParentUpgradePreservesLegacyQuota(t *testing.T) {
	db := openParentLedgerFixture(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&legacyLedgerUser{}, &legacyLedgerToken{}, &legacyLedgerCode{}))
	require.NoError(t, db.Create(&legacyLedgerUser{Id: 1, Username: "prior", Password: "synthetic", Quota: 500000, UsedQuota: 2147483647}).Error)
	require.NoError(t, db.Create(&legacyLedgerToken{Id: 1, UserId: 1, Key: "legacy-test-key", RemainQuota: 33333, UsedQuota: 11111}).Error)
	codeKey := common.GetUUID()
	require.NoError(t, db.Create(&legacyLedgerCode{Id: 1, Key: codeKey, Quota: 500000}).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Redemption{}))
	}
	var u User
	var k Token
	var r Redemption
	require.NoError(t, db.First(&u, 1).Error)
	require.NoError(t, db.First(&k, 1).Error)
	require.NoError(t, db.First(&r, 1).Error)
	require.Zero(t, u.ParentID)
	require.Zero(t, k.ParentID)
	require.Zero(t, r.ParentID)
	require.Equal(t, 500000, u.Quota)
	require.Equal(t, 2147483647, u.UsedQuota)
	require.Equal(t, "legacy-test-key", k.Key)
	require.Equal(t, 33333, k.RemainQuota)
	require.Equal(t, 11111, k.UsedQuota)
	require.Equal(t, codeKey, r.Key)
	require.Equal(t, 500000, r.Quota)
	const large = 2300000000
	require.NoError(t, db.Model(&u).Updates(map[string]any{"quota": large, "used_quota": large}).Error)
	require.NoError(t, db.Model(&k).Updates(map[string]any{"remain_quota": large, "used_quota": large}).Error)
	require.NoError(t, db.Model(&r).Update("quota", large).Error)
	require.NoError(t, db.First(&u, 1).Error)
	require.NoError(t, db.First(&k, 1).Error)
	require.NoError(t, db.First(&r, 1).Error)
	require.Equal(t, []int{large, large, large, large, large}, []int{u.Quota, u.UsedQuota, k.RemainQuota, k.UsedQuota, r.Quota})
}
