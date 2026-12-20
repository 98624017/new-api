package service

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedManagedBilling(t *testing.T, initial int) {
	t.Helper()
	truncate(t)
	models := append(model.ParentAccessModels(), model.ParentLedgerModels()...)
	models = append(models, model.ParentTaskModels()...)
	require.NoError(t, model.DB.AutoMigrate(models...))
	t.Cleanup(func() {
		for _, row := range models {
			require.NoError(t, model.DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(row).Error)
		}
	})
	require.NoError(t, model.DB.Create(&model.ParentAccount{ID: 1, BillingUserID: 1, Email: "billing@example.test", Version: 1, MaxBatch: 100}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "managed-owner", Quota: initial, ParentID: 1, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 1, UserId: 1, ParentID: 1, Key: "session-secret", CredentialVersion: 1, ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: initial, ExpiredTime: -1}).Error)
}

func TestManagedFirstUseFailureKeepsCredentialsPrivate(t *testing.T) {
	seedManagedBilling(t, 100)
	info := &relaycommon.RelayInfo{ManagedToken: true, UserId: 1, TokenId: 1, TokenKey: "session-secret"}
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
	const callback = "test:first_use_failure"
	require.NoError(t, model.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "parent_receipts" {
			tx.AddError(errors.New("driver failed writing " + info.TokenKey))
		}
	}))
	failure := RecordManagedRelay(info)
	require.NoError(t, model.DB.Callback().Create().Remove(callback))
	require.NotNil(t, failure)
	assert.Equal(t, http.StatusServiceUnavailable, failure.StatusCode)
	assert.NotContains(t, failure.Error(), info.TokenKey)
	assert.NotContains(t, diagnostic.String(), info.TokenKey)
	assert.Contains(t, diagnostic.String(), "write receipt")
	require.Nil(t, RecordManagedRelay(info))
}

func TestManagedSynchronousClampUsesNativeSettlement(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/audio/speech"} {
		t.Run(path, func(t *testing.T) {
			const initial = 2300000000
			seedManagedBilling(t, initial)
			seedChannel(t, 1)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", path, nil)
			info := &relaycommon.RelayInfo{
				ManagedToken: true, TokenId: 1, TokenKey: "session-secret", UserId: 1, RequestId: "sync-oversized",
				OriginModelName: "test-model", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1},
				PriceData: types.PriceData{ModelRatio: 2.5, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
			}
			require.Nil(t, PreConsumeBilling(ctx, 100, info))
			usage := &dto.Usage{PromptTokens: 1000000000, TotalTokens: 1000000000}
			usage.PromptTokensDetails.TextTokens = usage.PromptTokens
			if path == "/v1/audio/speech" {
				PostAudioConsumeQuota(ctx, info, usage, "")
			} else {
				PostTextConsumeQuota(ctx, info, usage, nil)
			}
			assert.Equal(t, initial-common.MaxQuota, getUserQuota(t, 1))
			assert.Equal(t, initial-common.MaxQuota, getTokenRemainQuota(t, 1))
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, model.LogTypeConsume, logs[0].Type)
			assert.Equal(t, common.MaxQuota, logs[0].Quota)
			assert.Contains(t, logs[0].Other, `"quota_saturation"`)
			assert.Equal(t, info.RequestId, logs[0].RequestId)
		})
	}
}

func chatBillingFixture(t *testing.T, managed bool) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	if managed {
		seedManagedBilling(t, 10000)
	} else {
		truncate(t)
		seedUser(t, 1, 10000)
		seedToken(t, 1, 1, "session-secret", 10000)
	}
	seedChannel(t, 1)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	ctx.Set("token_quota", 10000)
	return ctx, &relaycommon.RelayInfo{
		UserId: 1, TokenId: 1, TokenKey: "session-secret", RequestId: "chat-session",
		OriginModelName: "test-chat", StartTime: time.Now(),
		ManagedToken: managed, UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, UpstreamModelName: "test-chat"},
		PriceData:   types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
	}
}

