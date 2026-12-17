package relay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskSettlementVideoPollRetriesTemporaryErrors(t *testing.T) {
	previous, limit := service.GetTaskAdaptorFunc, constant.TaskQueryLimit
	restore, cache := common.TaskRefundRestoreTokenQuota, common.MemoryCacheEnabled
	t.Cleanup(func() {
		service.GetTaskAdaptorFunc, constant.TaskQueryLimit = previous, limit
		common.TaskRefundRestoreTokenQuota, common.MemoryCacheEnabled = restore, cache
	})
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return GetTaskAdaptor(platform)
	}
	constant.TaskQueryLimit = 10
	common.TaskRefundRestoreTokenQuota, common.MemoryCacheEnabled = true, false
	for _, tc := range []struct {
		name          string
		channel, code int
		first, final  string
		status        model.TaskStatus
		balance       int
	}{
		{"rate limited", constant.ChannelTypeOpenAI, 429, `{"error":{"code":"429","message":"rate limited"}}`, `{"status":"completed"}`, model.TaskStatusSuccess, 900},
		{"unavailable", constant.ChannelTypeSora, 503, `{"error":{"message":"unavailable"}}`, `{"status":"failed","error":{"message":"render failed"}}`, model.TaskStatusFailure, 1000},
		{"gateway timeout", constant.ChannelTypeSora, 504, `{"message":"gateway timeout"}`, `{"status":"completed"}`, model.TaskStatusSuccess, 900},
		{"request timeout", constant.ChannelTypeOpenAI, 408, `{"error":{"message":"timeout"}}`, `{"status":"completed"}`, model.TaskStatusSuccess, 900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := managedRelayDB(t)
			var queries atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/v1/videos/video_123", r.URL.Path)
				if queries.Add(1) == 1 {
					w.WriteHeader(tc.code)
					_, _ = io.WriteString(w, tc.first)
					return
				}
				_, _ = io.WriteString(w, tc.final)
			}))
			defer provider.Close()
			require.NoError(t, db.Create(&model.Channel{Id: 1, Type: tc.channel, Key: "mock", BaseURL: &provider.URL}).Error)
			task := model.Task{
				UserId: 1, TokenId: 1, ChannelId: 1, Quota: 100, TaskID: "task_video", SubmitTime: common.GetTimestamp(),
				Platform: constant.TaskPlatform(strconv.Itoa(tc.channel)), Status: model.TaskStatusInProgress,
				PrivateData: model.TaskPrivateData{ManagedToken: true, TokenId: 1, UpstreamTaskID: "video_123"},
			}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, model.TaskQuotaAccount{UserID: 1, TokenID: 1}.Adjust(100))
			service.RunTaskPollingOnce(t.Context(), nil)
			var pending model.Task
			require.NoError(t, db.First(&pending, task.ID).Error)
			require.EqualValues(t, model.TaskStatusInProgress, pending.Status)
			assert.Nil(t, pending.PrivateData.Settlement)
			var user model.User
			var token model.Token
			require.NoError(t, db.First(&user, 1).Error)
			require.NoError(t, db.First(&token, 1).Error)
			assert.Equal(t, 900, user.Quota)
			assert.Equal(t, 900, token.RemainQuota)

			service.RunTaskPollingOnce(t.Context(), nil)
			service.RunTaskPollingOnce(t.Context(), nil)
			require.NoError(t, db.First(&pending, task.ID).Error)
			require.NoError(t, db.First(&user, 1).Error)
			require.NoError(t, db.First(&token, 1).Error)
			assert.EqualValues(t, 2, queries.Load())
			assert.Equal(t, tc.status, pending.Status)
			require.NotNil(t, pending.PrivateData.Settlement)
			assert.Equal(t, 100, pending.PrivateData.Settlement.OriginalQuota)
			assert.Equal(t, 1000-tc.balance, pending.PrivateData.Settlement.FinalQuota)
			assert.Equal(t, tc.status == model.TaskStatusFailure, pending.PrivateData.Settlement.TokenAdjusted)
			assert.Equal(t, tc.balance, user.Quota)
			assert.Equal(t, tc.balance, token.RemainQuota)
		})
	}
}

func TestManagedVideoRealtimeFirstTerminalResult(t *testing.T) {
	for _, tc := range []struct {
		name, response, status string
		httpStatus, final      int
	}{
		{"success", `{"name":"operations/demo","done":true,"response":{}}`, model.TaskStatusSuccess, 200, 100},
		{"failure", `{"name":"operations/demo","done":true,"error":{"message":"provider refused"}}`, model.TaskStatusFailure, 200, 0},
		{"status query unavailable", `{"error":{"message":"query failed"}}`, model.TaskStatusInProgress, 502, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := managedRelayDB(t)
			var queries atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := queries.Add(1)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "original-channel-key", r.Header.Get("x-goog-api-key"))
				w.WriteHeader(tc.httpStatus)
				if query > 1 {
					_, _ = io.WriteString(w, `{"name":"operations/demo","done":false}`)
					return
				}
				_, _ = io.WriteString(w, tc.response)
			}))
			defer provider.Close()
			require.NoError(t, db.Create(&model.Channel{Id: 1, Type: constant.ChannelTypeGemini, Key: "replacement-key", BaseURL: &provider.URL}).Error)
			task := model.Task{
				UserId: 1, TokenId: 1, ChannelId: 1, Quota: 100, TaskID: "video-realtime",
				Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)), Status: model.TaskStatusInProgress,
				PrivateData: model.TaskPrivateData{Key: "original-channel-key", ManagedToken: true, TokenId: 1, UpstreamTaskID: taskcommon.EncodeLocalTaskID("operations/demo")},
			}
			require.NoError(t, db.Create(&task).Error)
			oldRestore := common.TaskRefundRestoreTokenQuota
			common.TaskRefundRestoreTokenQuota = true
			t.Cleanup(func() { common.TaskRefundRestoreTokenQuota = oldRestore })
			require.NoError(t, model.TaskQuotaAccount{UserID: 1, TokenID: 1, TokenKey: model.TokenQuotaKey(1, "testkey", true)}.Adjust(100))
			stale := task
			tryRealtimeFetch(context.Background(), &task, false)
			assert.EqualValues(t, 1, queries.Load())
			var saved model.Task
			require.NoError(t, db.First(&saved, task.ID).Error)
			assert.EqualValues(t, tc.status, saved.Status)
			if tc.status != model.TaskStatusInProgress {
				// A later response cannot roll back the first committed result.
				tryRealtimeFetch(context.Background(), &stale, true)
				assert.Equal(t, saved.Status, stale.Status)
				assert.Equal(t, saved.PrivateData.Settlement, stale.PrivateData.Settlement)
			}
			var user model.User
			var token model.Token
			require.NoError(t, db.First(&user, 1).Error)
			require.NoError(t, db.First(&token, 1).Error)
			assert.Equal(t, 1000-tc.final, user.Quota)
			assert.Equal(t, 1000-tc.final, token.RemainQuota)
			assert.Equal(t, tc.final, token.UsedQuota)
			if tc.status == model.TaskStatusFailure {
				require.NotNil(t, saved.PrivateData.Settlement)
				assert.Equal(t, 100, saved.PrivateData.Settlement.OriginalQuota)
				assert.Zero(t, saved.PrivateData.Settlement.FinalQuota)
				assert.True(t, saved.PrivateData.Settlement.TokenAdjusted)
			}
		})
	}
}
