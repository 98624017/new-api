package controller

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	parentRootAction   = regexp.MustCompile(`^/api/root/parent/[a-z-]{1,50}$`)
	parentActionDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func parentAccessFailure(c *gin.Context, err error) {
	var locked *model.ParentFundsLockedError
	if errors.As(err, &locked) {
		retryAfter := max(1, locked.Until-time.Now().Unix())
		unlock := time.Unix(locked.Until, 0).In(time.FixedZone("UTC+8", 8*60*60))
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"success": false,
			"message": "资金验证已锁定，请于北京时间 " + unlock.Format("01月02日 15:04:05") + " 后重试",
		})
		return
	}
	status, message := http.StatusInternalServerError, "管理操作暂不可用，请稍后重试"
	switch {
	case errors.Is(err, model.ErrParentAccessDenied):
		status, message = http.StatusUnauthorized, model.ErrParentAccessDenied.Error()
	case errors.Is(err, model.ErrParentFundsDenied):
		status, message = http.StatusForbidden, model.ErrParentFundsDenied.Error()
	case errors.Is(err, model.ErrParentRateLimited):
		status, message = http.StatusTooManyRequests, model.ErrParentRateLimited.Error()
	case errors.Is(err, model.ErrParentInvalid):
		status, message = http.StatusBadRequest, model.ErrParentInvalid.Error()
	case errors.Is(err, gorm.ErrRecordNotFound):
		status, message = http.StatusNotFound, "未找到相关记录"
	case errors.Is(err, model.ErrParentChanged):
		status, message = http.StatusConflict, model.ErrParentChanged.Error()
	case errors.Is(err, service.ErrParentSync):
		status, message = http.StatusBadGateway, service.ErrParentSync.Error()
	}
	c.AbortWithStatusJSON(status, gin.H{"success": false, "message": message})
}

func ParentSession(c *gin.Context) {
	p := c.MustGet("parent").(model.ParentPrincipal)
	a := c.MustGet("parent_account").(*model.ParentAccount)
	_, domain, _ := strings.Cut(a.Email, "@")
	common.ApiSuccess(c, gin.H{
		"parent_id": a.ID, "name": a.Name, "email": a.Email[:1] + "***@" + domain, "version": a.Version,
		"expires_at": p.ExpiresAt, "csrf": c.GetString("parent_csrf"), "funds_ready": a.PasswordHash != "",
		"funds_unlocked_until": p.FundsUnlockedUntil,
		"max_batch": a.MaxBatch, "funds_version": a.FundsVersion,
		"max_order_quota": strconv.FormatInt(a.MaxOrderQuota, 10), "daily_quota": strconv.FormatInt(a.DailyQuota, 10),
	})
}

func ParentLockFunds(c *gin.Context) {
	if err := model.LockParentFunds(c.MustGet("parent").(model.ParentPrincipal)); err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func ParentLogout(c *gin.Context) {
	if err := model.CloseParentSession(c.MustGet("parent").(model.ParentPrincipal)); err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func ParentPassword(c *gin.Context) {
	var req struct {
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if c.ShouldBindJSON(&req) != nil {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	if err := model.SetParentPassword(c.MustGet("parent").(model.ParentPrincipal), req.Code, req.Password); err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"funds_ready": true})
}

func ParentRootSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	user := requireSessionUser(c)
	if user == nil {
		c.Abort()
		return
	}
	if user.Role != common.RoleRootUser || user.ParentID != 0 {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "需要超级管理员权限"})
		return
	}
	c.Next()
}

func parentRootDenied(c *gin.Context) {
	if err := model.RecordParentAudit(model.DB, 0, c.GetInt("id"), "parent.root", c.FullPath(), "denied"); err != nil {
		parentAccessFailure(c, err)
		return
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "code": "VERIFICATION_INVALID", "message": "请重新进行安全验证"})
}

func parentRootProofFailure(c *gin.Context, err error) {
	if errors.Is(err, model.ErrParentAccessDenied) {
		parentRootDenied(c)
		return
	}
	logger.LogError(c, "parent root proof failed on "+c.FullPath()+": "+err.Error())
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "管理操作暂不可用，请稍后重试"})
}

func ParentRootAuthorize(c *gin.Context) {
	var req struct {
		Path   string `json:"path"`
		Digest string `json:"digest"`
	}
	if c.ShouldBindJSON(&req) != nil || !parentRootAction.MatchString(req.Path) || !parentActionDigest.MatchString(req.Digest) {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	session := sessions.Default(c)
	verifiedAt, ok := session.Get(SecureVerificationSessionKey).(int64)
	if !ok {
		parentRootDenied(c)
		return
	}
	sid, err := channelKeySessionID(c, true)
	if err != nil {
		parentAccessFailure(c, err)
		return
	}
	session.Delete(SecureVerificationSessionKey)
	session.Delete(secureVerificationMethodSessionKey)
	if err := session.Save(); err != nil {
		parentAccessFailure(c, err)
		return
	}
	proof, err := model.CreateParentRootProof(c.GetInt("id"), sid, req.Path, req.Digest, verifiedAt)
	if err != nil {
		parentRootProofFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"proof": proof})
}

func RequireParentRootAction(c *gin.Context) {
	if c.Request.Method == http.MethodGet {
		if err := model.RecordParentAudit(model.DB, 0, c.GetInt("id"), "parent.root.read", c.FullPath(), "allowed"); err != nil {
			parentAccessFailure(c, err)
			return
		}
		c.Next()
		return
	}
	sid, err := channelKeySessionID(c, false)
	if err != nil || c.Request.Method != http.MethodPost || c.Request.URL.RawQuery != "" {
		parentRootDenied(c)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	if err != nil {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	digest := hex.EncodeToString(common.Sha256Raw(body))
	if err := model.ConsumeParentRootProof(c.GetInt("id"), sid, c.FullPath(), digest, c.GetHeader("X-Parent-Proof")); err != nil {
		parentRootProofFailure(c, err)
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Next()
}