func TestManagedAndOrdinaryUsageLogsFollowFundingCommit(t *testing.T) {
	for _, tc := range []struct {
		name, failWrite string
		managed         bool
		charged         int
	}{
		{"ordinary wallet", "quota ON users", false, 100},
		{"managed wallet", "quota ON users", true, 100},
		{"ordinary token", "remain_quota ON tokens", false, 60},
		{"managed token", "remain_quota ON tokens", true, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := chatBillingFixture(t, tc.managed)
			require.Nil(t, PreConsumeBilling(ctx, 100, info))
			require.NoError(t, model.DB.Exec("CREATE TRIGGER reject_adjustment BEFORE UPDATE OF "+tc.failWrite+" BEGIN SELECT RAISE(ABORT, 'injected failure'); END").Error)
			t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER reject_adjustment").Error) })
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 60, TotalTokens: 60}, nil)
			assert.Equal(t, 10000-tc.charged, getUserQuota(t, 1))
			assert.Equal(t, 9900, getTokenRemainQuota(t, 1))
			var log model.Log
			require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error)
			assert.Equal(t, tc.charged, log.Quota)
			used, err := model.GetUserUsedQuota(1)
			require.NoError(t, err)
			assert.Equal(t, tc.charged, used)
		})
	}
}

func TestManagedChatUsesNativeTieredSettlement(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
	}{{"ordinary", false}, {"managed", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := chatBillingFixture(t, tc.managed)
			info.OriginModelName = "tiered-chat"
			info.TieredBillingSnapshot = makeRelayInfo(flatExpr, 1, 100, 20).TieredBillingSnapshot
			require.Nil(t, PreConsumeBilling(ctx, info.TieredBillingSnapshot.EstimatedQuotaAfterGroup, info))
			assert.Equal(t, 200, info.FinalPreConsumedQuota)
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 80, CompletionTokens: 8, TotalTokens: 88}, nil)
			assert.Equal(t, 9880, getUserQuota(t, 1))
			assert.Equal(t, 9880, getTokenRemainQuota(t, 1))
			var log model.Log
			require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error)
			assert.Equal(t, 120, log.Quota)
			assert.Contains(t, log.Other, `"billing_mode":"tiered_expr"`)
		})
	}
}

func TestManagedDebtDoesNotAuthorizeSiblingBeyondSharedWallet(t *testing.T) {
	seedManagedBilling(t, 90)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 1).Update("remain_quota", -10).Error)
	require.NoError(t, model.DB.Create(&model.Token{Id: 2, UserId: 1, ParentID: 1, Key: "sibling", CredentialVersion: 1, ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: 100, ExpiredTime: -1}).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UserId: 1, TokenId: 2, ManagedToken: true, TokenKey: "sibling", UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}}
	failure := PreConsumeBilling(ctx, 95, info)
	require.NotNil(t, failure)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, failure.GetErrorCode())
	assert.Equal(t, 90, getUserQuota(t, 1))
	assert.Equal(t, -10, getTokenRemainQuota(t, 1))
	assert.Equal(t, 100, getTokenRemainQuota(t, 2))
}

func TestManagedReservationChecksWalletAfterReclaim(t *testing.T) {
	ctx, info := chatBillingFixture(t, true)
	// 读完钱包后，另一把 Key 的回收先提交，余额已不足以预扣。
	const callback = "test:reclaim_after_wallet_read"
	reclaimed := false
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if !reclaimed && tx.Statement.Table == "users" {
			reclaimed = true
			tx.AddError(model.DB.Model(&model.User{}).Where("id = ?", info.UserId).Update("quota", 90).Error)
		}
	}))
	failure := PreConsumeBilling(ctx, 95, info)
	require.NoError(t, model.DB.Callback().Query().Remove(callback))
	require.True(t, reclaimed)
	require.NotNil(t, failure)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, failure.GetErrorCode())
	assert.Nil(t, info.Billing)
	assert.Equal(t, 90, getUserQuota(t, 1))
	assert.Equal(t, 10000, getTokenRemainQuota(t, 1))
	assert.Zero(t, getTokenUsedQuota(t, 1))
}

func TestManagedBatchSettlementAvailableForNextReservation(t *testing.T) {
	ctx, info := chatBillingFixture(t, true)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })

	next := &relaycommon.RelayInfo{
		UserId: info.UserId, TokenId: info.TokenId, TokenKey: info.TokenKey, ManagedToken: true,
		UserSetting: info.UserSetting, RequestId: "next-request",
	}
	require.Nil(t, PreConsumeBilling(ctx, 9000, info))
	require.NoError(t, SettleBilling(ctx, info, 1000))
	require.Equal(t, 9000, getTokenRemainQuota(t, 1))
	require.Nil(t, PreConsumeBilling(ctx, 8000, next))
	require.Equal(t, 1000, getUserQuota(t, 1))
	require.Equal(t, 1000, getTokenRemainQuota(t, 1))
	require.NoError(t, SettleBilling(ctx, next, 9500))
	assert.Equal(t, -500, getUserQuota(t, 1))
	assert.Equal(t, -500, getTokenRemainQuota(t, 1))
	assert.Equal(t, 10500, getTokenUsedQuota(t, 1))
}

