package controller_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentNativeRedeemRejectsSpendAboveUnflushedBalance(t *testing.T) {
	port := os.Getenv("PARENT_TEST_REDIS_PORT")
	if port == "" {
		t.Skip("requires disposable loopback Redis")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	require.NoError(t, err)
	require.Greater(t, n, uint64(1024))
	password := os.Getenv("PARENT_TEST_PASSWORD")
	require.Regexp(t, "^[a-f0-9]{48}$", password)
	truncateTables(t)
	t.Cleanup(func() { truncateTables(t) })
	const id = 8251
	key := common.GetUUID()
	seedRedeemUser(t, id, 10)
	seedRedeemToken(t, id, id, key, 10, 0)
	code := common.GetUUID()
	seedRedemptionCode(t, id, code, 5)
	oldRDB, oldRedis, oldBatch := common.RDB, common.RedisEnabled, common.BatchUpdateEnabled
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:" + port, Password: password})
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, common.BatchUpdateEnabled = oldRDB, oldRedis, oldBatch
		require.NoError(t, client.Close())
	})
	require.NoError(t, client.Ping(context.Background()).Err())
	common.RDB, common.RedisEnabled, common.BatchUpdateEnabled = client, true, true
	// 原扣款 8 已从缓存扣除，后台批次尚未把数据库的 10 更新为 2。
	require.NoError(t, common.RedisHSetObj(fmt.Sprintf("user:%d", id), &model.UserBase{Id: id, Status: common.UserStatusEnabled, Quota: 2}, time.Minute))
	require.NoError(t, common.RedisHSetObj("token:"+common.GenerateHMAC(key), &model.Token{Id: id, UserId: id, Status: common.TokenStatusEnabled, RemainQuota: 2, ExpiredTime: -1}, time.Minute))
	router := makeTokenRedeemRouter()
	response := performTokenRedeemRequest(t, router, "Bearer sk-"+key, code)
	require.Equal(t, 200, response.Code)
	require.Equal(t, 15, getUserQuotaForTest(t, id))
	require.Equal(t, 15, getTokenRemainQuotaForTest(t, id))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UserId: id, TokenId: id, TokenKey: key, UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}}
	session, apiErr := service.NewBillingSession(ctx, info, 8)
	require.Nil(t, session)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeInsufficientUserQuota, apiErr.GetErrorCode())
	assert.Equal(t, 15, getUserQuotaForTest(t, id))
	assert.Equal(t, 15, getTokenRemainQuotaForTest(t, id))
	// 缓存仍为可用，兑换入口必须先查当前主库的用户与令牌状态。
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", id).Update("status", common.UserStatusDisabled).Error)
	response = performTokenRedeemRequest(t, router, "Bearer sk-"+key, code)
	assert.Equal(t, 403, response.Code)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", id).Update("status", common.TokenStatusDisabled).Error)
	response = performTokenRedeemRequest(t, router, "Bearer sk-"+key, code)
	assert.Equal(t, 401, response.Code)
}
