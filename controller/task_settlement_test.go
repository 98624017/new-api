package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskSettlementSubmissionInsertFailure(t *testing.T) {
	prev := common.LogConsumeEnabled
	t.Cleanup(func() { common.LogConsumeEnabled = prev })
	for _, tc := range []struct {
		name, upstream string
		logConsume     bool
	}{
		{"accepted", "upstream-123", true},
		{"untrusted identifier", "https://example.test/result?secret=private", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.LogConsumeEnabled = tc.logConsume
			db := setupTokenControllerTestDB(t)
			// 不建 tasks 表，模拟上游已返回受理号后本地插入失败。
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Log{}))
			user := model.User{Username: "submitted-customer", Quota: 100}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "submission-key", RemainQuota: 100}
			require.NoError(t, db.Create(&token).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			info := &relaycommon.RelayInfo{
				UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true, RequestId: "submit",
				OriginModelName: "video", UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: model.GenerateTaskID()},
				ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: 8},
			}
			require.Nil(t, service.PreConsumeBilling(c, 40, info))
			recordSubmittedTask(c, info, &relay.TaskSubmitResult{Quota: 40, UpstreamTaskID: tc.upstream})
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, 60, user.Quota)
			assert.Equal(t, 60, token.RemainQuota)
			assert.Equal(t, 40, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
			var audit model.Log
			require.NoError(t, db.Where("type = ? AND request_id = ?", model.LogTypeSystem, info.PublicTaskID).First(&audit).Error)
			assert.Equal(t, 8, audit.ChannelId)
			assert.Equal(t, token.Id, audit.TokenId)
			assert.Zero(t, audit.Quota)
			assert.Contains(t, audit.Other, "upstream_sha256")
			assert.Contains(t, audit.Other, `"charged_quota":40`)
			if tc.logConsume {
				assert.Contains(t, audit.Other, tc.upstream)
			} else {
				assert.NotContains(t, audit.Other, "private")
			}
			logs, err := model.GetLogByTokenId(token.Id, 0, 0, 0, 10)
			require.NoError(t, err)
			charged := 0
			for _, row := range logs {
				assert.NotContains(t, row.Other, tc.upstream)
				assert.NotContains(t, row.Other, "admin_info")
				assert.NotEqual(t, model.LogTypeRefund, row.Type)
				charged += row.Quota
			}
			if tc.logConsume {
				assert.Equal(t, 40, charged)
			} else {
				assert.Zero(t, charged)
			}
		})
	}
}
