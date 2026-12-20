package controller

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentDeliveryFailureResponse(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ParentAudit{}))
	for _, tc := range []struct {
		err    error
		status int
	}{
		{model.ErrParentDelivery, http.StatusBadRequest},
		{errors.New("driver failed reading private-value"), http.StatusInternalServerError},
	} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("parent", model.ParentPrincipal{ParentID: 1})
		parentLedgerResult(ctx, nil, tc.err)
		assert.Equal(t, tc.status, rec.Code)
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.NotContains(t, rec.Body.String(), "private-value")
		if tc.status == http.StatusInternalServerError {
			assert.NotContains(t, rec.Body.String(), model.ErrParentDelivery.Error())
		}
	}
}

func TestParentRedeemStorageFailureKeepsCredentialsPrivate(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Redemption{}))
	user := model.User{Username: "holder", Status: common.UserStatusEnabled, Quota: 100}
	require.NoError(t, db.Create(&user).Error)
	key := model.Token{Key: common.GetUUID(), UserId: user.Id, Status: common.TokenStatusEnabled, RemainQuota: 100}
	code := model.Redemption{Key: common.GetUUID(), Quota: 50}
	require.NoError(t, db.Create(&key).Error)
	require.NoError(t, db.Create(&code).Error)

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
	// 缺少兑换回执表，鉴权后的事务须失败且保留可定位的错误。
	attempt := common.GetUUID()
	_, err := model.RedeemByTokenAttempt(code.Key, user.Id, key.Id, key.Key, attempt)
	require.ErrorIs(t, err, model.ErrRedeemFailed)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&code, code.Id).Error)
	assert.Equal(t, 100, user.Quota)
	assert.Equal(t, common.RedemptionCodeStatusEnabled, code.Status)
	assert.Contains(t, diagnostic.String(), "redemption")
	assert.Contains(t, diagnostic.String(), "receipt")
	for _, secret := range []string{key.Key, code.Key, attempt} {
		assert.NotContains(t, diagnostic.String(), secret)
	}
}

func TestManagedBillingAuthStorageFailure(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	key := model.Token{Key: "billingauth", UserId: 12, ParentID: 7, CredentialVersion: 1,
		ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: 123}
	require.NoError(t, db.Create(&key).Error)
	router := gin.New()
	router.GET("/v1/dashboard/billing/subscription", middleware.TokenAuth(), GetSubscription)
	router.GET("/dashboard/billing/usage", middleware.TokenAuth(), GetUsage)
	router.GET("/api/log/token", middleware.TokenAuthReadOnly(), GetLogByKey)
	router.GET("/api/usage/token/", middleware.TokenAuthReadOnly(), GetTokenUsage)
	call := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer sk-"+key.Key)
		router.ServeHTTP(rec, req)
		return rec
	}
	// 先缺母账号表，再缺用户表，分别覆盖取账单前的两次查库。
	paths := []string{"/v1/dashboard/billing/subscription", "/dashboard/billing/usage", "/api/log/token", "/api/usage/token/"}
	for _, path := range paths {
		rec := call(path)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.NotContains(t, rec.Body.String(), "no such table")
	}
	require.NoError(t, db.AutoMigrate(&model.ParentAccount{}))
	account := model.ParentAccount{ID: key.ParentID, BillingUserID: key.UserId}
	require.NoError(t, db.Create(&account).Error)
	for _, path := range paths {
		assert.Equal(t, http.StatusServiceUnavailable, call(path).Code, path)
	}
	require.NoError(t, db.Model(&account).Update("tokens_disabled", true).Error)
	for _, path := range paths {
		assert.Equal(t, http.StatusUnauthorized, call(path).Code, path)
	}
}

func TestManagedTokenUsageRecheckStorageFailure(t *testing.T) {
	db := openTokenControllerTestDB(t)
	key := model.Token{Id: 1, Key: "recheck", UserId: 12, ParentID: 7, CredentialVersion: 1,
		ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: 123, ExpiredTime: -1}
	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/usage/token/", nil)
		ctx.Request.Header.Set("Authorization", "Bearer sk-"+key.Key)
		common.SetContextKey(ctx, constant.ContextKeyManagedToken, true)
		ctx.Set("token_id", key.Id)
		ctx.Set("token_key", key.Key)
		GetTokenUsage(ctx)
		return rec
	}
	assert.Equal(t, http.StatusServiceUnavailable, call().Code)
	require.NoError(t, db.AutoMigrate(&model.Token{}))
	require.NoError(t, db.Create(&key).Error)
	rec := call()
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), "no such table")
	assert.NotContains(t, rec.Body.String(), key.Key)
	require.NoError(t, db.AutoMigrate(&model.ParentAccount{}))
	require.NoError(t, db.Create(&model.ParentAccount{ID: key.ParentID, BillingUserID: key.UserId, TokensDisabled: true}).Error)
	assert.Equal(t, http.StatusUnauthorized, call().Code)
}

