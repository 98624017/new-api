package controller

import (
	"bytes"
	"encoding/base64"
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
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParentRootKeyActionsVerifySelectedAccountAndOperation(t *testing.T) {
	engine, root := channelKeyTwoFactorFixture(t)
	t.Setenv("PARENT_DELIVERY_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("d", 32))))
	require.NoError(t, model.DB.AutoMigrate(model.ParentAccessModels()...))
	require.NoError(t, model.DB.AutoMigrate(model.ParentLedgerModels()...))
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
	account, err := model.CreateParentAccount(root.Id, model.ParentProfile{Name: "test", Email: "test@example.test", MaxBatch: 10})
	require.NoError(t, err)
	require.NoError(t, model.AdjustParentBalance(root.Id, model.ParentAdjustment{ParentID: account.ID, Action: "deposit", Reference: common.GetUUID(), Reason: "test", Points: "120", RateVersion: model.ParentRateVersion()}))
	const prefix = "/api/root/parent/"
	group := engine.Group("/api/root/parent", middleware.RootAuth(), ParentRootSession)
	group.POST("/authorize", ParentRootAuthorize)
	group.POST("/order-prepare", ParentRootPrepare)
	group.Use(RequireParentRootAction)
	group.POST("/order-commit", ParentRootCommit)
	group.POST("/key-copy", ParentRootCopyKey)
	group.GET("/order", ParentRootOrder)
	verifiedAt := time.Now().Unix() - 20
	engine.POST("/verified", func(c *gin.Context) {
		verifiedAt++
		session := sessions.Default(c)
		session.Set(SecureVerificationSessionKey, verifiedAt)
		require.NoError(t, session.Save())
		common.ApiSuccess(c, nil)
	})
	browser := newChannelKeyTestBrowser(t, engine, root.Id)
	require.True(t, browser.post("/old-login", nil, "").Success)
	request := func(method, path string, body gin.H, proof string) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "https://new-api.test"+prefix+path, bytes.NewReader(raw))
		req.Header.Set("New-Api-User", strconv.Itoa(root.Id))
		req.Header.Set("X-Parent-Proof", proof)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Content-Type", "application/json")
		for _, cookie := range browser.cookies.Cookies(req.URL) {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		browser.cookies.SetCookies(req.URL, out.Result().Cookies())
		assert.Contains(t, out.Header().Get("Cache-Control"), "no-store")
		return out
	}
	verify := func(action string, body gin.H) string {
		t.Helper()
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		require.True(t, browser.post("/verified", nil, "").Success)
		auth := browser.post(prefix+"authorize", gin.H{"path": prefix + action, "digest": hex.EncodeToString(common.Sha256Raw(raw))}, "")
		require.True(t, auth.Success)
		require.NotEmpty(t, auth.Data.Proof)
		return auth.Data.Proof
	}
	draft := gin.H{"parent_id": account.ID, "version": account.Version, "request_id": common.GetUUID(), "rate_version": model.ParentRateVersion(), "action": "issue_key", "items": []gin.H{{"points": "60", "note": "recipient"}}}
	out := request("POST", "order-prepare", draft, "")
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	var response struct {
		Data model.ParentOrder `json:"data"`
	}
	require.NoError(t, common.Unmarshal(out.Body.Bytes(), &response))
	require.Equal(t, "prepared", response.Data.Status)
	var balance model.ParentBalance
	require.NoError(t, model.DB.First(&balance, account.ID).Error)
	assert.Equal(t, int64(1000000), balance.AvailableQuota)
	commit := gin.H{"parent_id": account.ID, "version": account.Version, "order_id": response.Data.OrderID}
	assert.Equal(t, http.StatusForbidden, request("POST", "order-commit", commit, "").Code)
	proof := verify("order-commit", commit)
	assert.Equal(t, http.StatusForbidden, request("POST", "key-copy", commit, proof).Code)
	out = request("POST", "order-commit", commit, proof)
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	require.NoError(t, common.Unmarshal(out.Body.Bytes(), &response))
	require.Equal(t, "posted", response.Data.Status)
	require.Equal(t, "root", response.Data.ActorType)
	require.Len(t, response.Data.Items, 1)
	item := response.Data.Items[0]
	var key model.Token
	require.NoError(t, model.DB.First(&key, item.TokenID).Error)
	assert.NotContains(t, out.Body.String(), key.Key)
	assert.Equal(t, http.StatusForbidden, request("POST", "order-commit", commit, proof).Code)
	read := request("GET", "order?parent_id="+strconv.Itoa(account.ID)+"&order_id="+response.Data.OrderID, nil, "")
	require.Equal(t, http.StatusOK, read.Code)
	assert.NotContains(t, read.Body.String(), key.Key)
	target := gin.H{"parent_id": account.ID, "version": account.Version, "token_id": item.TokenID, "config_version": item.ConfigVersion}
	proof = verify("key-copy", target)
	out = request("POST", "key-copy", target, proof)
	require.Equal(t, http.StatusOK, out.Code)
	assert.Contains(t, out.Body.String(), "sk-"+key.Key)
	assert.Equal(t, http.StatusForbidden, request("POST", "key-copy", target, proof).Code)
	proof = verify("key-copy", target)
	require.NoError(t, model.DB.Model(account).Update("frozen", true).Error)
	out = request("POST", "key-copy", target, proof)
	assert.Equal(t, http.StatusForbidden, out.Code)
	assert.NotContains(t, out.Body.String(), key.Key)
}
