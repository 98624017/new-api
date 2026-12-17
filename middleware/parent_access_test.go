package middleware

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
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParentAccessForwardAuthAndCSRF(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	before := model.DB
	t.Cleanup(func() { model.DB = before; assert.NoError(t, conn.Close()) })
	model.DB = db
	require.NoError(t, db.AutoMigrate(model.ParentAccessModels()...))
	secret := strings.Repeat("s", 32)
	t.Setenv("PARENT_SERVICE_SECRET", secret)
	t.Setenv("PARENT_SERVICE_ID", "portal")
	const origin = "https://partners.example.test"
	t.Setenv("PARENT_MANAGE_ORIGIN", origin)
	require.NoError(t, db.Create(&model.ParentEntrance{Origin: origin, Audience: "aud", ServiceID: "portal", Enabled: true, Version: 1}).Error)
	require.NoError(t, db.Create(&model.ParentAccount{ID: 1, Name: "A", Email: "a@example.com", Version: 1, EmailVersion: 1, BrandVersion: 1, BillingUserID: 4}).Error)
	engine := gin.New()
	handler := func(c *gin.Context) { c.String(http.StatusOK, c.GetString("parent_csrf")) }
	engine.GET("/api/parent/session", ParentAccess(), handler)
	engine.POST("/api/parent/check", ParentAccess(), handler)
	now := strconv.FormatInt(time.Now().Unix(), 10)
	otp := strconv.FormatInt(time.Now().Unix()-100, 10)
	identity := strings.Repeat("c", 64)
	session, csrf := "", ""
	do := func(method, path, nonce, content string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(content))
		fields := map[string]string{"Timestamp": now, "Nonce": nonce, "Verified-At": otp, "Origin": origin, "Identity": identity,
			"Audience": "aud", "Email": "a@example.com", "Session": session, "CSRF": csrf}
		for name, value := range fields {
			req.Header.Set("X-Parent-"+name, value)
		}
		sign := strings.Join([]string{"parent-v1", now, nonce, method, path, origin, "aud", "a@example.com", otp, identity, session, csrf, hex.EncodeToString(common.Sha256Raw(nil))}, "\n")
		req.Header.Set("X-Parent-Signature", common.HmacSha256(sign, secret))
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		return res
	}
	nonce := common.GetUUID()
	first := do("GET", "/api/parent/session", nonce, "")
	require.Equal(t, 200, first.Code)
	assert.Equal(t, 401, do("GET", "/api/parent/session", nonce, "").Code)
	session = first.Header().Get("X-Parent-Session")
	require.NotEmpty(t, session)
	assert.Equal(t, 401, do("POST", "/api/parent/check", common.GetUUID(), "").Code)
	csrf = first.Body.String()
	assert.Equal(t, 401, do("POST", "/api/parent/check", common.GetUUID(), "tampered").Code)
	identity = strings.Repeat("a", 64)
	assert.Equal(t, 200, do("POST", "/api/parent/check", common.GetUUID(), "").Code)
	assert.Equal(t, 200, do("GET", "/api/parent/session", common.GetUUID(), "").Code)
	for _, configured := range []string{"", "https://other.example.test", origin + "/"} {
		t.Setenv("PARENT_MANAGE_ORIGIN", configured)
		assert.Equal(t, 401, do("GET", "/api/parent/session", common.GetUUID(), "").Code)
	}
	t.Setenv("PARENT_MANAGE_ORIGIN", origin)
	require.NoError(t, db.Model(&model.ParentEntrance{}).Where("origin = ?", origin).Update("enabled", false).Error)
	assert.Equal(t, 401, do("POST", "/api/parent/check", common.GetUUID(), "").Code)
}