func TestManagedBillingQueriesDistinguishUnavailableFromRevoked(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	key := model.Token{Key: "billing-query", UserId: 12, ParentID: 7, CredentialVersion: 1,
		ManagedStatus: "active", Status: common.TokenStatusEnabled, RemainQuota: 123}
	require.NoError(t, db.Create(&key).Error)
	call := func(handler gin.HandlerFunc) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/dashboard/billing", nil)
		common.SetContextKey(ctx, constant.ContextKeyManagedToken, true)
		ctx.Set("token_id", key.Id)
		ctx.Set("token_key", key.Key)
		handler(ctx)
		return rec
	}
	for _, handler := range []gin.HandlerFunc{GetSubscription, GetUsage} {
		rec := call(handler)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.NotContains(t, rec.Body.String(), "no such table")
		assert.NotContains(t, rec.Body.String(), model.ErrParentAsset.Error())
	}
	require.NoError(t, db.AutoMigrate(&model.ParentAccount{}, &model.Task{}))
	require.NoError(t, db.Create(&model.ParentAccount{ID: key.ParentID, BillingUserID: key.UserId, TokensDisabled: true}).Error)
	for _, handler := range []gin.HandlerFunc{GetSubscription, GetUsage} {
		rec := call(handler)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), model.ErrParentAsset.Error())
	}
}

func TestManagedSubscriptionSeparatesSettledAndHeldQuota(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ParentAccount{}, &model.Task{}))
	require.NoError(t, db.AutoMigrate(model.ParentLedgerModels()...))
	require.NoError(t, db.AutoMigrate(model.ParentTaskModels()...))
	require.NoError(t, db.Create(&model.ParentAccount{ID: 6, BillingUserID: 45}).Error)
	require.NoError(t, db.Create(&model.User{Id: 45, ParentID: 6, Username: "holder", Status: common.UserStatusEnabled, Quota: 5000000}).Error)
	key := model.Token{UserId: 45, ParentID: 6, Key: "billing-hold", CredentialVersion: 1, Status: common.TokenStatusEnabled,
		ManagedStatus: "active", RemainQuota: 5000000, ExpiredTime: -1}
	require.NoError(t, db.Create(&key).Error)
	require.NoError(t, db.Create(&model.Task{UserId: key.UserId, TokenId: key.Id + 1, TaskID: "other", Quota: 100, Status: model.TaskStatusInProgress}).Error)
	check := func(remain, used, held string) {
		t.Helper()
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/dashboard/billing/subscription", nil)
		common.SetContextKey(ctx, constant.ContextKeyManagedToken, true)
		ctx.Set("token_id", key.Id)
		ctx.Set("token_key", key.Key)
		GetSubscription(ctx)
		require.Equal(t, http.StatusOK, rec.Code)
		var data map[string]any
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &data))
		assert.Equal(t, remain, data["remain_quota"])
		assert.Equal(t, used, data["used_quota"])
		assert.Equal(t, held, data["held_quota"])
	}
	task := model.Task{UserId: key.UserId, TokenId: key.Id, TaskID: "held-subscription", Quota: 500000, Status: model.TaskStatusInProgress}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Model(&key).Updates(map[string]any{"remain_quota": 4500000, "used_quota": 500000}).Error)
	check("4500000", "0", "500000")
	require.NoError(t, db.Model(&task).Update("status", model.TaskStatusSuccess).Error)
	require.NoError(t, db.Model(&key).Updates(map[string]any{"remain_quota": -10, "used_quota": 5000010, "archived": true, "status": common.TokenStatusExhausted}).Error)
	check("-10", "5000010", "0")
}

