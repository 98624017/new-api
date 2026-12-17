package controller

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	channelKeySessionKey        = "channel_key_login_nonce"
	channelKeyPasskeySessionKey = "channel_key_passkey_session"
)

func rotateChannelKeySession(session sessions.Session) (string, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(nonce[:])
	session.Set(channelKeySessionKey, id)
	return id, nil
}

// Existing signed-in browsers receive a nonce when starting an authenticated
// verification. The caller persists the session before consuming a factor.
func channelKeySessionID(c *gin.Context, allowCreate bool) (string, error) {
	session := sessions.Default(c)
	if id, ok := session.Get(channelKeySessionKey).(string); ok && id != "" {
		return id, nil
	}
	if !allowCreate {
		return "", model.ErrChannelKeyProofInvalid
	}
	return rotateChannelKeySession(session)
}

func requireChannelKeyRoot(c *gin.Context, user *model.User) bool {
	if user.Role != common.RoleRootUser || c.GetInt("role") != common.RoleRootUser ||
		sessions.Default(c).Get("role") != common.RoleRootUser {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "需要超级管理员权限"})
		return false
	}
	return true
}

func sendChannelKeyProof(c *gin.Context, channelID int, method, proof string, err error) {
	if err != nil {
		channelKeyVerificationError(c, err)
		return
	}
	recordManageAudit(c, "channel.key_verification", map[string]any{"id": channelID, "method": method})
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"proof": proof})
}

func channelKeyVerificationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrChannelKeyCodeInvalid):
		common.ApiErrorMsg(c, "验证失败，请检查验证码")
	case errors.Is(err, model.ErrChannelKeyProofInvalid):
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "VERIFICATION_INVALID", "message": "安全验证已失效，请重新验证"})
	case errors.Is(err, model.ErrChannelKeyFactorUsed):
		c.JSON(http.StatusForbidden, gin.H{"success": false, "code": "VERIFICATION_INVALID", "message": "此验证码已使用，请使用新的验证码"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "安全验证暂不可用，请稍后重试"})
	}
}

func passkeyVerificationTarget(c *gin.Context, user *model.User) (int, bool) {
	values, present := c.Request.URL.Query()["channel_id"]
	if !present {
		return 0, true
	}
	if len(values) == 1 {
		if id, err := strconv.Atoi(values[0]); err == nil && id > 0 {
			return id, requireChannelKeyRoot(c, user)
		}
	}
	common.ApiErrorMsg(c, "渠道 ID 必须是正整数")
	return 0, false
}
