package model

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	DefaultParentMaxBatch = 100
	MaxParentBatch        = 100
)

var (
	ErrParentAccessDenied = errors.New("母账号管理授权无效，请重新验证邮箱")
	ErrParentFundsDenied  = errors.New("资金验证失败，请检查密码、设置码或重新核对订单")
	ErrParentRateLimited  = errors.New("尝试次数过多，请稍后重试")
	ErrParentInvalid      = errors.New("请检查母账号信息、限额或入口配置")
	ErrParentChanged      = errors.New("资料已更新，请刷新后重新核对")
	ErrParentManagedUser  = errors.New("受管计费用户仅可通过母账号管理维护")
)

type ParentAccount struct {
	ID                    int    `json:"id" gorm:"primaryKey"`
	BillingUserID         int    `json:"billing_user_id" gorm:"uniqueIndex;not null"`
	Name                  string `json:"name" gorm:"size:120;not null"`
	Email                 string `json:"email" gorm:"size:254;uniqueIndex;not null"`
	Frozen                bool   `json:"frozen" gorm:"not null"`
	TokensDisabled        bool   `json:"tokens_disabled" gorm:"not null"`
	Version               int    `json:"version" gorm:"not null"`
	EmailVersion          int    `json:"email_version"`
	BrandVersion          int    `json:"brand_version"`
	AuthorityActorID      int    `json:"-"`
	PendingChannelID      string `json:"pending_channel_id,omitempty" gorm:"size:128"`
	PendingChannelVersion int    `json:"-"`
	PendingChannelRequest string `json:"-" gorm:"size:64"`
	ChannelConflict       bool   `json:"channel_conflict,omitempty"`
	VerifiedAfter         int64  `json:"-"`
	MaxBatch              int    `json:"max_batch"`
	MaxOrderQuota         int64  `json:"max_order_quota,string"`
	DailyQuota            int64  `json:"daily_quota,string"`
	FundsVersion          int    `json:"funds_version"`
	PasswordHash          string `json:"-" gorm:"size:128"`
	SetupDigest           string `json:"-" gorm:"size:64"`
	SetupExpiresAt        int64  `json:"-"`
	FailedAttempts        int    `json:"-"`
	LockedUntil           int64  `json:"-"`
	CreatedAt             int64  `json:"created_at"`
	UpdatedAt             int64  `json:"updated_at"`
}

func (a ParentAccount) AccessEnabled() bool {
	return !a.Frozen && a.Version > 0 && a.EmailVersion == a.Version && a.BrandVersion == a.Version
}