func TestManagedTokenLogsRouteIsolatedAndRevocable(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ParentAccount{}, &model.Task{}, &model.ParentEntry{}, &model.Log{}))
	account := model.ParentAccount{ID: 6, BillingUserID: 45}
	require.NoError(t, db.Create(&account).Error)
	require.NoError(t, db.Create(&model.User{Id: 45, Username: "holder", ParentID: 6, Status: common.UserStatusEnabled}).Error)
	token := model.Token{Key: "testusagekey", UserId: 45, ParentID: 6, Status: common.TokenStatusExhausted, ManagedStatus: "active", CredentialVersion: 1}
	require.NoError(t, db.Create(&token).Error)
	for i, id := range []string{"mine", "other"} {
		require.NoError(t, db.Create(&model.Task{UserId: token.UserId, TokenId: token.Id + i, TaskID: id, Status: model.TaskStatusFailure, CreatedAt: 99, FinishTime: 100, Quota: 60,
			PrivateData: model.TaskPrivateData{Settlement: &model.TaskSettlement{OriginalQuota: 60, TokenAdjusted: true}}}).Error)
	}
	require.NoError(t, db.Create(&model.Log{UserId: token.UserId, TokenId: token.Id, Type: model.LogTypeRefund, Quota: 60, RequestId: "mine", CreatedAt: 100, Content: "internal-only"}).Error)
	router := gin.New()
	router.GET("/api/log/token", middleware.TokenAuthReadOnly(), GetLogByKey)
	request := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/log/token?"+query, nil)
		r.Header.Set("Authorization", "Bearer sk-"+token.Key)
		router.ServeHTTP(w, r)
		return w
	}
	response := request("start_timestamp=100&end_timestamp=100")
	require.Equal(t, 200, response.Code)
	var result struct {
		Success bool                `json:"success"`
		Data    []model.ParentUsage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.Len(t, result.Data, 1)
	assert.Equal(t, "mine", result.Data[0].OrderID)
	assert.Equal(t, model.LogTypeRefund, result.Data[0].Type)
	assert.Equal(t, "refund", result.Data[0].UsageKind)
	assert.Equal(t, int64(60), result.Data[0].Quota)
	assert.NotContains(t, response.Body.String(), "internal-only")
	empty := request("start_timestamp=101&end_timestamp=101")
	require.Equal(t, http.StatusOK, empty.Code)
	assert.JSONEq(t, `{"success":true,"message":"","data":[]}`, empty.Body.String())
	for _, query := range []string{"", "start_timestamp=0&end_timestamp=0", "start_timestamp=100&end_timestamp=0"} {
		assert.Equal(t, http.StatusOK, request(query).Code, query)
	}
	for _, query := range []string{
		"start_timestamp=-1", "end_timestamp=-1", "start_timestamp=200&end_timestamp=100",
		"start_timestamp=bad", "end_timestamp=9223372036854775808", "p=-1",
	} {
		rec := request(query)
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
		assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		assert.NotContains(t, rec.Body.String(), "稍后重试")
	}
	require.NoError(t, db.Migrator().DropTable(&model.Log{}))
	unavailable := request("")
	assert.Equal(t, http.StatusServiceUnavailable, unavailable.Code)
	assert.NotContains(t, unavailable.Body.String(), "no such table")
	require.NoError(t, db.Model(&token).Update("managed_status", "paused").Error)
	assert.Equal(t, http.StatusUnauthorized, request("start_timestamp=-1").Code)
}

func TestParentReportOrdersByKey(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ParentOrder{}, &model.ParentOrderItem{}, &model.ParentAudit{}))
	require.NoError(t, db.Create(&[]model.ParentOrder{
		{ParentID: 1, OrderID: "batch", RequestID: "one", Action: "issue_key"},
		{ParentID: 1, OrderID: "credit", RequestID: "two", Action: "add"},
		{ParentID: 1, OrderID: "unrelated", RequestID: "three", Action: "pause"},
		{ParentID: 2, OrderID: "foreign", RequestID: "four", Action: "issue_key"},
	}).Error)
	require.NoError(t, db.Create(&[]model.ParentOrderItem{
		{OrderID: "batch", TokenID: 11}, {OrderID: "batch", TokenID: 12},
		{OrderID: "credit", TokenID: 11}, {OrderID: "unrelated", TokenID: 12},
		{OrderID: "foreign", TokenID: 21},
	}).Error)
	router := gin.New()
	router.GET("/api/parent/orders", func(c *gin.Context) {
		c.Set("parent", model.ParentPrincipal{ParentID: 1})
	}, ParentReport("orders", false))
	router.GET("/api/root/parent/orders", ParentReport("orders", true))
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/api/parent/orders?token_id=11", []string{"credit", "batch"}},
		{"/api/root/parent/orders?token_id=11", []string{"credit", "batch"}},
		{"/api/parent/orders?token_id=21", []string{}},
		{"/api/root/parent/orders?parent_id=1&token_id=21", []string{}},
		{"/api/root/parent/orders?token_id=21", []string{"foreign"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			require.Equal(t, http.StatusOK, rec.Code)
			var result struct {
				Data struct {
					Items []model.ParentOrder `json:"items"`
					Total int                 `json:"total"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
			assert.Equal(t, len(tc.want), result.Data.Total)
			require.Len(t, result.Data.Items, len(tc.want))
			for i, id := range tc.want {
				assert.Equal(t, id, result.Data.Items[i].OrderID)
			}
		})
	}
}

func TestParentReportArchiveQueryIsIndependentOfStatus(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ParentGrant{}, &model.Task{}, &model.Log{}))
	for _, archived := range []bool{false, true} {
		token := model.Token{ParentID: 8, UserId: 12, Key: common.GetUUID(), Archived: archived, ManagedStatus: "paused", Status: common.TokenStatusDisabled, RemainQuota: -10}
		require.NoError(t, db.Create(&token).Error)
	}
	router := gin.New()
	router.GET("/keys", ParentReport("keys", true))
	query := func(param string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/keys?parent_id=8&status=paused&max_quota=-1"+param, nil))
		return rec
	}
	for _, tc := range []struct {
		param    string
		archived bool
	}{{"", false}, {"&archived=0", false}, {"&archived=1", true}} {
		response := query(tc.param)
		require.Equal(t, http.StatusOK, response.Code)
		var body struct {
			Data struct {
				Items []model.ParentKeyView `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body))
		require.Len(t, body.Data.Items, 1)
		item := body.Data.Items[0]
		assert.Equal(t, tc.archived, item.Archived)
		assert.Equal(t, "paused", item.Status)
		assert.EqualValues(t, -10, item.RemainQuota)
	}
	assert.Equal(t, http.StatusBadRequest, query("&archived=true").Code)
}
