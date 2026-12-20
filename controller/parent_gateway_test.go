package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const parentTaskTestSecret = "synthetic-image-service-secret-0000001"

func TestManagedReadRoutesKeepExhaustedTokenScoped(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ParentAccount{}, &model.Task{}))
	user := model.User{Id: 81, Username: "read-user", ParentID: 2, Group: "default", Status: common.UserStatusEnabled, Quota: 700000}
	require.NoError(t, db.Create(&user).Error)
	account := model.ParentAccount{ID: 2, BillingUserID: user.Id, Frozen: true}
	require.NoError(t, db.Create(&account).Error)
	key := model.Token{Key: "exhausted", UserId: user.Id, ParentID: 2, CredentialVersion: 1, ManagedStatus: "active", Status: common.TokenStatusExhausted}
	require.NoError(t, db.Create(&key).Error)
	r := gin.New()
	read := func(c *gin.Context) { c.JSON(200, gin.H{"token": c.GetInt("token_id")}) }
	r.GET("/v1/dashboard/billing/subscription", middleware.TokenAuth(), GetSubscription)
	r.GET("/v1/videos/:task_id", middleware.TokenAuth(), read)
	r.POST("/v1/videos", middleware.TokenAuth(), read)
	r.GET("/api/task/token/self", middleware.TokenAuthReadOnly(), read)
	run := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer sk-exhausted")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	const subscription = "/v1/dashboard/billing/subscription"
	for _, showToken := range []bool{false, true} {
		saved := common.DisplayTokenStatEnabled
		common.DisplayTokenStatEnabled = showToken
		resp := run("GET", subscription)
		common.DisplayTokenStatEnabled = saved
		require.Equal(t, 200, resp.Code, resp.Body.String())
		assert.Contains(t, resp.Body.String(), `"remain_quota":"0"`)
	}
	assert.Equal(t, 200, run("GET", "/v1/videos/example").Code)
	assert.Equal(t, 200, run("GET", "/api/task/token/self").Code)
	assert.Equal(t, 401, run("POST", "/v1/videos").Code)
	require.NoError(t, db.Model(&account).Update("tokens_disabled", true).Error)
	assert.Equal(t, 401, run("GET", subscription).Code)
	assert.Equal(t, 401, run("GET", "/v1/videos/example").Code)
	require.NoError(t, db.Model(&account).Update("tokens_disabled", false).Error)
	require.NoError(t, db.Model(&key).Update("expired_time", common.GetTimestamp()-1).Error)
	for _, path := range []string{subscription, "/api/task/token/self", "/v1/videos/example"} {
		expired := run("GET", path)
		assert.Equal(t, 401, expired.Code)
		assert.Contains(t, expired.Body.String(), model.ManagedKeyExpiredCode)
		assert.Contains(t, expired.Body.String(), "续期")
		assert.NotContains(t, expired.Body.String(), "remain_quota")
	}
	require.NoError(t, db.Model(&key).Update("managed_status", "lost").Error)
	for _, path := range []string{subscription, "/api/task/token/self"} {
		revoked := run("GET", path)
		assert.Equal(t, 401, revoked.Code)
		assert.NotContains(t, revoked.Body.String(), model.ManagedKeyExpiredCode)
	}
}

func TestManagedReadAuthorityOutageDoesNotInvalidateCredential(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	token := model.Token{Key: "active", UserId: 7, ParentID: 2, CredentialVersion: 1, ManagedStatus: "active",
		Status: common.TokenStatusEnabled, RemainQuota: 5}
	require.NoError(t, db.Create(&token).Error)
	r := gin.New()
	read := func(c *gin.Context) { c.Status(http.StatusOK) }
	r.GET("/api/task/token/self", middleware.TokenAuthReadOnly(), read)
	r.GET("/v1/videos/:task_id", middleware.TokenAuth(), read)
	for _, path := range []string{"/api/task/token/self", "/v1/videos/example"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer sk-active")
		r.ServeHTTP(rec, req)
		assert.GreaterOrEqual(t, rec.Code, 500, path)
		assert.NotContains(t, rec.Body.String(), "no such table")
	}
}