// 与 Worker 使用同一格式。签名和入口主键均使用原值，不补全协议或去掉路径。
var parentManageOriginPattern = regexp.MustCompile(`^https://([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func ParentManageOrigin() string {
	origin := os.Getenv("PARENT_MANAGE_ORIGIN")
	if len(origin) > 191 || !parentManageOriginPattern.MatchString(origin) || origin == os.Getenv("PARENT_CONSOLE_ORIGIN") {
		return ""
	}
	return origin
}

type ParentEntrance struct {
	Origin        string `json:"origin" gorm:"primaryKey;size:191"`
	Audience      string `json:"audience" gorm:"size:128;not null"`
	ServiceID     string `json:"service_id" gorm:"size:128;not null"`
	Enabled       bool   `json:"enabled" gorm:"not null"`
	Version       int    `json:"version" gorm:"not null"`
	VerifiedAfter int64  `json:"-"`
	UpdatedAt     int64  `json:"updated_at"`
}

type ParentAudit struct {
	ID        int64  `json:"id" gorm:"primaryKey"`
	ParentID  int    `json:"parent_id" gorm:"index"`
	ActorType string `json:"actor_type" gorm:"size:16"`
	ActorID   int    `json:"actor_id"`
	Action    string `json:"action" gorm:"size:64"`
	Target    string `json:"target" gorm:"size:128"`
	Result    string `json:"result" gorm:"size:32"`
	CreatedAt int64  `json:"created_at" gorm:"index"`
}

func RecordParentAudit(tx *gorm.DB, parentID, actorID int, action, target, result string) error {
	audit := ParentAudit{ParentID: parentID, ActorID: actorID, Action: action, Target: target, Result: result}
	if actorID > 0 {
		audit.ActorType = parentActorRoot
	}
	return tx.Create(&audit).Error
}

type ParentProfile struct {
	ChannelID      string `json:"channel_id"`
	ChannelVersion int    `json:"channel_version"`
	Name           string `json:"name"`
	Email          string `json:"email"`
	MaxBatch       int    `json:"max_batch"`
	MaxOrderQuota  int64  `json:"max_order_quota,string"`
	DailyQuota     int64  `json:"daily_quota,string"`
}

func (p *ParentProfile) normalize() error {
	p.Name, p.Email = strings.TrimSpace(p.Name), NormalizeEmail(p.Email)
	e, err := mail.ParseAddress(p.Email)
	if err != nil || e.Address != p.Email || len(p.Email) > 254 || strings.ContainsAny(p.Email, " \t\r\n") ||
		len(p.ChannelID) > 128 || strings.TrimSpace(p.ChannelID) != p.ChannelID || p.ChannelVersion < 0 ||
		p.Name == "" || utf8.RuneCountInString(p.Name) > 120 || strings.ContainsAny(p.Name, "\r\n") ||
		p.MaxBatch < 1 || p.MaxBatch > MaxParentBatch || p.MaxOrderQuota < 0 || p.DailyQuota < 0 {
		return ErrParentInvalid
	}
	return nil
}

func CreateParentAccount(actorID int, profile ParentProfile) (*ParentAccount, error) {
	if actorID <= 0 || profile.normalize() != nil {
		return nil, ErrParentInvalid
	}
	account := ParentAccount{
		Name: profile.Name, Email: profile.Email, MaxBatch: profile.MaxBatch,
		DailyQuota: profile.DailyQuota, MaxOrderQuota: profile.MaxOrderQuota,
		Version: 1, VerifiedAfter: time.Now().Unix(), AuthorityActorID: actorID,
	}
	account.setPendingChannel(profile)
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		// 不走普通注册的邀请、赠额和订阅流程。计费用户无可用登录凭据。
		user := User{Username: "pay_" + common.GetUUID()[:16], DisplayName: "受管计费用户",
			Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: common.GetUUID(), Group: "default"}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		account.BillingUserID = user.Id
		if err := tx.Create(&account).Error; err != nil {
			return err
		}
		if err := tx.Model(&user).Update("parent_id", account.ID).Error; err != nil {
			return err
		}
		return RecordParentAudit(tx, account.ID, actorID, "parent.create", "", "ok")
	})
	if err != nil {
		return nil, err
	}
	return &account, nil
}

type ParentChange struct {
	ParentProfile
	ParentID       int  `json:"parent_id"`
	Version        int  `json:"version"`
	Frozen         bool `json:"frozen"`
	TokensDisabled bool `json:"tokens_disabled"`
	ConfirmDisable bool `json:"confirm_disable"`
}

func UpdateParentAccount(actorID int, change ParentChange) (*ParentAccount, error) {
	if actorID <= 0 || change.ParentID <= 0 || change.Version <= 0 || change.normalize() != nil {
		return nil, ErrParentInvalid
	}
	var a ParentAccount
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ? AND version = ?", change.ParentID, change.Version).Take(&a).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrParentChanged
			}
			return err
		}
		if (change.TokensDisabled && !a.TokensDisabled && !change.ConfirmDisable) || (change.Frozen && change.ChannelID != "") {
			return ErrParentInvalid
		}
		// 解冻只恢复管理权限，解除连带停用需在解冻后另行确认。
		if a.TokensDisabled && !change.TokensDisabled && (a.Frozen || change.Frozen) {
			return ErrParentInvalid
		}
		// 连带停用期间的退款只会入账，解除后再恢复已补足余额的纯耗尽 Key。
		if a.TokensDisabled && !change.TokensDisabled {
			if err := tx.Model(&Token{}).Where("parent_id = ? AND user_id = ? AND managed_status = ? AND status = ?", a.ID, a.BillingUserID, "active", common.TokenStatusExhausted).
				Where("remain_quota > 0 AND (expired_time = -1 OR expired_time > ?)", common.GetTimestamp()).
				Update("status", common.TokenStatusEnabled).Error; err != nil {
				return err
			}
		}
		// 先使旧登录及未使用的设置码失效，再异步确认外部授权版本。
		if a.Email != change.Email {
			a.PasswordHash = ""
			a.FundsVersion++
		}
		a.Name, a.Email, a.MaxBatch = change.Name, change.Email, change.MaxBatch
		a.MaxOrderQuota, a.DailyQuota = change.MaxOrderQuota, change.DailyQuota
		a.Frozen, a.TokensDisabled = change.Frozen, change.TokensDisabled
		a.SetupDigest, a.SetupExpiresAt = "", 0
		a.Version++
		a.VerifiedAfter = time.Now().Unix()
		a.AuthorityActorID = actorID
		if change.ChannelID != "" {
			a.setPendingChannel(change.ParentProfile)
		}
		result := tx.Model(&a).Where("version = ?", change.Version).Select("*").Omit("id", "billing_user_id", "created_at").Updates(&a)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrParentChanged
		}
		return RecordParentAudit(tx, a.ID, actorID, "parent.change", fmt.Sprintf("version=%d frozen=%t tokens_disabled=%t", a.Version, a.Frozen, a.TokensDisabled), "ok")
	})
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func SetParentEntrance(actorID int, entry ParentEntrance) error {
	if actorID <= 0 || entry.Origin == "" || entry.Origin != ParentManageOrigin() || entry.Audience == "" || len(entry.Audience) > 128 ||
		entry.ServiceID == "" || len(entry.ServiceID) > 128 || strings.ContainsAny(entry.Audience+entry.ServiceID, " \t\r\n") {
		return ErrParentInvalid
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		expected := entry.Version
		entry.Version++
		entry.VerifiedAfter = time.Now().Unix()
		if expected == 0 {
			if err := tx.Create(&entry).Error; err != nil {
				return err
			}
		} else {
			result := tx.Model(&entry).Where("version = ?", expected).Select("audience", "service_id", "enabled", "version", "verified_after").Updates(&entry)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrParentChanged
			}
		}
		detail := fmt.Sprintf(" enabled=%t v%d", entry.Enabled, entry.Version)
		target := entry.Origin
		// 已有审计表的 target 最多 128 字符。长来源保留完整摘要，便于按原值核对。
		if len(target)+len(detail) > 128 {
			target = "sha256=" + parentAccessDigest(entry.Origin)
		}
		return RecordParentAudit(tx, 0, actorID, "parent.entrance", target+detail, "ok")
	})
}

func parentAccessDigest(value string) string {
	return hex.EncodeToString(common.Sha256Raw([]byte(value)))
}

func CheckNativeUser(tx *gorm.DB, id int) error {
	var user User
	if err := tx.Unscoped().Select("parent_id").Where("id = ?", id).Take(&user).Error; err != nil {
		return err
	}
	if user.ParentID != 0 {
		return ErrParentManagedUser
	}
	return nil
}
