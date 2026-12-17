package controller

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func ParentTaskControl(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	body, err := middleware.VerifiedParentGatewayBody(c, 8<<10)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": "服务身份校验失败"})
		return
	}
	var input model.ParentTaskControlRequest
	if common.Unmarshal(body, &input) != nil || input.TaskID != c.GetHeader("X-Banana-Task-ID") {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": "任务请求不匹配"})
		return
	}
	var result *model.ParentTaskIdentity
	switch input.Action {
	case "result":
		result, err = model.RecordParentGrantResult(input)
	case "resolve", "register":
		result, err = model.ResolveParentTask(model.ParentGatewayKey(c.GetHeader("Authorization")), input)
	default:
		result, err = model.ChangeParentGrant(input.TaskID, input.Action)
	}
	if err != nil {
		if errors.Is(err, model.ErrManagedKeyExpired) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "code": model.ManagedKeyExpiredCode, "message": err.Error()})
			return
		}
		if model.IsParentGrantDenied(err) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "code": "grant_denied", "message": "当前凭据或任务授权无效"})
			return
		}
		common.SysError(fmt.Sprintf("task authorization %s failed: %v", input.Action, err))
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "暂时无法核验任务授权，请稍后重试"})
		return
	}
	common.ApiSuccess(c, result)
}
