package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReferenceVideoBillingUsesPublicPriceAndRefundsRecordedCharge(t *testing.T) {
	logging := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = logging })
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Task{}, &model.Log{}))
	const initialQuota = 1000000
	user := model.User{Username: "video_customer", Quota: initialQuota}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "video-billing-test", RemainQuota: initialQuota}
	require.NoError(t, db.Create(&token).Error)
	groupConfig := ratio_setting.GroupRatio2JSONString()
	prices := ratio_setting.ModelPrice2JSONString()
	withTieredBillingConfig(t, map[string]string{"custom-video": "video_seconds"}, map[string]string{})
	settings := system_setting.GetFetchSetting()
	protect := settings.EnableSSRFProtection
	t.Cleanup(func() {
		settings.EnableSSRFProtection = protect
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groupConfig))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
	})
	settings.EnableSSRFProtection = false
	service.InitHttpClient()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"custom-video":0.1}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.video_reference_ratio": `{"custom-video":0.25,"provider-model":3}`,
	}))

	// 独立编码的 2 秒、25 fps H.264 素材，含普通编辑列表和 50 个样本。
	clip, err := os.ReadFile("testdata/reference-2s.mp4")
	require.NoError(t, err)
	// 等长替换分块映射盒的类型，保留时间表、样本大小和媒体数据的原始位置。
	chunkMapType := []byte("stsc")
	require.Equal(t, 1, bytes.Count(clip, chunkMapType))
	clipWithoutChunkMap := bytes.Replace(clip, chunkMapType, []byte("free"), 1)
	var creates atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ref.mp4" {
			assert.NotEmpty(t, r.Header.Get("Range"))
			_, _ = w.Write(clip)
			return
		}
		if r.URL.Path == "/no-chunk-map.mp4" {
			_, _ = w.Write(clipWithoutChunkMap)
			return
		}
		creates.Add(1)
		var body map[string]any
		assert.NoError(t, common.DecodeJson(r.Body, &body))
		assert.Equal(t, "provider-model", body["model"])
		assert.Equal(t, float64(3), body["duration"])
		_, _ = io.WriteString(w, `{"id":"video-result","status":"queued"}`)
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "local-video", Key: "test"}
	require.NoError(t, db.Create(&channel).Error)
	submit := func(reference string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(fmt.Sprintf(
			`{"model":"custom-video","prompt":"p","duration":3,"reference_videos":[%q]}`, upstream.URL+reference)))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("Accept-Language", "zh-CN")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, "custom-video")
		common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
		common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
		common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
		common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
		c.Set("model_mapping", `{"custom-video":"provider-model"}`)
		RelayTask(c)
		return rec
	}
	const signature = "private-reference-signature"
	rec := submit("/no-chunk-map.mp4?signature=" + signature)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	var failure dto.TaskResponse[map[string]any]
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &failure))
	assert.Equal(t, "reference_video_duration_unavailable", failure.Code)
	assert.Equal(t, "reference_videos[0]", failure.Data["field"])
	assert.Equal(t, "invalid_video", failure.Data["reason"])
	assert.Contains(t, failure.Message, "reference_videos[0]")
	assert.Contains(t, failure.Message, "重新导出")
	assert.Contains(t, failure.Message, "MP4")
	assert.Contains(t, failure.Message, "MOV")
	assert.NotContains(t, rec.Body.String(), signature)
	assert.NotContains(t, rec.Body.String(), upstream.Listener.Addr().String())
	assert.NotContains(t, rec.Body.String(), "no-chunk-map.mp4")
	assert.Zero(t, creates.Load())
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, initialQuota, user.Quota)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, initialQuota, token.RemainQuota)
	rec = submit("/ref.mp4")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var task model.Task
	require.NoError(t, db.First(&task).Error)
	want := common.QuotaFromFloat(0.1 * common.QuotaPerUnit * 3.5)
	require.Equal(t, want, task.Quota)
	require.NotNil(t, task.PrivateData.BillingContext)
	seconds := task.PrivateData.BillingContext.VideoSeconds
	require.NotNil(t, seconds)
	assert.Equal(t, 3, seconds.Generation)
	assert.Equal(t, 2, seconds.Reference)
	assert.Equal(t, 0.25, seconds.Ratio())
	assert.Equal(t, 3.5, task.PrivateData.BillingContext.OtherRatios["seconds"])
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, initialQuota-want, user.Quota)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, initialQuota-want, token.RemainQuota)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": "{}"}))
	service.RefundTaskQuota(t.Context(), &task, "failed")
	for _, logType := range []int{model.LogTypeConsume, model.LogTypeRefund} {
		var entry model.Log
		require.NoError(t, db.Where("type = ? AND user_id = ?", logType, user.Id).First(&entry).Error)
		var other struct {
			VideoSeconds relaycommon.VideoSeconds `json:"video_seconds"`
		}
		require.NoError(t, common.UnmarshalJsonStr(entry.Other, &other))
		assert.Equal(t, 0.25, other.VideoSeconds.Ratio())
		assert.Equal(t, 3.5, other.VideoSeconds.Total())
		assert.Equal(t, []relaycommon.ReferenceVideoProbe{
			{Method: relaycommon.ReferenceVideoHeaderProbe, DurationSeconds: 2},
		}, other.VideoSeconds.ReferenceProbes)
		assert.NotContains(t, entry.Other, upstream.URL)
	}
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, initialQuota, user.Quota)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{"custom-video":"video_seconds"}`}))
	require.NoError(t, db.Model(&user).Update("quota", want-1).Error)
	rec = submit("/ref.mp4")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.EqualValues(t, 1, creates.Load())

	// 关闭按秒模式后，即使仍有系数，也不探测或计入参考视频。
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": "{}"}))
	rec = submit("/no-chunk-map.mp4")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.EqualValues(t, 2, creates.Load())
	var ordinary model.Task
	require.NoError(t, db.Last(&ordinary).Error)
	require.NotNil(t, ordinary.PrivateData.BillingContext)
	assert.Nil(t, ordinary.PrivateData.BillingContext.VideoSeconds)
	assert.Equal(t, common.QuotaFromFloat(0.1*common.QuotaPerUnit*3), ordinary.Quota)
}

func TestReferenceVideoPresencePricing(t *testing.T) {
	withTieredBillingConfig(t, map[string]string{"movie": "video_reference_price"}, map[string]string{})
	prices, groups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	settings := system_setting.GetFetchSetting()
	protect, logging := settings.EnableSSRFProtection, common.LogConsumeEnabled
	settings.EnableSSRFProtection, common.LogConsumeEnabled = false, true
	t.Cleanup(func() {
		settings.EnableSSRFProtection, common.LogConsumeEnabled = protect, logging
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	service.InitHttpClient()
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	var probes atomic.Int32
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(media.Close)
	for _, tc := range []struct {
		name, fields          string
		base, reference, want float64
		hasVideo              bool
	}{
		{"empty array", `"reference_videos":[]`, 0.1, 0.15, 0.1, false},
		{"image only", `"content":[{"type":"image_url","image_url":{"url":"REF"}}]`, 0.1, 0.15, 0.1, false},
		{"repeated video", `"reference_videos":["REF","REF"]`, 0.1, 0.15, 0.15, true},
		{"free base", `"content":[{"type":"video_url","video_url":{"url":"REF"}}]`, 0, 0.15, 0.15, true},
		{"free reference", `"reference_videos":["REF"]`, 0.1, 0, 0, true},
		{"invalid second link", `"reference_videos":["REF",""]`, 0.1, 0.15, -1, false},
		{"invalid type", `"content":[{"type":123,"video_url":{"url":""}}]`, 0.1, 0.15, -1, false},
		{"missing type", `"content":[{"video_url":{"url":"REF"}}]`, 0.1, 0.15, -1, false},
		{"conflicting type", `"content":[{"type":"text","video_url":{"url":"REF"}}]`, 0.1, 0.15, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Task{}, &model.Log{}))
			const initial = 1000000
			user := model.User{Username: "customer", Quota: initial}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "movie-test", RemainQuota: initial}
			require.NoError(t, db.Create(&token).Error)
			channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "video", Key: "test"}
			require.NoError(t, db.Create(&channel).Error)
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{"movie":%g}`, tc.base)))
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.video_reference_price": fmt.Sprintf(`{"movie":%g}`, tc.reference),
				"billing_setting.video_reference_ratio": `{"movie":99}`,
			}))
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.GreaterOrEqual(t, tc.want, 0.0, "invalid reference reached upstream")
				var body map[string]any
				assert.NoError(t, common.DecodeJson(r.Body, &body))
				assert.Equal(t, float64(10), body["duration"])
				_, _ = io.WriteString(w, `{"id":"accepted","status":"queued"}`)
			}))
			t.Cleanup(upstream.Close)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			body := `{"model":"movie","prompt":"p","duration":10,` + strings.ReplaceAll(tc.fields, "REF", media.URL) + "}"
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "movie")
			common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
			common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
			common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
			common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
			common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			RelayTask(c)
			if tc.want < 0 {
				require.Equal(t, http.StatusBadRequest, rec.Code)
				assert.Contains(t, rec.Body.String(), "invalid_reference_videos")
				require.NoError(t, db.First(&user, user.Id).Error)
				require.NoError(t, db.First(&token, token.Id).Error)
				assert.Equal(t, initial, user.Quota)
				assert.Equal(t, initial, token.RemainQuota)
				return
			}
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var task model.Task
			require.NoError(t, db.First(&task).Error)
			want := common.QuotaFromFloat(tc.want * common.QuotaPerUnit * 10)
			require.Equal(t, want, task.Quota)
			bc := task.PrivateData.BillingContext
			require.NotNil(t, bc)
			require.NotNil(t, bc.VideoSeconds)
			assert.Equal(t, &tc.hasVideo, bc.VideoSeconds.HasReference)
			assert.Equal(t, tc.want, bc.ModelPrice)
			assert.Empty(t, bc.VideoSeconds.ReferenceProbes)
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, initial-want, user.Quota)
			assert.Equal(t, initial-want, token.RemainQuota)
			if want > 0 {
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.video_reference_price": `{"movie":5}`}))
				service.RefundTaskQuota(t.Context(), &task, "failed")
				require.NoError(t, db.First(&user, user.Id).Error)
				assert.Equal(t, initial, user.Quota)
				var refund model.Log
				require.NoError(t, db.Where("type = ?", model.LogTypeRefund).First(&refund).Error)
				assert.Contains(t, refund.Other, fmt.Sprintf(`"has_reference":%t`, tc.hasVideo))
				assert.NotContains(t, refund.Other, media.URL)
			}
		})
	}
	assert.Zero(t, probes.Load())
}

