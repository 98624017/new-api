package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const parentTaskMaxWindow = 30
const defaultParentTaskRateLimit = 512

var errGatewayAuth = errors.New("invalid task service authorization")

func ParentTaskRateLimit() gin.HandlerFunc {
	limit := common.GetEnvOrDefault("NEWAPI_TASK_RATE_LIMIT", defaultParentTaskRateLimit)
	if limit <= 0 {
		limit = defaultParentTaskRateLimit
	}
	return rateLimitFactory(limit, 1, "ParentTask:")
}

// 授权摘要和请求内容共同签名。派发以主库原单一次性消费，控制操作按原任务状态幂等。
func VerifiedParentGatewayBody(c *gin.Context, limit int64) ([]byte, error) {
	secret := strings.TrimSpace(os.Getenv("NEWAPI_TASK_SECRET"))
	at := c.GetHeader("X-Banana-Auth-Time")
	timestamp, err := strconv.ParseInt(at, 10, 64)
	now := common.GetTimestamp()
	if len(secret) < 32 || err != nil || timestamp < now-parentTaskMaxWindow || timestamp > now+parentTaskMaxWindow ||
		c.Request.Method != http.MethodPost || c.Request.ContentLength > limit {
		return nil, errGatewayAuth
	}
	signature, err := hex.DecodeString(c.GetHeader("X-Banana-Signature"))
	if err != nil || len(signature) != sha256.Size {
		return nil, errGatewayAuth
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		return nil, errGatewayAuth
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "v1\n%s\n%s\n%s\n%s\n%x\n%x", at, c.Request.Method, c.Request.URL.RequestURI(), c.GetHeader("X-Banana-Task-ID"),
		sha256.Sum256([]byte(c.GetHeader("Authorization"))), sha256.Sum256(body))
	if !hmac.Equal(mac.Sum(nil), signature) {
		return nil, errGatewayAuth
	}
	return body, nil
}

func resolveRelayToken(c *gin.Context, key string) (*model.Token, error) {
	if c.GetHeader("X-Banana-Signature") == "" {
		t, err := model.ValidateUserToken(key)
		if err != nil && !(t != nil && t.ParentID > 0 && errors.Is(err, model.ErrTokenInvalid)) {
			return t, err
		}
		if t.ParentID != 0 {
			if c.GetHeader("X-Banana-Task-ID") != "" || c.GetHeader("X-Banana-Async-Source") != "" {
				return nil, errGatewayAuth
			}
			if err := model.CheckManagedToken(t); err != nil {
				if errors.Is(err, model.ErrManagedKeyExpired) {
					return nil, err
				}
				if model.IsParentGrantDenied(err) {
					return nil, errGatewayAuth
				}
				return t, fmt.Errorf("%w: %v", model.ErrDatabase, err)
			}
			if err != nil && !managedReadRoute(c) {
				return nil, err
			}
		}
		return t, nil
	}
	if c.GetHeader("Authorization") != "Bearer parentgrant" || c.ContentType() != "application/json" {
		return nil, errGatewayAuth
	}
	body, err := VerifiedParentGatewayBody(c, 3<<20)
	if err != nil {
		return nil, err
	}
	id := c.GetHeader("X-Banana-Task-ID")
	path := c.Request.URL.Path
	requestedModel := strings.TrimSuffix(strings.TrimPrefix(path, "/v1beta/models/"), ":generateContent")
	if path == "/v1/images/generations" {
		var image struct {
			Model string `json:"model"`
		}
		if common.Unmarshal(body, &image) != nil || image.Model == "" {
			return nil, errGatewayAuth
		}
		requestedModel = strings.TrimSpace(image.Model)
	}
	token, err := model.ParentDispatchToken(id, path, c.Request.URL.RawQuery, fmt.Sprintf("%x", sha256.Sum256(body)), requestedModel)
	if err != nil {
		if errors.Is(err, model.ErrParentGrantExpired) {
			return nil, err
		}
		if !model.IsParentGrantDenied(err) {
			return nil, fmt.Errorf("%w: %v", model.ErrDatabase, err)
		}
		return nil, errGatewayAuth
	}
	c.Set(common.KeyRequestBody, body)
	common.SetContextKey(c, constant.ContextKeyManagedGrantID, id)
	// 服务签名仅供本层使用，不能进入上游透传的头。
	for _, name := range []string{"X-Banana-Signature", "X-Banana-Auth-Time", "X-Banana-Task-ID", "X-Banana-Async-Source"} {
		c.Request.Header.Del(name)
	}
	return token, nil
}

func billingReadRoute(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet {
		return false
	}
	switch c.FullPath() {
	case "/v1/dashboard/billing/subscription", "/dashboard/billing/subscription",
		"/v1/dashboard/billing/usage", "/dashboard/billing/usage":
		return true
	}
	return false
}

// 只读额度和视频结果在余额耗尽后仍可查询，不能用 URL 前缀放宽生成权限。
func managedReadRoute(c *gin.Context) bool {
	if billingReadRoute(c) {
		return true
	}
	if c.Request.Method != http.MethodGet {
		return false
	}
	switch c.FullPath() {
	case "/v1/videos/:task_id", "/v1/videos/:task_id/content", "/v1/video/generations/:task_id",
		"/kling/v1/videos/text2video/:task_id", "/kling/v1/videos/image2video/:task_id":
		return true
	}
	return false
}