func signedImageGatewayRequest(path, taskID, body, auth string) *http.Request {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	at := strconv.FormatInt(common.GetTimestamp(), 10)
	req.Header.Set("X-Banana-Task-ID", taskID)
	req.Header.Set("X-Banana-Auth-Time", at)
	mac := hmac.New(sha256.New, []byte(parentTaskTestSecret))
	fmt.Fprintf(mac, "v1\n%s\nPOST\n%s\n%s\n%x\n%x", at, path, taskID, sha256.Sum256([]byte(auth)), sha256.Sum256([]byte(body)))
	req.Header.Set("X-Banana-Signature", fmt.Sprintf("%x", mac.Sum(nil)))
	return req
}

func TestParentTaskControlSeparatesOutageFromDenialAndSupportsAdminChannel(t *testing.T) {
	t.Setenv("NEWAPI_TASK_SECRET", parentTaskTestSecret)
	db := openTokenControllerTestDB(t)
	const path = "/api/internal/parent-task"
	const id = "img_1234567890123456"
	r := gin.New()
	r.POST(path, ParentTaskControl)
	call := func(action, credential string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		body, err := common.Marshal(model.ParentTaskControlRequest{Action: action, TaskID: id})
		require.NoError(t, err)
		r.ServeHTTP(rec, signedImageGatewayRequest(path, id, string(body), "Bearer "+credential))
		return rec
	}
	// 表暂时不可读时不能把凭据问题或授权拒绝传给网关。
	for _, action := range []string{"resolve", "register", "accept", "status", "cancel"} {
		rec := call(action, "sk-admin-17")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, action)
		assert.NotContains(t, rec.Body.String(), "grant_denied")
		assert.NotContains(t, rec.Body.String(), "no such table")
	}
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.ParentGrant{}, &model.User{}, &model.ParentAccount{}))
	for i, role := range []int{common.RoleAdminUser, common.RoleCommonUser} {
		user := model.User{Id: i + 1, Username: fmt.Sprintf("ordinary-%d", i), AffCode: fmt.Sprintf("ref%d", i), Role: role, Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(&user).Error)
		key := model.Token{Key: []string{"admin", "member"}[i], UserId: user.Id}
		require.NoError(t, db.Create(&key).Error)
	}
	require.NoError(t, db.Create(&model.Token{Key: "managed", UserId: 1, ParentID: 9}).Error)
	for _, action := range []string{"resolve", "register"} {
		for _, accepted := range []string{"sk-admin-17", "sk-admin", "sk-member"} {
			rec := call(action, accepted)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"kind":"ordinary"`)
		}
		for _, denied := range []string{"sk-admin-0", "sk-admin-other", "sk-admin-17-2", "sk-member-17", "sk-managed-17", "sk-missing"} {
			rec := call(action, denied)
			assert.Equal(t, http.StatusForbidden, rec.Code, denied)
			assert.Contains(t, rec.Body.String(), `"code":"grant_denied"`)
		}
	}
	assert.Equal(t, http.StatusForbidden, call("accept", "").Code)
	require.NoError(t, db.Create(&model.ParentAccount{ID: 10, BillingUserID: 9}).Error)
	require.NoError(t, db.Create(&model.User{Id: 9, ParentID: 10, Username: "expireduser", AffCode: "expired", Status: common.UserStatusEnabled}).Error)
	expired := model.Token{Key: "expired", UserId: 9, ParentID: 10, ManagedStatus: "active", CredentialVersion: 1, Status: common.TokenStatusExpired, ExpiredTime: common.GetTimestamp() - 60}
	require.NoError(t, db.Create(&expired).Error)
	for _, action := range []string{"resolve", "register"} {
		denied := call(action, "sk-expired")
		assert.Equal(t, http.StatusForbidden, denied.Code)
		assert.Contains(t, denied.Body.String(), model.ManagedKeyExpiredCode)
		assert.NotContains(t, denied.Body.String(), "token_id")
	}
	require.NoError(t, db.Model(&model.ParentAccount{}).Where("id = ?", 10).Update("tokens_disabled", true).Error)
	assert.Contains(t, call("resolve", "sk-expired").Body.String(), "grant_denied")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("POST", path, nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestManagedGatewayDispatchConsumesGrantOnce(t *testing.T) {
	t.Setenv("NEWAPI_TASK_SECRET", parentTaskTestSecret)
	previousLogs := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogs })
	savedRetries, savedErrors := common.RetryTimes, constant.ErrorLogEnabled
	prices, groups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		common.RetryTimes, constant.ErrorLogEnabled = savedRetries, savedErrors
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	common.RetryTimes, constant.ErrorLogEnabled = 1, false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"test-image":0.1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	service.InitHttpClient()
	quotaSetting := operation_setting.GetQuotaSetting()
	oldFree, oldMemory := quotaSetting.EnableFreeModelPreConsume, common.MemoryCacheEnabled
	quotaSetting.EnableFreeModelPreConsume, common.MemoryCacheEnabled = false, false
	t.Cleanup(func() { quotaSetting.EnableFreeModelPreConsume, common.MemoryCacheEnabled = oldFree, oldMemory })
	for _, tc := range []struct {
		name     string
		upstream int
		local    int
	}{
		{"success", 200, 0}, {"free", 200, 0}, {"trusted", 200, 0}, {"backup", 502, 0}, {"unavailable", 502, 0}, {"invalid", 400, 0},
		{"provider-payment", 402, 0}, {"provider-conflict", 409, 0}, {"wallet", 0, 402}, {"storage", 0, 503},
		{"balance", 0, 402}, {"free-exhausted", 0, 402}, {"price", 0, 409}, {"limit", 0, 409}, {"expired", 0, 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := 500000
			if tc.name == "trusted" {
				initial = common.GetTrustQuota() + 100000
			}
			if tc.name == "free" || tc.name == "free-exhausted" {
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"test-image":0}`))
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"test-image":0.1}`)) })
			}
			db := setupTokenControllerTestDB(t)
			models := []any{&model.User{}, &model.UserSubscription{}, &model.Task{}, &model.Channel{}, &model.Ability{}, &model.Log{}}
			models = append(models, model.ParentAccessModels()...)
			models = append(models, model.ParentLedgerModels()...)
			models = append(models, model.ParentTaskModels()...)
			require.NoError(t, db.AutoMigrate(models...))
			user := model.User{Id: 101, Username: "test-image-user", ParentID: 1, Status: common.UserStatusEnabled, Quota: initial, Group: "default"}
			require.NoError(t, db.Create(&user).Error)
			require.NoError(t, db.Create(&model.ParentAccount{ID: 1, BillingUserID: user.Id}).Error)
			require.NoError(t, db.Create(&model.ParentBalance{ParentID: 1}).Error)
			key := model.Token{Key: "synthetic", UserId: user.Id, ParentID: 1, CredentialVersion: 1, ManagedStatus: "active", Group: "default", RemainQuota: initial, Status: common.TokenStatusEnabled}
			require.NoError(t, db.Create(&key).Error)
			var calls, backupCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				code := tc.upstream
				calls.Add(1)
				assert.Empty(t, r.Header.Get("X-Banana-Signature"))
				assert.Empty(t, r.Header.Get("X-Banana-Task-ID"))
				if r.Header.Get("Authorization") == "Bearer backup-key" {
					backupCalls.Add(1)
					if tc.name == "backup" {
						code = 200
					}
				}
				var saved model.Token
				if assert.NoError(t, db.First(&saved, key.Id).Error) {
					wantHold := 50000
					if tc.name == "trusted" || tc.name == "free" {
						wantHold = 0
					}
					assert.Equal(t, initial-wantHold, saved.RemainQuota)
				}
				w.WriteHeader(code)
				if code == http.StatusOK {
					_, _ = io.WriteString(w, `{"data":[{"url":"https://example.test/image"}],"usage":{"input_tokens":42,"output_tokens":11,"total_tokens":53}}`)
					return
				}
				_, _ = io.WriteString(w, `{"error":{"code":"invalid_image","message":"unavailable","type":"invalid_request_error"}}`)
			}))
			defer server.Close()
			backup := model.Channel{Id: 2, Type: constant.ChannelTypeOpenAI, Name: "backup", Key: "backup-key", BaseURL: &server.URL, Group: "default", Models: "test-image", Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&backup).Error)
			require.NoError(t, db.Create(&model.Ability{ChannelId: backup.Id, Model: "test-image", Group: "default", Enabled: true}).Error)
			const id = "img_zzzzzzzzzzzzzzzz"
			const path = "/v1/images/generations"
			const body = `{"model":"test-image","prompt":"test","n":1,"response_format":"url"}`
			r := gin.New()
			r.Use(middleware.RequestId())
			r.POST("/api/internal/parent-task", ParentTaskControl)
			r.POST(path, middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyOriginalModel, "test-image")
				common.SetContextKey(c, constant.ContextKeyChannelId, 1)
				common.SetContextKey(c, constant.ContextKeyChannelKey, "primary-key")
				common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
				Relay(c, types.RelayFormatOpenAIImage)
			})
			serve := func(req *http.Request) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				return rec
			}
			input := model.ParentTaskControlRequest{TaskID: id, Model: "test-image", Path: path, BodyHash: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), ExpiresAt: common.GetTimestamp() + 600}
			for _, action := range []string{"register", "accept"} {
				input.Action = action
				raw, err := common.Marshal(input)
				require.NoError(t, err)
				rec := serve(signedImageGatewayRequest("/api/internal/parent-task", id, string(raw), "Bearer sk-synthetic"))
				require.Equal(t, 200, rec.Code, rec.Body.String())
			}
			for _, req := range []*http.Request{signedImageGatewayRequest(path, id, body+" ", "Bearer parentgrant"), signedImageGatewayRequest(path, id, body, "Bearer sk-synthetic")} {
				require.Equal(t, 401, serve(req).Code)
			}
			assert.Zero(t, calls.Load())
			require.NoError(t, db.Model(&key).Updates(map[string]any{"managed_status": "paused", "status": common.TokenStatusDisabled, "key": "rotated", "credential_version": 2}).Error)
			grant := db.Model(&model.ParentGrant{}).Where("task_id = ?", id)
			wantWallet, wantToken := initial, initial
			switch tc.name {
			case "free-exhausted":
				wantToken = 0
				require.NoError(t, db.Model(&key).Update("remain_quota", wantToken).Error)
			case "balance":
				wantToken = 100
				require.NoError(t, db.Model(&key).Update("remain_quota", wantToken).Error)
			case "wallet":
				wantWallet = 100
				require.NoError(t, db.Model(&user).Update("quota", wantWallet).Error)
			case "storage":
				require.NoError(t, db.Exec(`CREATE TRIGGER reject_dispatch BEFORE UPDATE OF status ON parent_grants
					WHEN NEW.status = 'dispatched' BEGIN SELECT RAISE(ABORT, 'dispatch write failed'); END`).Error)
			case "price":
				require.NoError(t, grant.Update("price_version", "changed").Error)
			case "limit":
				require.NoError(t, grant.Update("max_quota", 100).Error)
			case "expired":
				require.NoError(t, grant.Update("expires_at", common.GetTimestamp()-1).Error)
			}
			rec := serve(signedImageGatewayRequest(path, id, body, "Bearer parentgrant"))
			success := tc.upstream == 200 || tc.name == "backup"
			if success && tc.name != "free" {
				wantWallet -= 50000
				wantToken -= 50000
			}
			// 原生失败退款是异步的，等待两笔余额落稳后再复核原单。
			require.Eventually(t, func() bool {
				var owner model.User
				var token model.Token
				return db.First(&owner, user.Id).Error == nil && db.First(&token, key.Id).Error == nil &&
					owner.Quota == wantWallet && token.RemainQuota == wantToken
			}, 2*time.Second, time.Millisecond, "status %d body %s", rec.Code, rec.Body.String())
			if tc.local != 0 {
				require.Equal(t, tc.local, rec.Code, rec.Body.String())
				if tc.local == 503 {
					assert.Empty(t, rec.Header().Get("X-Banana-Result"))
				} else {
					assert.Equal(t, "rejected", rec.Header().Get("X-Banana-Result"))
				}
				assert.Zero(t, calls.Load())
				state, err := model.ChangeParentGrant(id, "cancel")
				require.NoError(t, err)
				assert.Equal(t, "cancelled", state.State)
				reason := "grant_denied"
				if tc.local == 402 {
					reason = "insufficient_balance"
				}
				_, err = model.RecordParentGrantResult(model.ParentTaskControlRequest{TaskID: id, Result: "failed", FailureReason: reason})
				require.NoError(t, err)
				return
			}
			assert.Empty(t, rec.Header().Get("X-Banana-Result"))
			wantCalls := int32(1)
			if operation_setting.ShouldRetryByStatusCode(tc.upstream) {
				wantCalls++
			}
			require.Equal(t, wantCalls, calls.Load(), rec.Body.String())
			assert.Equal(t, wantCalls-1, backupCalls.Load())
			state, err := model.ChangeParentGrant(id, "status")
			require.NoError(t, err)
			assert.Equal(t, "dispatched", state.State)
			again := serve(signedImageGatewayRequest(path, id, body, "Bearer parentgrant"))
			assert.Equal(t, 401, again.Code)
			assert.Equal(t, wantCalls, calls.Load())
			if !success {
				assert.Equal(t, tc.upstream, rec.Code)
				return
			}
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			requestID := rec.Header().Get(common.RequestIdKey)
			require.NotEmpty(t, requestID)
			require.NotEqual(t, id, requestID)
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("token_id = ? AND request_id = ? AND type = ?", key.Id, id, model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, initial-wantToken, logs[0].Quota)
			assert.Contains(t, logs[0].Other, requestID)
			rows, err := model.GetParentUsageByToken(key.Id, 0, 0, 0, 10)
			require.NoError(t, err)
			if tc.name == "free" {
				assert.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.NotNil(t, rows[0].PromptTokens)
			require.NotNil(t, rows[0].CompletionTokens)
			assert.Equal(t, 42, *rows[0].PromptTokens)
			assert.Equal(t, 11, *rows[0].CompletionTokens)
		})
	}
}

func TestManagedChannelRetryMatchesOrdinary(t *testing.T) {
	t.Setenv("NEWAPI_TASK_SECRET", parentTaskTestSecret)
	retries, errorLog, memory := common.RetryTimes, constant.ErrorLogEnabled, common.MemoryCacheEnabled
	prices, groups := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		common.RetryTimes, constant.ErrorLogEnabled, common.MemoryCacheEnabled = retries, errorLog, memory
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(prices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	common.RetryTimes, constant.ErrorLogEnabled, common.MemoryCacheEnabled = 1, false, false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"retry-video":0.01,"gemini-test-image":0.01,"test-image":0.01}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	service.InitHttpClient()
	for _, tc := range []struct {
		model, path, body, result string
		format                    types.RelayFormat
		channelType, charge       int
	}{
		{"retry-video", "/v1/videos", `{"model":"retry-video","prompt":"test","seconds":"4"}`,
			`{"id":"provider-video","status":"queued"}`, "", constant.ChannelTypeOpenAI, 20000},
		{"gemini-test-image", "/v1beta/models/gemini-test-image:generateContent", `{"contents":[{"parts":[{"text":"draw a tree"}]}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"ok"}],"role":"model"},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3,"totalTokenCount":15}}`,
			types.RelayFormatGemini, constant.ChannelTypeGemini, 5000},
		{"test-image", "/v1/images/generations", `{"model":"test-image","prompt":"test","n":2,"response_format":"url"}`,
			`{"data":[{"url":"https://example.test/a"},{"url":"https://example.test/b"}],"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}`,
			types.RelayFormatOpenAIImage, constant.ChannelTypeOpenAI, 10000},
	} {
		for _, status := range []int{400, 408, 502} {
			t.Run(fmt.Sprintf("%s/%d", tc.model, status), func(t *testing.T) {
				db := setupTokenControllerTestDB(t)
				require.NoError(t, db.AutoMigrate(&model.User{}, &model.UserSubscription{}, &model.ParentAccount{}, &model.ParentGrant{}, &model.ParentReceipt{}, &model.Task{}, &model.Channel{}, &model.Ability{}, &model.Log{}))
				var first, second atomic.Int32
				primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					first.Add(1)
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"not available"}}`)
				}))
				defer primary.Close()
				backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					second.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, tc.result)
				}))
				defer backup.Close()
				ch := model.Channel{Id: 2, Type: tc.channelType, Status: common.ChannelStatusEnabled, Name: "backup", Models: tc.model, Group: "default", Key: "backup", BaseURL: &backup.URL}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{ChannelId: 2, Model: tc.model, Group: "default", Enabled: true}).Error)
				r := gin.New()
				r.Use(middleware.RequestId())
				r.POST(tc.path, middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
					common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
					common.SetContextKey(c, constant.ContextKeyChannelId, 1)
					common.SetContextKey(c, constant.ContextKeyChannelKey, "primary")
					common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, primary.URL)
					if tc.path == "/v1/videos" {
						RelayTask(c)
					} else {
						Relay(c, tc.format)
					}
				})
				type outcome struct {
					status, charged int
					primary, backup int32
				}
				var ordinary outcome
				clients := []int{1, 2} // 普通、受管直连
				if tc.path != "/v1/videos" {
					clients = append(clients, 3) // 图片网关
				}
				for _, id := range clients {
					managed, gateway := id != 1, id == 3
					name := fmt.Sprintf("key%d", id)
					const initial = 500000
					user := model.User{Id: id, Username: name, AffCode: name, Status: common.UserStatusEnabled, Group: "default", Quota: initial}
					token := model.Token{Id: id, UserId: id, Key: name, Status: common.TokenStatusEnabled, Group: "default", RemainQuota: initial, ExpiredTime: -1}
					if managed {
						user.ParentID, token.ParentID = id, id
						token.ManagedStatus, token.CredentialVersion = "active", 1
						require.NoError(t, db.Create(&model.ParentAccount{ID: id, BillingUserID: id, Email: name + "@example.test"}).Error)
					}
					require.NoError(t, db.Create(&user).Error)
					require.NoError(t, db.Create(&token).Error)
					first.Store(0)
					second.Store(0)
					req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Authorization", "Bearer sk-"+token.Key)
					const grantID = "img_abcdefghijklmnop"
					if gateway {
						_, err := model.ResolveParentTask(token.Key, model.ParentTaskControlRequest{Action: "register", TaskID: grantID, Model: tc.model, Path: tc.path, BodyHash: fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body))), ExpiresAt: common.GetTimestamp() + 60})
						require.NoError(t, err)
						_, err = model.ChangeParentGrant(grantID, "accept")
						require.NoError(t, err)
						req = signedImageGatewayRequest(tc.path, grantID, tc.body, "Bearer parentgrant")
					}
					rec := httptest.NewRecorder()
					r.ServeHTTP(rec, req)
					require.EqualValues(t, 1, first.Load(), rec.Body.String())
					want := 0
					if rec.Code == http.StatusOK {
						want = tc.charge
					}
					require.Eventually(t, func() bool {
						var current model.Token
						var owner model.User
						return db.First(&current, id).Error == nil && db.First(&owner, id).Error == nil &&
							current.RemainQuota == initial-want && current.UsedQuota == want && owner.Quota == initial-want
					}, time.Second, time.Millisecond, "status %d body %s", rec.Code, rec.Body.String())
					got := outcome{rec.Code, want, first.Load(), second.Load()}
					var firstUses int64
					require.NoError(t, db.Model(&model.ParentReceipt{}).Where("action = ? AND actor_id = ?", "first_use", id).Count(&firstUses).Error)
					if managed && !gateway {
						assert.EqualValues(t, 1, firstUses)
					} else {
						assert.Zero(t, firstUses)
					}
					if status == 502 {
						require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
						require.EqualValues(t, 1, second.Load())
					}
					if !managed {
						ordinary = got
						continue
					}
					assert.Equal(t, ordinary, got)
					if gateway {
						state, err := model.ChangeParentGrant(grantID, "status")
						require.NoError(t, err)
						assert.Equal(t, "dispatched", state.State)
					} else if tc.path == "/v1/videos" && want > 0 {
						var saved model.Task
						require.NoError(t, db.Where("token_id = ?", id).First(&saved).Error)
						assert.True(t, saved.PrivateData.ManagedToken)
						assert.Equal(t, id, saved.PrivateData.TokenId)
						assert.Equal(t, want, saved.Quota)
						assert.Equal(t, 2, saved.ChannelId)
						assert.Contains(t, rec.Body.String(), saved.TaskID)
						var log model.Log
						require.NoError(t, db.Where("token_id = ? AND request_id = ?", id, saved.TaskID).First(&log).Error)
						assert.Equal(t, want, log.Quota)
					}
				}
			})
		}
	}
}