func TestManagedPostConsumeQuotaCommitsTogether(t *testing.T) {
	_, info := chatBillingFixture(t, true)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })

	require.NoError(t, PostConsumeQuota(info, 120, 0, false))
	require.NoError(t, PostConsumeQuota(info, -20, 120, false))
	assert.Equal(t, 9900, getTokenRemainQuota(t, 1))
	assert.Equal(t, 100, getTokenUsedQuota(t, 1))
	info.TokenId++
	require.Error(t, PostConsumeQuota(info, 10, 0, false))
	assert.Equal(t, 9900, getUserQuota(t, 1))
}

func TestManagedBatchRefundRollsBackAndRetries(t *testing.T) {
	ctx, info := chatBillingFixture(t, true)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	require.Nil(t, PreConsumeBilling(ctx, 100, info))
	require.Equal(t, 9900, getUserQuota(t, 1))
	require.Equal(t, 9900, getTokenRemainQuota(t, 1))
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER reject_refund BEFORE UPDATE OF remain_quota ON tokens
		BEGIN SELECT RAISE(ABORT, 'refund failed'); END`).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS reject_refund").Error) })
	info.Billing.Refund(ctx)
	require.True(t, info.Billing.NeedsRefund())
	assert.Equal(t, 9900, getUserQuota(t, 1))
	assert.Equal(t, 9900, getTokenRemainQuota(t, 1))
	require.NoError(t, model.DB.Exec("DROP TRIGGER reject_refund").Error)
	info.Billing.Refund(ctx)
	info.Billing.Refund(ctx)
	assert.False(t, info.Billing.NeedsRefund())
	assert.Equal(t, 10000, getUserQuota(t, 1))
	assert.Equal(t, 10000, getTokenRemainQuota(t, 1))
	assert.Zero(t, getTokenUsedQuota(t, 1))
}

func TestManagedTaskUsageKeepsOriginalHTTPReference(t *testing.T) {
	seedManagedBilling(t, 1000)
	seedChannel(t, 1)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	ctx.Set(common.RequestIdKey, "http-request")
	info := &relaycommon.RelayInfo{
		UserId: 1, TokenId: 1, TokenKey: "session-secret", RequestId: "http-request", OriginModelName: "test-video",
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task_public"},
		ManagedToken: true, ForcePreConsume: true, PriceData: types.PriceData{Quota: 100},
	}
	require.Nil(t, PreConsumeBilling(ctx, info.PriceData.Quota, info))
	require.NoError(t, SettleBilling(ctx, info, info.PriceData.Quota))
	LogTaskConsumption(ctx, info)
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("token_id = ? AND type = ?", info.TokenId, model.LogTypeConsume).First(&log).Error)
	assert.Equal(t, info.PublicTaskID, log.RequestId)
	assert.Contains(t, log.Other, `"http_request_id":"http-request"`)
	assert.Equal(t, "http-request", ctx.GetString(common.RequestIdKey))
	rows, err := model.GetParentUsageByToken(info.TokenId, 0, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, info.PublicTaskID, rows[0].OrderID)
	assert.EqualValues(t, 100, rows[0].Quota)
}

func TestManagedBillingSessionUsesNativeTrustAndSettlement(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		initial, quote, hold, actual int
	}{
		{"trusted", common.GetTrustQuota() + 100, 100, 0, 70},
		{"partial refund", 1000, 900, 900, 720},
		{"balance becomes negative", 100, 90, 90, 110},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedManagedBilling(t, tc.initial)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/images/generations", nil)
			ctx.Set("token_quota", tc.initial)
			info := &relaycommon.RelayInfo{ManagedToken: true, TokenId: 1, TokenKey: "session-secret", UserId: 1,
				OriginModelName: "test-model", RequestId: "sync-managed", UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}}
			require.Nil(t, PreConsumeBilling(ctx, tc.quote, info))
			assert.Equal(t, tc.hold, info.FinalPreConsumedQuota)
			assert.Equal(t, tc.initial-tc.hold, getUserQuota(t, 1))
			assert.Equal(t, tc.initial-tc.hold, getTokenRemainQuota(t, 1))
			require.NoError(t, SettleBilling(ctx, info, tc.actual))
			require.NoError(t, SettleBilling(ctx, info, tc.actual))
			info.Billing.Refund(ctx)
			assert.Equal(t, tc.initial-tc.actual, getUserQuota(t, 1))
			assert.Equal(t, tc.initial-tc.actual, getTokenRemainQuota(t, 1))
			assert.Equal(t, tc.actual, getTokenUsedQuota(t, 1))
		})
	}
}
