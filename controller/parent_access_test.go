package controller

import (
	"bytes"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentFundsRetryTimeOnlyForAuthenticatedLockout(t *testing.T) {
	until := time.Now().Add(15 * time.Minute).Unix()
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	parentAccessFailure(ctx, &model.ParentFundsLockedError{Until: until})
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	delay, err := strconv.ParseInt(rec.Header().Get("Retry-After"), 10, 64)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, delay, until-time.Now().Unix())
	assert.LessOrEqual(t, delay, int64(900))
	assert.Contains(t, rec.Body.String(), "北京时间 "+time.Unix(until, 0).UTC().Add(8*time.Hour).Format("01月02日 15:04:05"))

	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	parentAccessFailure(ctx, model.ErrParentRateLimited)
	assert.Empty(t, rec.Header().Get("Retry-After"))
	assert.NotContains(t, rec.Body.String(), "北京时间")
}

func TestParentRootProofStorageFailureIsNotDenial(t *testing.T) {
	engine, root := channelKeyTwoFactorFixture(t)
	// 缺少票据表，审计表仍可写。
	require.NoError(t, model.DB.AutoMigrate(&model.ParentAudit{}))
	group := engine.Group("/api/root/parent", middleware.RootAuth(), ParentRootSession)
	group.POST("/authorize", ParentRootAuthorize)
	group.POST("/create", RequireParentRootAction, func(*gin.Context) { require.FailNow(t, "write reached") })
	browser := newChannelKeyTestBrowser(t, engine, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)
	const path = "/api/root/parent/create"
	auth := browser.post("/api/root/parent/authorize", gin.H{"path": path, "digest": strings.Repeat("a", 64)}, "")
	assert.Equal(t, http.StatusServiceUnavailable, auth.status)
	assert.NotEqual(t, "VERIFICATION_INVALID", auth.Code)
	assert.Empty(t, auth.Data.Proof)

	req := httptest.NewRequest(http.MethodPost, "https://new-api.test"+path, strings.NewReader("{}"))
	req.Header.Set("New-Api-User", strconv.Itoa(root.Id))
	req.Header.Set("X-Parent-Proof", strings.Repeat("a", 48))
	for _, cookie := range browser.cookies.Cookies(req.URL) {
		req.AddCookie(cookie)
	}
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	assert.Equal(t, http.StatusServiceUnavailable, out.Code)
	assert.NotContains(t, out.Body.String(), "VERIFICATION_INVALID")
	assert.NotContains(t, out.Body.String(), "parent_tickets")
	var denied int64
	require.NoError(t, model.DB.Model(&model.ParentAudit{}).Where("result = ?", "denied").Count(&denied).Error)
	assert.Zero(t, denied)
}

func TestParentEntrancesFollowDeployment(t *testing.T) {
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ParentEntrance{}))
	const origin = "https://partners.example.test"
	const next = "https://next.example.test"
	t.Setenv("PARENT_CONSOLE_ORIGIN", "https://ops.example.test")
	require.NoError(t, db.Create(&model.ParentEntrance{
		Origin: origin, Version: 3, Audience: "registered", ServiceID: "portal", Enabled: true,
	}).Error)
	for _, tc := range []struct {
		configured, want string
		total            int
	}{
		{"", "", 0},
		{origin + "/admin", "", 0},
		{origin, origin, 1},
		{next, next, 0},
	} {
		t.Setenv("PARENT_MANAGE_ORIGIN", tc.configured)
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ParentEntrances(ctx)
		var result struct {
			Data struct {
				Configured string                 `json:"configured_origin"`
				Items      []model.ParentEntrance `json:"items"`
				Total      int                    `json:"total"`
			} `json:"data"`
		}
		require.Equal(t, http.StatusOK, rec.Code)
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		assert.Equal(t, tc.want, result.Data.Configured)
		assert.Equal(t, tc.total, result.Data.Total)
		require.NotNil(t, result.Data.Items)
		require.Len(t, result.Data.Items, tc.total)
		if tc.total == 1 {
			assert.Equal(t, origin, result.Data.Items[0].Origin)
			assert.Equal(t, 3, result.Data.Items[0].Version)
		}
	}
}

