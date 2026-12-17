package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func violationFeeFixture(t *testing.T, managed bool) (*gin.Context, *relaycommon.RelayInfo, *types.NewAPIError) {
	t.Helper()
	if managed {
		seedManagedBilling(t, 10000)
	} else {
		truncate(t)
		seedUser(t, 1, 10000)
		seedToken(t, 1, 1, "fee-key", 10000)
	}
	seedChannel(t, 1)
	settings := model_setting.GetGrokSettings()
	old, unit := *settings, common.QuotaPerUnit
	t.Cleanup(func() { *settings, common.QuotaPerUnit = old, unit })
	common.QuotaPerUnit = 500000
	settings.ViolationDeductionEnabled = true
	settings.ViolationDeductionAmount = 0.001
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set(common.RequestIdKey, "original-request")
	info := &relaycommon.RelayInfo{
		UserId: 1, TokenId: 1, TokenKey: "fee-key", ManagedToken: managed, RequestId: "original-request",
		OriginModelName: "fee-test", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}, StartTime: time.Now(),
		PriceData: types.PriceData{GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}},
	}
	if managed {
		info.TokenKey = "session-secret"
		require.Nil(t, PreConsumeBilling(ctx, 2000, info))
		info.Billing.Refund(ctx)
		require.Eventually(t, func() bool {
			var token model.Token
			return model.DB.First(&token, info.TokenId).Error == nil && token.RemainQuota == 10000
		}, time.Second, time.Millisecond)
	}
	apiErr := types.WithOpenAIError(types.OpenAIError{Code: string(types.ErrorCodeViolationFeeGrokCSAM)}, http.StatusBadRequest)
	return ctx, info, apiErr
}

func TestManagedViolationFeeOverflowIsAuditedWithoutDebit(t *testing.T) {
	ctx, info, rejection := violationFeeFixture(t, true)
	model_setting.GetGrokSettings().ViolationDeductionAmount = 36893488147419.11
	assert.False(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, 10000, getUserQuota(t, 1))
	assert.Equal(t, 10000, getTokenRemainQuota(t, 1))
	assert.Zero(t, getTokenUsedQuota(t, 1))
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type IN ?", []int{model.LogTypeConsume, model.LogTypeError}).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, model.LogTypeError, logs[0].Type)
	assert.Zero(t, logs[0].Quota)
	assert.Equal(t, info.RequestId, logs[0].RequestId)
	var other struct {
		ViolationFee bool `json:"violation_fee"`
		AdminInfo    struct {
			Clamp common.QuotaClamp `json:"quota_saturation"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
	assert.True(t, other.ViolationFee)
	assert.Equal(t, common.QuotaClampOverflow, other.AdminInfo.Clamp.Kind)
	assert.Equal(t, common.MaxQuota, other.AdminInfo.Clamp.Clamped)
}

func TestManagedViolationFeeAtomicRollback(t *testing.T) {
	ctx, info, rejection := violationFeeFixture(t, true)
	require.NoError(t, model.DB.Exec(`CREATE TRIGGER interrupt_fee BEFORE UPDATE OF remain_quota ON tokens
		BEGIN SELECT RAISE(ABORT, 'fee settlement failed'); END`).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS interrupt_fee").Error) })
	assert.False(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, 10000, getUserQuota(t, 1))
	assert.Equal(t, 10000, getTokenRemainQuota(t, 1))
	assert.Zero(t, getTokenUsedQuota(t, 1))
	var n int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, model.DB.Exec("DROP TRIGGER interrupt_fee").Error)
	require.True(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, 9500, getUserQuota(t, 1))
	assert.Equal(t, 9500, getTokenRemainQuota(t, 1))
}

func TestManagedViolationFeeOwnsItsLog(t *testing.T) {
	ctx, info, rejection := violationFeeFixture(t, true)
	require.True(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error)
	assert.NotEmpty(t, log.RequestId)
	assert.NotEqual(t, info.RequestId, log.RequestId)
	assert.Equal(t, 500, log.Quota)
	assert.Equal(t, info.RequestId, ctx.GetString(common.RequestIdKey))
	var other struct {
		AdminInfo struct {
			RequestID string `json:"http_request_id"`
			OrderID   string `json:"original_order_id"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, info.RequestId, other.AdminInfo.RequestID)
	assert.Equal(t, info.ManagedOrderID(), other.AdminInfo.OrderID)
	rows, err := model.GetParentUsageByToken(1, 0, 0, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, log.RequestId, rows[0].OrderID)
	assert.NotNil(t, rows[0].UseTime)

	assert.False(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, 9500, getUserQuota(t, 1))
	assert.Equal(t, 9500, getTokenRemainQuota(t, 1))
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestParentOrdinaryViolationFeeKeepsHTTPReference(t *testing.T) {
	ctx, info, rejection := violationFeeFixture(t, false)
	require.True(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error)
	assert.Equal(t, info.RequestId, log.RequestId)
	assert.Equal(t, 500, log.Quota)
	assert.Equal(t, 9500, getUserQuota(t, 1))
	assert.Equal(t, 9500, getTokenRemainQuota(t, 1))
}

func TestManagedViolationFeeDoesNotDependOnRefundTiming(t *testing.T) {
	ctx, info, rejection := violationFeeFixture(t, true)
	info.Billing = nil
	info.RequestId = "fee-before-refund"
	ctx.Set(common.RequestIdKey, info.RequestId)
	require.Nil(t, PreConsumeBilling(ctx, 10000, info))
	require.Zero(t, getTokenRemainQuota(t, 1))
	// 模拟原请求退款仍在队列中，违规费先入账的顺序。
	require.True(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, -500, getUserQuota(t, 1))
	assert.Equal(t, -500, getTokenRemainQuota(t, 1))
	info.Billing.Refund(ctx)
	require.Eventually(t, func() bool {
		var token model.Token
		return model.DB.First(&token, info.TokenId).Error == nil && token.RemainQuota == 9500
	}, time.Second, time.Millisecond)
	assert.False(t, ChargeViolationFeeIfNeeded(ctx, info, rejection))
	assert.Equal(t, 9500, getUserQuota(t, 1))
	assert.Equal(t, 500, getTokenUsedQuota(t, 1))
	assert.EqualValues(t, 1, countLogs(t))
}
