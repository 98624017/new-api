package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	ParentPointsPerUnit         = 60
	parentPointScale            = 1000
	parentMilliPointsPerUnit    = ParentPointsPerUnit * parentPointScale
	parentMinFundingMilliPoints = 10 // 0.01 积分
	// 个人看板和桌面客户端目前只支持这一版新发放折算。
	parentClientRateVersion  = "500000"
	parentDayOffset          = 8 * 3600
	parentDaySeconds         = 24 * 3600
	parentOrderWindow        = 10 * time.Minute
	parentFirstExtractWindow = 10 * time.Minute
	parentDeliveryWindow     = 24 * time.Hour
	parentMaxLegacyQuota     = 1<<53 - 1
)

var (
	ErrParentAsset           = errors.New("该资产不可用或已更改，请刷新后核对")
	ErrParentKeyUsed         = errors.New("该 Key 已使用、使用记录不完整或包含外部入账，无法自助回收。如需退费请先停用并联系平台核账")
	ErrParentWalletShortfall = errors.New("共享钱包余额不足，无法全额回收该 Key，余额未退回。请联系平台核账")
	ErrParentOrder           = errors.New("订单无效或已关闭，请核对原单")
	ErrParentAmount          = errors.New("请检查面额、数量和额度上限")
	ErrParentShortfall       = errors.New("可用额度不足，请刷新余额")

	ErrParentBlocked  = errors.New("账务正在核对，暂不能操作")
	ErrParentDelivery = errors.New("凭据已失效或暂时无法交付，请查询原单")
	ErrParentRate     = errors.New("积分换算已更改，请刷新后重新核对")
	ErrParentRequest  = errors.New("请求内容有误，请核对填写的资料")
	parentReference   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	parentPointText   = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})(\.[0-9]{1,3})?$`)
)

type ParentBalance struct {
	ParentID       int    `gorm:"primaryKey;autoIncrement:false" json:"parent_id"`
	AvailableQuota int64  `json:"available_quota,string"`
	PendingQuota   int64  `json:"pending_quota,string"`
	HeldQuota      int64  `json:"held_quota,string" gorm:"-"`
	Day            string `json:"-" gorm:"size:10"`
	IssuedToday    int64  `json:"-"`
	Blocked        bool   `json:"blocked"`
	CheckedAt      int64  `json:"checked_at"`
}

// 新账单中所有金额均为原始 quota。请求面额保留原字符串以核对逐份舍入。
type ParentOrder struct {
	ID                int               `json:"id"`
	ActorType         string            `json:"actor_type" gorm:"size:16"`
	ActorID           int               `json:"actor_id"`
	ParentID          int               `json:"parent_id" gorm:"uniqueIndex:parent_request;index"`
	RequestID         string            `json:"request_id" gorm:"size:64;uniqueIndex:parent_request"`
	OrderID           string            `json:"order_id" gorm:"size:64;uniqueIndex"`
	Digest            string            `json:"-" gorm:"size:64"`
	Intent            string            `json:"-" gorm:"size:64"`
	Version           int               `json:"-"`
	FundsVersion      int               `json:"-"`
	SessionID         string            `json:"-" gorm:"size:128"`
	Action            string            `json:"action" gorm:"size:24"`
	Force             bool              `json:"force"`
	Status            string            `json:"status" gorm:"size:16;index"`
	Count             int               `json:"count"`
	ExcludedCount     int               `json:"excluded_count"`
	Note              string            `json:"note" gorm:"size:96"`
	TotalQuota        int64             `json:"total_quota,string"`
	AvailableBefore   int64             `json:"available_before,string"`
	AvailableAfter    int64             `json:"available_after,string"`
	RateVersion       string            `json:"rate_version" gorm:"size:32"`
	CreatedAt         int64             `json:"created_at"`
	ExpiresAt         int64             `json:"expires_at" gorm:"index"`
	PostedAt          int64             `json:"posted_at"`
	FirstExtractUntil int64             `json:"first_extract_until" gorm:"-"`
	Items             []ParentOrderItem `json:"items,omitempty" gorm:"-"`
}

type ParentOrderItem struct {
	ID                int      `json:"id"`
	OrderID           string   `json:"order_id" gorm:"size:64;index"`
	TokenID           int      `json:"token_id" gorm:"index"`
	CodeID            int      `json:"code_id" gorm:"index"`
	CredentialVersion int      `json:"-"`
	ConfigVersion     string   `json:"config_version,omitempty" gorm:"size:64"`
	Note              string   `json:"note" gorm:"size:160"`
	GroupName         string   `json:"group" gorm:"size:64"`
	Points            string   `json:"points" gorm:"size:20"`
	LowPoints         string   `json:"low_points" gorm:"size:20"`
	Quota             int64    `json:"quota,string"`
	RemainQuota       int64    `json:"remain_quota,string"`
	Mask              string   `json:"mask" gorm:"size:32"`
	ExpiresAt         int64    `json:"expires_at"`
	ModelLimits       string   `json:"-" gorm:"type:text"`
	Models            []string `json:"models" gorm:"-"`
	ExtractedAt       int64    `json:"extracted_at"`
	DeliveryUntil     int64    `json:"delivery_until"`
	Status            string   `json:"status" gorm:"size:16"`
}

type ParentDelivery struct {
	ItemID     int    `gorm:"primaryKey;autoIncrement:false"`
	TokenID    int    `gorm:"index"`
	CodeID     int    `gorm:"index"`
	ExpiresAt  int64  `gorm:"index"`
	Ciphertext []byte `json:"-"`
}

type ParentEntry struct {
	ID             int    `json:"id"`
	ParentID       int    `json:"parent_id" gorm:"index"`
	ActorType      string `json:"actor_type" gorm:"size:16"`
	ActorID        int    `json:"actor_id"`
	OrderID        string `json:"order_id" gorm:"size:128;index"`
	Action         string `json:"action" gorm:"size:24"`
	TokenID        int    `json:"token_id" gorm:"index"`
	CodeID         int    `json:"code_id"`
	Quota          int64  `json:"quota,string"`
	AvailableQuota int64  `json:"available_quota,string"`
	AvailableDelta int64  `json:"available_delta,string"`
	Note           string `json:"note" gorm:"size:160"`
	CreatedAt      int64  `json:"created_at" gorm:"index"`
}

type ParentReceipt struct {
	ID        int
	Reference string `gorm:"size:64;uniqueIndex"`
	Digest    string `gorm:"size:64"`
	Action    string `gorm:"size:24"`
	ParentID  int
	ActorID   int
	CreatedAt int64
}

type ParentRedemptionAttempt struct {
	ID        int
	AttemptID string `gorm:"size:64;uniqueIndex"`
	CodeID    int    `gorm:"uniqueIndex"`
	TokenID   int    `gorm:"index"`
	Version   int
	Quota     int64
	CreatedAt int64
}

func ParentLedgerModels() []interface{} {
	return []interface{}{&ParentBalance{}, &ParentOrder{}, &ParentOrderItem{}, &ParentDelivery{}, &ParentEntry{}, &ParentReceipt{}, &ParentRedemptionAttempt{}}
}

func parentDigest(v any) (string, error) {
	raw, err := common.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func parentDB() *gorm.DB {
	// 原生 Token 和兑换码查询含凭据，失败时也不能记录带实参的 SQL。
	return DB.Session(&gorm.Session{Logger: logger.Discard})
}

// 驱动错误原文可能带有兑换码、命中唯一约束的值或 SQL 参数。
func parentFailureKind(err error) string {
	var state interface{ SQLState() string }
	var code interface{ Code() int }
	switch {
	case errors.As(err, &state):
		return fmt.Sprintf("存储异常 %T SQLSTATE=%s", err, state.SQLState())
	case errors.As(err, &code):
		return fmt.Sprintf("存储异常 %T code=%d", err, code.Code())
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "记录不存在"
	case errors.Is(err, ErrParentAmount):
		return "额度异常"
	case errors.Is(err, ErrParentBlocked):
		return "发放账不符"
	case errors.Is(err, ErrParentAsset):
		return "资产不可用"
	case errors.Is(err, ErrTaskTokenQuota):
		return "Key 额度或归属校验失败"
	case errors.Is(err, ErrTaskFundingQuota):
		return "资金方额度校验失败"
	default:
		return fmt.Sprintf("存储或业务异常 %T", err)
	}
}

func ParentRateVersion() string {
	unit := common.QuotaPerUnit
	if unit <= 0 || unit > parentMaxLegacyQuota || math.Trunc(unit) != unit {
		return ""
	}
	return strconv.FormatInt(int64(unit), 10)
}

// 日限额与净消费均以 UTC+8 自然日为准。
func parentDay(timestamp int64) int64 {
	return (timestamp + parentDayOffset) / parentDaySeconds
}

func quoteParentPoints(points, rate string) (int64, error) {
	return quoteParentAmount(points, rate, parentMinFundingMilliPoints)
}

// 面额和提醒字段最多 20 字符。先拆整数和小数，避免把历史整数整体乘千。
func quoteParentAmount(points, rate string, minMilliPoints int64) (int64, error) {
	if len(points) > 20 || !parentPointText.MatchString(points) {
		return 0, ErrParentAmount
	}
	integer, decimal, _ := strings.Cut(points, ".")
	n, err := strconv.ParseInt(integer, 10, 64)
	if err != nil {
		return 0, ErrParentAmount
	}
	milli, err := strconv.ParseInt((decimal + "000")[:3], 10, 64)
	if err != nil || (n == 0 && milli < minMilliPoints) {
		return 0, ErrParentAmount
	}
	unit, err := strconv.ParseInt(rate, 10, 64)
	if err != nil || unit <= 0 || unit > parentMaxLegacyQuota {
		return 0, ErrParentRate
	}
	// 尾数最多 59999，先将 unit 分解为商和余数，最后只舍入一次。
	const divisor = parentMilliPointsPerUnit
	whole := n / ParentPointsPerUnit
	remainder := n%ParentPointsPerUnit*parentPointScale + milli
	fraction := remainder*(unit/divisor) + (remainder*(unit%divisor)+divisor/2)/divisor
	if whole > (math.MaxInt64-fraction)/unit || whole*unit+fraction == 0 {
		return 0, ErrParentAmount
	}
	return whole*unit + fraction, nil
}

func adjustParentQuota(q *int64, delta int64) error {
	if *q < 0 || delta < -*q {
		return ErrParentShortfall
	}
	if delta > math.MaxInt64-*q {
		return ErrParentAmount
	}
	*q += delta
	return nil
}

func parentAccountTx(tx *gorm.DB, id int) (*ParentAccount, error) {
	var account ParentAccount
	if id <= 0 {
		return nil, ErrParentAsset
	}
	if err := lockForUpdate(tx).Where("id = ?", id).First(&account).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

// 必须先锁母账号，再按稳定 ID 锁资产。新账户的余额行随第一笔交易创建。
func parentBalanceTx(tx *gorm.DB, id int) (*ParentBalance, error) {
	b := &ParentBalance{ParentID: id}
	err := lockForUpdate(tx).Where("parent_id = ?", id).First(b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = tx.Create(b).Error
	}
	return b, err
}

func (b *ParentBalance) save(tx *gorm.DB) error {
	return tx.Model(b).Select("*").Updates(b).Error
}

func (b *ParentBalance) entry(tx *gorm.DB, e ParentEntry) error {
	e.ParentID = b.ParentID
	e.AvailableQuota = b.AvailableQuota
	e.CreatedAt = common.GetTimestamp()
	return tx.Create(&e).Error
}

func splitParentModels(limits string) []string {
	if limits == "" {
		return []string{}
	}
	return strings.Split(limits, ",")
}