func TestParentRootCreateRequiresCurrentRoleAndExactBody(t *testing.T) {
	t.Setenv("PARENT_CF_ACCOUNT_ID", "")
	t.Setenv("PARENT_CONSOLE_ORIGIN", "")
	engine, root := channelKeyTwoFactorFixture(t)
	require.NoError(t, model.DB.AutoMigrate(model.ParentAccessModels()...))
	require.NoError(t, model.DB.AutoMigrate(model.ParentLedgerModels()...))
	group := engine.Group("/api/root/parent", middleware.RootAuth(), ParentRootSession)
	group.POST("/authorize", ParentRootAuthorize)
	group.Use(RequireParentRootAction)
	group.POST("/create", ParentCreate)
	group.GET("/accounts", ParentAccounts)
	group.GET("/audit", ParentAuditLog)
	browser := newChannelKeyTestBrowser(t, engine, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)
	path := "/api/root/parent/create"
	body := []byte(`{"name":"Isolated A","email":"a@example.test","max_batch":80,"max_order_quota":"2200000000","daily_quota":"0"}`)
	auth := browser.post("/api/root/parent/authorize", gin.H{"path": path, "digest": hex.EncodeToString(common.Sha256Raw(body))}, "")
	require.True(t, auth.Success)
	require.NotEmpty(t, auth.Data.Proof)
	request := func(method, path string, payload []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://new-api.test"+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("New-Api-User", strconv.Itoa(root.Id))
		req.Header.Set("X-Parent-Proof", auth.Data.Proof)
		for _, cookie := range browser.cookies.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	assert.Equal(t, 403, request("POST", path, bytes.Replace(body, []byte("2200000000"), []byte("1"), 1)).Code)
	result := request("POST", path, body)
	require.Equal(t, http.StatusOK, result.Code)
	var response struct {
		Success bool                `json:"success"`
		Data    model.ParentAccount `json:"data"`
	}
	require.NoError(t, common.Unmarshal(result.Body.Bytes(), &response))
	require.True(t, response.Success)
	assert.Equal(t, int64(2200000000), response.Data.MaxOrderQuota)
	assert.False(t, response.Data.AccessEnabled())
	assert.Equal(t, "no-store", result.Header().Get("Cache-Control"))
	assert.NotContains(t, result.Body.String(), auth.Data.Proof)
	assert.Equal(t, 403, request("POST", path, body).Code)
	_, _, err := model.IssueParentSetupCode(response.Data.ID, response.Data.Version, root.Id)
	require.NoError(t, err)
	list := request("GET", "/api/root/parent/accounts", nil)
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), "Isolated A")
	assert.NotContains(t, list.Body.String(), "setup_digest")
	assert.NotContains(t, list.Body.String(), "password_hash")
	for _, endpoint := range []string{"accounts", "audit"} {
		url := "/api/root/parent/" + endpoint + "?parent_id="
		for _, bad := range []string{"abc", "-1", "9223372036854775808"} {
			assert.Equal(t, http.StatusBadRequest, request("GET", url+bad, nil).Code)
		}
		filtered := request("GET", url+strconv.Itoa(response.Data.ID), nil)
		require.Equal(t, http.StatusOK, filtered.Code)
		var rows struct {
			Data struct {
				Items []struct {
					ID       int `json:"id"`
					ParentID int `json:"parent_id"`
				} `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(filtered.Body.Bytes(), &rows))
		require.NotEmpty(t, rows.Data.Items)
		for _, item := range rows.Data.Items {
			if endpoint == "audit" {
				assert.Equal(t, response.Data.ID, item.ParentID)
			} else {
				assert.Equal(t, response.Data.ID, item.ID)
			}
		}
		empty := request("GET", url+strconv.Itoa(response.Data.ID+1), nil)
		require.Equal(t, http.StatusOK, empty.Code)
		assert.Contains(t, empty.Body.String(), `"total":0`)
	}
	require.NoError(t, model.DB.Model(root).Update("role", common.RoleAdminUser).Error)
	assert.Equal(t, http.StatusForbidden, request("GET", "/api/root/parent/accounts", nil).Code)
}

func TestParentAccountsListProjectionAndIsolation(t *testing.T) {
	t.Setenv("PARENT_CF_ACCOUNT_ID", "")
	t.Setenv("PARENT_CONSOLE_ORIGIN", "")
	engine, root := channelKeyTwoFactorFixture(t)
	require.NoError(t, model.DB.AutoMigrate(model.ParentAccessModels()...))
	require.NoError(t, model.DB.AutoMigrate(model.ParentLedgerModels()...))
	group := engine.Group("/api/root/parent", middleware.RootAuth(), ParentRootSession)
	group.GET("/accounts", ParentAccounts)
	browser := newChannelKeyTestBrowser(t, engine, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)

	// Create 3 accounts:
	// 1. No balance row, no password, funds_version=2 (must report funds_ready=false, available_quota="0")
	// 2. Large int64 balance (> 2^53), password set (must report funds_ready=true, exact decimal string)
	// 3. Positive balance, setup code issued but password unset (must report funds_ready=false, no digest leak)
	a1, err := model.CreateParentAccount(root.Id, model.ParentProfile{Name: "Zero Account", Email: "zero@example.test", MaxBatch: 100})
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(a1).Updates(map[string]any{"funds_version": 2, "password_hash": ""}).Error)

	a2, err := model.CreateParentAccount(root.Id, model.ParentProfile{Name: "Large Balance", Email: "large@example.test", MaxBatch: 100})
	require.NoError(t, err)
	hash, err := common.Password2Hash("secret-funds-pass")
	require.NoError(t, err)
	require.NoError(t, model.DB.Model(a2).Updates(map[string]any{"password_hash": hash, "funds_version": 1}).Error)
	require.NoError(t, model.DB.Create(&model.ParentBalance{ParentID: a2.ID, AvailableQuota: 9007199254740993}).Error)

	a3, err := model.CreateParentAccount(root.Id, model.ParentProfile{Name: "Setup Pending", Email: "setup@example.test", MaxBatch: 100})
	require.NoError(t, err)
	_, _, err = model.IssueParentSetupCode(a3.ID, a3.Version, root.Id)
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.ParentBalance{ParentID: a3.ID, AvailableQuota: 45000000}).Error)

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://new-api.test"+path, nil)
		req.Header.Set("New-Api-User", strconv.Itoa(root.Id))
		for _, cookie := range browser.cookies.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}

	type accountRow struct {
		ID             int    `json:"id"`
		Name           string `json:"name"`
		AvailableQuota string `json:"available_quota"`
		FundsReady     bool   `json:"funds_ready"`
	}
	type listResp struct {
		Success bool `json:"success"`
		Data    struct {
			Items []accountRow `json:"items"`
			Total int64        `json:"total"`
		} `json:"data"`
	}

	// Full list (ordered DESC by id)
	res := get("/api/root/parent/accounts?page=1&limit=25")
	require.Equal(t, http.StatusOK, res.Code)
	body := res.Body.String()
	assert.NotContains(t, body, "password_hash")
	assert.NotContains(t, body, "setup_digest")
	assert.NotContains(t, body, hash)
	var parsed listResp
	require.NoError(t, common.Unmarshal(res.Body.Bytes(), &parsed))
	require.True(t, parsed.Success)
	require.Equal(t, int64(3), parsed.Data.Total)
	require.Len(t, parsed.Data.Items, 3)

	byID := map[int]accountRow{}
	for _, item := range parsed.Data.Items {
		byID[item.ID] = item
	}
	assert.Equal(t, "0", byID[a1.ID].AvailableQuota)
	assert.False(t, byID[a1.ID].FundsReady)
	assert.Equal(t, "9007199254740993", byID[a2.ID].AvailableQuota)
	assert.True(t, byID[a2.ID].FundsReady)
	assert.Equal(t, "45000000", byID[a3.ID].AvailableQuota)
	assert.False(t, byID[a3.ID].FundsReady)

	// Single-account query by parent_id
	singleRes := get("/api/root/parent/accounts?parent_id=" + strconv.Itoa(a2.ID))
	require.Equal(t, http.StatusOK, singleRes.Code)
	var singleParsed listResp
	require.NoError(t, common.Unmarshal(singleRes.Body.Bytes(), &singleParsed))
	require.Len(t, singleParsed.Data.Items, 1)
	assert.Equal(t, "9007199254740993", singleParsed.Data.Items[0].AvailableQuota)
	assert.True(t, singleParsed.Data.Items[0].FundsReady)

	// Non-matching query returns empty array without touching balances
	emptyRes := get("/api/root/parent/accounts?q=nonexistent-name")
	require.Equal(t, http.StatusOK, emptyRes.Code)
	assert.Contains(t, emptyRes.Body.String(), `"items":[]`)

	// Balance read failure returns error instead of silently reporting 0
	require.NoError(t, model.DB.Migrator().DropTable(&model.ParentBalance{}))
	failRes := get("/api/root/parent/accounts")
	assert.Equal(t, http.StatusInternalServerError, failRes.Code)
	assert.NotContains(t, failRes.Body.String(), `"available_quota"`)

	// Regular admin is rejected
	require.NoError(t, model.DB.Model(root).Update("role", common.RoleAdminUser).Error)
	assert.Equal(t, http.StatusForbidden, get("/api/root/parent/accounts").Code)
}
