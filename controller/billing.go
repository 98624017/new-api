package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func billingToken(c *gin.Context, managed bool) (*model.Token, int64, error) {
	id := c.GetInt("token_id")
	if !managed {
		token, err := model.GetTokenById(id)
		return token, 0, err
	}
	c.Header("Cache-Control", "no-store")
	token, held, err := model.GetManagedBillingToken(id)
	if err == nil {
		if token.Key != c.GetString("token_key") || token.ParentID <= 0 {
			return nil, 0, model.ErrParentAsset
		}
		err = model.CheckManagedToken(token)
	}
	if model.IsParentGrantDenied(err) {
		return nil, 0, model.ErrParentAsset
	}
	return token, held, err
}

func billingQueryError(c *gin.Context, err error, kind string) {
	status, message := http.StatusOK, err.Error()
	if common.GetContextKeyBool(c, constant.ContextKeyManagedToken) && !errors.Is(err, model.ErrParentAsset) {
		logger.LogError(c, "managed billing query failed: "+err.Error())
		status, message = http.StatusServiceUnavailable, common.TranslateMessage(c, i18n.MsgDatabaseError)
	}
	c.JSON(status, gin.H{"error": types.OpenAIError{Message: message, Type: kind}})
}

func GetSubscription(c *gin.Context) {
	var remainQuota int
	var usedQuota int
	var err error
	var token *model.Token
	var expiredTime int64
	var heldQuota int64
	managed := common.GetContextKeyBool(c, constant.ContextKeyManagedToken)
	if common.DisplayTokenStatEnabled || managed {
		token, heldQuota, err = billingToken(c, managed)
		if err == nil {
			expiredTime = token.ExpiredTime
			remainQuota = token.RemainQuota
			usedQuota = token.UsedQuota
		}
	} else {
		userId := c.GetInt("id")
		remainQuota, err = model.GetUserQuota(userId, false)
		if err == nil {
			usedQuota, err = model.GetUserUsedQuota(userId)
		}
	}
	if expiredTime <= 0 {
		expiredTime = 0
	}
	if err != nil {
		billingQueryError(c, err, "upstream_error")
		return
	}
	amount := float64(remainQuota) + float64(usedQuota)
	// OpenAI 兼容接口中的 *_USD 字段含义保持“额度单位”对应值：
	// 我们将其解释为以“站点展示类型”为准：
	// - USD: 直接除以 QuotaPerUnit
	// - CNY: 先转 USD 再乘汇率
	// - TOKENS: 直接使用 tokens 数量
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		amount = amount / common.QuotaPerUnit * operation_setting.USDExchangeRate
	case operation_setting.QuotaDisplayTypeTokens:
		// amount 保持 tokens 数值
	default:
		amount = amount / common.QuotaPerUnit
	}
	if token != nil && token.UnlimitedQuota {
		amount = 100000000
	}
	subscription := OpenAISubscriptionResponse{
		Object:             "billing_subscription",
		HasPaymentMethod:   true,
		SoftLimitUSD:       amount,
		HardLimitUSD:       amount,
		SystemHardLimitUSD: amount,
		AccessUntil:        expiredTime,
	}
	if managed {
		// 兼容字段继续与旧 usage 配套。个人看板直接读取同一时点的三项整数。
		c.JSON(200, struct {
			OpenAISubscriptionResponse
			Managed       bool   `json:"managed"`
			RemainQuota   string `json:"remain_quota"`
			UsedQuota     string `json:"used_quota"`
			HeldQuota     string `json:"held_quota"`
			QuotaPerUnit  string `json:"quota_per_unit"`
			PointsPerUnit int    `json:"points_per_unit"`
		}{
			OpenAISubscriptionResponse: subscription, Managed: true,
			RemainQuota: strconv.Itoa(remainQuota), UsedQuota: strconv.FormatInt(max(0, int64(usedQuota)-heldQuota), 10),
			HeldQuota: strconv.FormatInt(heldQuota, 10), QuotaPerUnit: model.ParentRateVersion(), PointsPerUnit: model.ParentPointsPerUnit,
		})
		return
	}
	c.JSON(200, subscription)
	return
}

func GetUsage(c *gin.Context) {
	var quota int
	var err error
	var token *model.Token
	managed := common.GetContextKeyBool(c, constant.ContextKeyManagedToken)
	if common.DisplayTokenStatEnabled || managed {
		token, _, err = billingToken(c, managed)
		if err == nil {
			quota = token.UsedQuota
		}
	} else {
		userId := c.GetInt("id")
		quota, err = model.GetUserUsedQuota(userId)
	}
	if err != nil {
		billingQueryError(c, err, "new_api_error")
		return
	}
	amount := float64(quota)
	switch operation_setting.GetQuotaDisplayType() {
	case operation_setting.QuotaDisplayTypeCNY:
		amount = amount / common.QuotaPerUnit * operation_setting.USDExchangeRate
	case operation_setting.QuotaDisplayTypeTokens:
		// tokens 保持原值
	default:
		amount = amount / common.QuotaPerUnit
	}
	usage := OpenAIUsageResponse{
		Object:     "list",
		TotalUsage: amount * 100,
	}
	c.JSON(200, usage)
	return
}