func TestReferenceVideoRetryReservesBeforeUpstream(t *testing.T) {
	groups := ratio_setting.GroupRatio2JSONString()
	prices := ratio_setting.ModelPrice2JSONString()
	modes := config.GlobalConfig.ExportAllConfigs()["billing_setting.billing_mode"]
	freePreConsume := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": modes}))
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = freePreConsume
	})
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"cheap":1,"premium":2,"free":0}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"retry-video":0.0001}`))
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": `{"retry-video":"video_seconds"}`}))
	service.InitHttpClient()

	const unit = 50 // one generated second at $0.0001
	for _, tc := range []struct {
		name, first, next   string
		wallet, token, want int
		reject              bool
	}{
		{"higher group", "cheap", "premium", 100, 100, 2 * unit, false},
		{"wallet short", "cheap", "premium", 99, 100, unit, true},
		{"token short", "cheap", "premium", 100, 99, unit, true},
		{"free to paid", "free", "cheap", 100, 100, unit, false},
		{"paid to free", "premium", "free", 100, 100, 0, false},
		{"reference price changed", "cheap", "premium", 200, 200, 4 * unit, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.User{}))
			user := model.User{Username: "retry-customer", Quota: tc.wallet}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "retry-test", RemainQuota: tc.token}
			require.NoError(t, db.Create(&token).Error)
			var creates atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if creates.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_, _ = io.WriteString(w, `{"id":"retried","status":"queued"}`)
			}))
			t.Cleanup(upstream.Close)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			body := `{"model":"retry-video","prompt":"p","duration":1}`
			if tc.name == "reference price changed" {
				withTieredBillingConfig(t, map[string]string{"retry-video": "video_reference_price"}, map[string]string{})
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.video_reference_price": `{"retry-video":0.0002}`}))
				body = `{"model":"retry-video","prompt":"p","duration":1,"reference_videos":["https://example.invalid/clip.mp4"]}`
			}
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", strings.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "retry-video")
			common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
			common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
			common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningThreshold: -1})
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
			require.NoError(t, err)
			common.SetContextKey(c, constant.ContextKeyAutoGroup, tc.first)
			_, taskErr := relay.RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr)
			require.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode, taskErr.Message)
			if tc.name == "reference price changed" {
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.video_reference_price": `{"retry-video":1}`}))
			}
			common.SetContextKey(c, constant.ContextKeyAutoGroup, tc.next)
			result, taskErr := relay.RelayTaskSubmit(c, info)
			if tc.reject {
				require.NotNil(t, taskErr)
				require.Equal(t, http.StatusForbidden, taskErr.StatusCode)
				assert.True(t, taskErr.LocalError)
				assert.EqualValues(t, 1, creates.Load())
			} else {
				require.Nil(t, taskErr)
				assert.EqualValues(t, 2, creates.Load())
				require.Equal(t, tc.want, result.Quota)
				if tc.next != "free" {
					// The full charge must already be present before settlement.
					require.NoError(t, db.First(&user, user.Id).Error)
					assert.Equal(t, tc.wallet-tc.want, user.Quota)
				}
				require.NoError(t, service.SettleBilling(c, info, result.Quota))
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			assert.Equal(t, tc.wallet-tc.want, user.Quota)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, tc.token-tc.want, token.RemainQuota)
			if tc.reject {
				info.Billing.Refund(c)
				require.EventuallyWithT(t, func(check *assert.CollectT) {
					var restoredWallet model.User
					var restoredToken model.Token
					require.NoError(check, db.First(&restoredWallet, user.Id).Error)
					require.NoError(check, db.First(&restoredToken, token.Id).Error)
					assert.Equal(check, tc.wallet, restoredWallet.Quota)
					assert.Equal(check, tc.token, restoredToken.RemainQuota)
				}, 2*time.Second, 10*time.Millisecond)
			}
		})
	}
}

func TestReferenceVideoFailedTaskSettlementRefundsOnlyCollectedQuota(t *testing.T) {
	oldRestore, oldLog := common.TaskRefundRestoreTokenQuota, common.LogConsumeEnabled
	common.TaskRefundRestoreTokenQuota, common.LogConsumeEnabled = true, true
	t.Cleanup(func() { common.TaskRefundRestoreTokenQuota, common.LogConsumeEnabled = oldRestore, oldLog })
	for _, tc := range []struct {
		name                string
		subscription, token int
		retryRejected       bool
	}{
		{"subscription cannot cover settlement", 49, 100, false},
		{"token cannot cover settlement", 100, 49, false},
		{"subscription cannot cover retry", 49, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupTokenControllerTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.Channel{}, &model.Log{}, &model.Task{}))
			user := model.User{Username: "settlement-customer"}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "settlement-test", RemainQuota: tc.token}
			require.NoError(t, db.Create(&token).Error)
			plan := model.SubscriptionPlan{Title: "video plan"}
			require.NoError(t, db.Create(&plan).Error)
			sub := model.UserSubscription{UserId: user.Id, PlanId: plan.Id, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(tc.subscription)}
			require.NoError(t, db.Create(&sub).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
			info := &relaycommon.RelayInfo{
				UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true, RequestId: "submit",
				OriginModelName: "video", UserSetting: dto.UserSetting{BillingPreference: "subscription_only"},
				TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "task-recorded"}, ChannelMeta: &relaycommon.ChannelMeta{},
			}
			const held = 40
			require.Nil(t, service.PreConsumeBilling(c, 30, info))
			require.Nil(t, service.PreConsumeBilling(c, held, info))
			if tc.retryRejected {
				err := service.PreConsumeBilling(c, 50, info)
				require.NotNil(t, err)
				assert.Equal(t, http.StatusForbidden, err.StatusCode)
				info.Billing.Refund(c)
				require.EventuallyWithT(t, func(check *assert.CollectT) {
					var restoredSub model.UserSubscription
					var restoredToken model.Token
					require.NoError(check, db.First(&restoredSub, sub.Id).Error)
					require.NoError(check, db.First(&restoredToken, token.Id).Error)
					assert.Zero(check, restoredSub.AmountUsed)
					assert.Equal(check, tc.token, restoredToken.RemainQuota)
				}, 2*time.Second, 10*time.Millisecond)
				return
			}
			recordSubmittedTask(c, info, &relay.TaskSubmitResult{Quota: 50, UpstreamTaskID: "accepted", TaskData: []byte(`{}`)})
			var task model.Task
			require.NoError(t, db.First(&task).Error)
			assert.Equal(t, held, task.Quota)
			var consumption model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).First(&consumption).Error)
			assert.Equal(t, held, consumption.Quota)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, held, sub.AmountUsed)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, tc.token-held, token.RemainQuota)
			service.RefundTaskQuota(t.Context(), &task, "render failed")
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.Zero(t, sub.AmountUsed)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, tc.token, token.RemainQuota)
		})
	}
}
