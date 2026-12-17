package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var taskControlTestClient atomic.Uint32

func TestParentPersonalRotationRetired(t *testing.T) {
	engine := gin.New()
	registerParentRoutes(engine.Group("/api"))
	for _, path := range []string{"/api/token/rotation/prepare", "/api/token/rotation/confirm", "/api/token/rotation/result", "/api/root/parent/holder-proof"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
	}
}

func TestParentTaskControlDoesNotSharePublicRateLimit(t *testing.T) {
	mode := gin.Mode()
	gin.SetMode(gin.TestMode)
	oldRedis, oldEnabled := common.RedisEnabled, common.GlobalApiRateLimitEnable
	oldLimit, oldWindow := common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration
	t.Cleanup(func() {
		gin.SetMode(mode)
		common.RedisEnabled, common.GlobalApiRateLimitEnable = oldRedis, oldEnabled
		common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = oldLimit, oldWindow
	})
	common.RedisEnabled, common.GlobalApiRateLimitEnable = false, true
	common.GlobalApiRateLimitNum, common.GlobalApiRateLimitDuration = 1, 180
	t.Setenv("NEWAPI_TASK_RATE_LIMIT", "2")
	engine := gin.New()
	SetApiRouter(engine)
	remote := fmt.Sprintf("[2001:db8::%x]:12345", taskControlTestClient.Add(1))
	call := func(method, path string) int {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusOK, call("GET", "/api/notice"))
	require.Equal(t, http.StatusTooManyRequests, call("GET", "/api/notice"))
	// 公网额度已用尽，内部接口仍独立验签，且仍受自己的限流保护。
	assert.Equal(t, http.StatusUnauthorized, call("POST", "/api/internal/parent-task"))
	assert.Equal(t, http.StatusUnauthorized, call("POST", "/api/internal/parent-task"))
	// 计数以整秒为单位，跨秒时允许下一个窗口的两次请求。
	for range 3 {
		if code := call("POST", "/api/internal/parent-task"); code == http.StatusTooManyRequests {
			return
		} else {
			require.Equal(t, http.StatusUnauthorized, code)
		}
	}
	assert.Fail(t, "control API was not rate limited")
}
