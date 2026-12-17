package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	// SecureVerificationSessionKey means the user has fully passed secure verification.
	SecureVerificationSessionKey       = "secure_verified_at"
	secureVerificationMethodSessionKey = "secure_verified_method"
	secureVerificationMethod2FA        = "2fa"
	secureVerificationMethodPasskey    = "passkey"
	// PasskeyReadySessionKey means WebAuthn finished and /api/verify can finalize step-up verification.
	PasskeyReadySessionKey = "secure_passkey_ready_at"
	// SecureVerificationTimeout 验证有效期（秒）
	SecureVerificationTimeout = 300 // 5分钟
	// PasskeyReadyTimeout passkey ready 标记有效期（秒）
	PasskeyReadyTimeout = 60
)

type UniversalVerifyRequest struct {
	Method    string          `json:"method"` // "2fa" 或 "passkey"
	Code      string          `json:"code,omitempty"`
	ChannelID json.RawMessage `json:"channel_id,omitempty"`
}

type VerificationStatusResponse struct {
	Verified  bool  `json:"verified"`
	ExpiresAt int64 `json:"expires_at,omitempty"`
}

// UniversalVerify records profile verification or issues a channel-specific 2FA proof.
func UniversalVerify(c *gin.Context) {
	user := requireSessionUser(c)
	if user == nil {
		return
	}

	var req UniversalVerifyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "验证请求格式无效")
		return
	}
	var channelID int
	if req.ChannelID != nil {
		if err := common.Unmarshal(req.ChannelID, &channelID); err != nil || channelID <= 0 {
			common.ApiErrorMsg(c, "渠道 ID 必须是正整数")
			return
		}
		if !requireChannelKeyRoot(c, user) {
			return
		}
		if req.Method != secureVerificationMethod2FA {
			common.ApiErrorMsg(c, "请通过该渠道的 Passkey 验证或输入验证码")
			return
		}
	}

	switch req.Method {
	case secureVerificationMethod2FA:
		twoFA, err := model.GetTwoFAByUserId(user.Id)
		if err != nil {
			common.ApiErrorMsg(c, "无法读取安全验证设置")
			return
		}
		if twoFA == nil || !twoFA.IsEnabled || twoFA.Secret == "" {
			common.ApiError(c, fmt.Errorf("用户未启用2FA"))
			return
		}
		if req.Code == "" {
			common.ApiError(c, fmt.Errorf("验证码不能为空"))
			return
		}
		if channelID != 0 {
			sessionID, err := channelKeySessionID(c, true)
			if err == nil {
				err = sessions.Default(c).Save()
			}
			if err != nil {
				channelKeyVerificationError(c, err)
				return
			}
			proof, err := twoFA.VerifyChannelKeyCode(channelID, sessionID, req.Code)
			sendChannelKeyProof(c, channelID, secureVerificationMethod2FA, proof, err)
			return
		}
		if !validProfileTwoFactorCode(twoFA, req.Code) {
			common.ApiErrorMsg(c, "验证失败，请检查验证码")
			return
		}
	case secureVerificationMethodPasskey:
		if _, err := model.GetPasskeyByUserID(user.Id); err != nil {
			if errors.Is(err, model.ErrPasskeyNotFound) {
				common.ApiErrorMsg(c, "用户未启用Passkey")
			} else {
				common.ApiError(c, err)
			}
			return
		}
		verified, err := consumePasskeyReady(c)
		if err != nil {
			common.ApiError(c, fmt.Errorf("Passkey 验证状态异常: %v", err))
			return
		}
		if !verified {
			common.ApiError(c, fmt.Errorf("请先完成 Passkey 验证"))
			return
		}
	default:
		common.ApiErrorMsg(c, "不支持的验证方式")
		return
	}

	now, err := setSecureVerificationSession(c, req.Method)
	if err != nil {
		common.ApiError(c, fmt.Errorf("保存验证状态失败: %v", err))
		return
	}

	// 记录日志
	model.RecordLog(user.Id, model.LogTypeSystem, fmt.Sprintf("通用安全验证成功 (验证方式: %s)", req.Method))

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "验证成功",
		"data": gin.H{
			"verified":   true,
			"expires_at": now + SecureVerificationTimeout,
		},
	})
}

func validProfileTwoFactorCode(twoFA *model.TwoFA, code string) bool {
	if cleanCode, err := common.ValidateNumericCode(code); err == nil {
		valid, err := twoFA.ValidateTOTPAndUpdateUsage(cleanCode)
		return err == nil && valid
	}
	valid, err := twoFA.ValidateBackupCodeAndUpdateUsage(code)
	return err == nil && valid
}

func setSecureVerificationSession(c *gin.Context, method string) (int64, error) {
	session := sessions.Default(c)
	session.Delete(PasskeyReadySessionKey)
	now := time.Now().Unix()
	session.Set(SecureVerificationSessionKey, now)
	session.Set(secureVerificationMethodSessionKey, method)
	if err := session.Save(); err != nil {
		return 0, err
	}
	return now, nil
}

func consumePasskeyReady(c *gin.Context) (bool, error) {
	session := sessions.Default(c)
	readyAtRaw := session.Get(PasskeyReadySessionKey)
	if readyAtRaw == nil {
		return false, nil
	}

	readyAt, ok := readyAtRaw.(int64)
	if !ok {
		session.Delete(PasskeyReadySessionKey)
		_ = session.Save()
		return false, fmt.Errorf("无效的 Passkey 验证状态")
	}
	session.Delete(PasskeyReadySessionKey)
	if err := session.Save(); err != nil {
		return false, err
	}
	// Expired ready markers cannot be reused.
	if time.Now().Unix()-readyAt >= PasskeyReadyTimeout {
		return false, nil
	}
	return true, nil
}
