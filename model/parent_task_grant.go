package model

import (
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

const (
	grantRegistered       = "registered"
	grantAccepted         = "accepted"
	grantDispatched       = "dispatched"
	grantCancelled        = "cancelled"
	maxParentGrantTTL     = 6 * time.Hour
	ManagedKeyExpiredCode = "managed_key_expired"
)

var (
	errParentGrant        = errors.New("派发授权无效，请查询原任务")
	ErrParentGrantExpired = errors.New("派发授权已过期，请重新提交任务")
	ErrManagedKeyExpired  = errors.New("API Key 已到期，请联系发放方续期或核对余额。")
	validParentImageID    = regexp.MustCompile("^img_[a-z0-9]{16,20}$")
	validParentImageModel = regexp.MustCompile("^[A-Za-z0-9._:-]{1,190}$")
)

type ParentTaskControlRequest struct {
	Result        string `json:"result"`
	FailureReason string `json:"failure_reason"`
	Action        string `json:"action"`
	TaskID        string `json:"task_id"`
	Model         string `json:"model"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	BodyHash      string `json:"body_hash"`
	ExpiresAt     int64  `json:"expires_at"`
}

type ParentTaskIdentity struct {
	Kind    string `json:"kind"`
	TokenID int    `json:"token_id,omitempty"`
	Version int    `json:"version,omitempty"`
	State   string `json:"state,omitempty"`
}

type ParentGrant struct {
	TaskID            string `gorm:"primaryKey;size:64"`
	TokenID           int    `gorm:"index"`
	CredentialVersion int
	ParentID          int    `gorm:"index"`
	Model             string `gorm:"size:191"`
	RequestHash       string `gorm:"size:64"`
	PriceVersion      string `gorm:"size:64"`
	MaxQuota          int64
	Status            string `gorm:"size:24;index"`
	Result            string `gorm:"size:16"`
	FailureReason     string `gorm:"size:32"`
	ExpiresAt         int64  `gorm:"index"`
	CreatedAt         int64
	UpdatedAt         int64
}

func ParentTaskModels() []interface{} {
	return []interface{}{&ParentGrant{}}
}

// 只有已确认的凭据、归属和状态不符才能终止原任务。存储故障交由调用方稍后核对。
func IsParentGrantDenied(err error) bool {
	return errors.Is(err, errParentGrant) || errors.Is(err, ErrParentAsset) || errors.Is(err, ErrManagedKeyExpired) || errors.Is(err, gorm.ErrRecordNotFound)
}

// 公开请求始终重新核对可见性。纯管理冻结不传播到已发行的 Key。
func CheckManagedToken(t *Token) error {
	if t == nil {
		return errParentGrant
	}
	if t.ParentID == 0 {
		return nil
	}
	if t.CredentialVersion <= 0 || t.ManagedStatus != "active" || !validManagedBalance(t) {
		return errParentGrant
	}
	var account ParentAccount
	if err := parentDB().Select("id", "billing_user_id", "tokens_disabled").First(&account, t.ParentID).Error; err != nil {
		return err
	}
	if account.TokensDisabled || account.BillingUserID != t.UserId {
		return errParentGrant
	}
	// 到期提示只给当前持有人，其他停用原因优先于到期。
	if t.ExpiredTime != -1 && t.ExpiredTime <= common.GetTimestamp() &&
		(t.Status == common.TokenStatusEnabled || t.Status == common.TokenStatusExpired || t.Status == common.TokenStatusExhausted) {
		var owner User
		if err := parentDB().Select("id").Where("id = ? AND parent_id = ? AND status = ?", t.UserId, t.ParentID, common.UserStatusEnabled).Take(&owner).Error; err != nil {
			return err
		}
		return ErrManagedKeyExpired
	}
	if !canReceiveQuota(t) {
		return errParentGrant
	}
	return nil
}

func grantRequestHash(path, query, bodyHash string) string {
	return parentAccessDigest(path + "\n" + query + "\n" + bodyHash)
}

func (r *ParentTaskControlRequest) valid() bool {
	now := common.GetTimestamp()
	if !validParentImageID.MatchString(r.TaskID) || !validParentImageModel.MatchString(r.Model) || r.ExpiresAt <= now {
		return false
	}
	if r.Path != "/v1/images/generations" && r.Path != "/v1beta/models/"+r.Model+":generateContent" {
		return false
	}
	query, err := url.ParseQuery(r.Query)
	if err != nil || len(r.Query) > 2048 || query.Has("key") {
		return false
	}
	hash, err := hex.DecodeString(r.BodyHash)
	return err == nil && len(hash) == 32
}

func grantPriceVersion(tx *gorm.DB, t *Token, model string) (string, error) {
	var u User
	if err := tx.Select("id", commonGroupCol, "status").First(&u, t.UserId).Error; err != nil {
		return "", err
	}
	if u.Status != common.UserStatusEnabled {
		return "", errParentGrant
	}
	group := t.Group
	if group == "" {
		group = u.Group
	}
	ratio, ok := ratio_setting.GetGroupGroupRatio(u.Group, group)
	if !ok {
		ratio = ratio_setting.GetGroupRatio(group)
	}
	price, perCall := ratio_setting.GetModelPrice(model, false)
	multiplier, configured, _ := ratio_setting.GetModelRatio(model)
	imageRatio, _ := ratio_setting.GetImageRatio(model)
	expr, _ := billing_setting.GetBillingExpr(model)
	data, err := common.Marshal([]any{model, group, u.Group, ratio, common.QuotaPerUnit, price, perCall, multiplier, configured, imageRatio,
		ratio_setting.GetCompletionRatio(model), billing_setting.GetBillingMode(model), expr})
	if err != nil {
		return "", err
	}
	return parentAccessDigest(string(data)), nil
}

func authorizeParentImage(t *Token, a *ParentAccount) error {
	if a.TokensDisabled || a.BillingUserID != t.UserId || t.ParentID != a.ID || !canReceiveQuota(t) || t.CredentialVersion <= 0 {
		return errParentGrant
	}
	return nil
}

func ResolveParentTask(key string, in ParentTaskControlRequest) (*ParentTaskIdentity, error) {
	if in.Action != "resolve" && in.Action != "register" {
		return nil, errParentGrant
	}
	if key == "" || len(key) > 128 {
		return nil, errParentGrant
	}
	tokenKey, channel, specified := strings.Cut(key, "-")
	if specified {
		id, err := strconv.ParseUint(channel, 10, 63)
		if err != nil || id == 0 || tokenKey == "" {
			return nil, errParentGrant
		}
	}
	var t Token
	if err := parentDB().Where(commonKeyCol+" = ?", tokenKey).First(&t).Error; err != nil {
		return nil, err
	}
	if specified {
		if t.ParentID != 0 {
			return nil, errParentGrant
		}
		var u User
		if err := parentDB().Select("id", "role", "status").First(&u, t.UserId).Error; err != nil {
			return nil, err
		}
		if u.Role < common.RoleAdminUser || u.Status != common.UserStatusEnabled {
			return nil, errParentGrant
		}
	}
	if t.ParentID == 0 {
		return &ParentTaskIdentity{Kind: "ordinary"}, nil
	}
	if t.Key != key {
		return nil, errParentGrant
	}
	if err := CheckManagedToken(&t); err != nil {
		return nil, err
	}
	out := &ParentTaskIdentity{Kind: "managed", TokenID: t.Id, Version: t.CredentialVersion}
	if in.Action == "resolve" {
		return out, nil
	}
	if !in.valid() {
		return nil, errParentGrant
	}
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := parentAccountTx(tx, t.ParentID)
		if err != nil {
			return err
		}
		keys, err := parentKeysTx(tx, a.ID, []int{t.Id})
		if err != nil {
			return err
		}
		current := keys[t.Id]
		if current.Key != key || current.CredentialVersion != t.CredentialVersion || authorizeParentImage(current, a) != nil {
			return errParentGrant
		}
		if current.ModelLimitsEnabled && !current.GetModelLimitsMap()[in.Model] {
			return errParentGrant
		}
		version, err := grantPriceVersion(tx, current, in.Model)
		if err != nil {
			return err
		}
		maxQuota := int64(common.MaxQuota)
		if a.MaxOrderQuota > 0 && a.MaxOrderQuota < maxQuota {
			maxQuota = a.MaxOrderQuota
		}
		expiresAt := min(in.ExpiresAt, common.GetTimestamp()+int64(maxParentGrantTTL/time.Second))
		g := ParentGrant{TaskID: in.TaskID, TokenID: t.Id, CredentialVersion: t.CredentialVersion, ParentID: t.ParentID, Model: in.Model,
			RequestHash: grantRequestHash(in.Path, in.Query, in.BodyHash), PriceVersion: version, MaxQuota: maxQuota, Status: grantRegistered, ExpiresAt: expiresAt}
		if err := tx.Create(&g).Error; err != nil {
			return err
		}
		out.State = g.Status
		return nil
	})
	return out, err
}

func ChangeParentGrant(id, action string) (*ParentTaskIdentity, error) {
	if !validParentImageID.MatchString(id) || (action != "accept" && action != "cancel" && action != "status") {
		return nil, errParentGrant
	}
	var out ParentTaskIdentity
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		var ref ParentGrant
		if err := tx.Where("task_id = ?", id).First(&ref).Error; err != nil {
			return err
		}
		a, err := parentAccountTx(tx, ref.ParentID)
		if err != nil {
			return err
		}
		var t Token
		if err := lockForUpdate(tx).First(&t, ref.TokenID).Error; err != nil {
			return err
		}
		var g ParentGrant
		if err := lockForUpdate(tx).Where("task_id = ?", id).First(&g).Error; err != nil {
			return err
		}
		next := g.Status
		switch action {
		case "accept":
			if g.ExpiresAt <= common.GetTimestamp() {
				return errParentGrant
			}
			if g.Status == grantRegistered {
				if t.CredentialVersion != g.CredentialVersion || authorizeParentImage(&t, a) != nil {
					return errParentGrant
				}
				next = grantAccepted
			} else if g.Status != grantAccepted {
				return errParentGrant
			}
		case "cancel":
			if g.Status == grantDispatched {
				return errParentGrant
			}
			next = grantCancelled
		}
		if next != g.Status {
			res := tx.Model(&g).Where("status = ?", g.Status).Update("status", next)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errParentGrant
			}
		}
		out = ParentTaskIdentity{Kind: "managed", TokenID: g.TokenID, Version: g.CredentialVersion, State: next}
		return nil
	})
	return &out, err
}

// 验签后按原单读取凭据，余额与直连共用缓存，避免未刷库扣款被信任预扣忽略。
func ParentDispatchToken(id, path, query, bodyHash, requestedModel string) (*Token, error) {
	var g ParentGrant
	if !validParentImageID.MatchString(id) {
		return nil, errParentGrant
	}
	if err := parentDB().Where("task_id = ?", id).First(&g).Error; err != nil {
		return nil, err
	}
	if grantRequestHash(path, query, bodyHash) != g.RequestHash || requestedModel != g.Model {
		return nil, errParentGrant
	}
	if g.Status == grantCancelled || g.Status == grantAccepted && g.ExpiresAt <= common.GetTimestamp() {
		return nil, ErrParentGrantExpired
	}
	if g.Status != grantAccepted {
		return nil, errParentGrant
	}
	var t Token
	if err := parentDB().Where("id = ? AND parent_id = ?", g.TokenID, g.ParentID).First(&t).Error; err != nil {
		return nil, err
	}
	return managedTokenBalance(&t)
}

// 派发授权独立于扣款。免费或信任免预扣同样只能消费一次，换钥、普通暂停不改变已受理原单。
func DispatchParentGrant(taskID string, tokenID, amount int) error {
	return parentDB().Transaction(func(tx *gorm.DB) error {
		return ConsumeParentGrant(tx, taskID, tokenID, amount)
	})
}

func ConsumeParentGrant(tx *gorm.DB, taskID string, tokenID, amount int) error {
	if amount < 0 || !validParentImageID.MatchString(taskID) {
		return errParentGrant
	}
	var g ParentGrant
	if err := lockForUpdate(tx).Where("task_id = ? AND token_id = ?", taskID, tokenID).First(&g).Error; err != nil {
		return err
	}
	if g.Status == grantAccepted && g.ExpiresAt <= common.GetTimestamp() {
		return ErrParentGrantExpired
	}
	if g.Status != grantAccepted || int64(amount) > g.MaxQuota {
		return errParentGrant
	}
	var t Token
	if err := tx.Where("id = ? AND parent_id = ?", tokenID, g.ParentID).First(&t).Error; err != nil {
		return err
	}
	if t.ManagedStatus == "closed" || !validManagedBalance(&t) {
		return errParentGrant
	}
	price, err := grantPriceVersion(tx, &t, g.Model)
	if err != nil {
		return err
	}
	if price != g.PriceVersion {
		return errParentGrant
	}
	res := tx.Model(&g).Where("status = ? AND expires_at > ?", grantAccepted, common.GetTimestamp()).Update("status", grantDispatched)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errParentGrant
	}
	return nil
}

func HasParentGrant(tx *gorm.DB, tokenID int) (bool, error) {
	// 必须当前读，避免遗漏并发受理的任务。
	var grant ParentGrant
	result := lockForUpdate(tx).Select("task_id").Where("token_id = ? AND status IN ? AND expires_at > ?", tokenID,
		[]string{grantRegistered, grantAccepted}, common.GetTimestamp()).Limit(1).Find(&grant)
	return result.RowsAffected > 0, result.Error
}

func ExpireParentGrants() error {
	return parentDB().Model(&ParentGrant{}).Where("status IN ? AND expires_at <= ?", []string{grantRegistered, grantAccepted}, common.GetTimestamp()).Update("status", grantCancelled).Error
}

func ReleaseUnsentParentGrant(id string) error {
	return parentDB().Model(&ParentGrant{}).Where("task_id = ? AND status = ?", id, grantAccepted).Update("status", grantCancelled).Error
}

func ParentGatewayKey(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimPrefix(parts[1], "sk-")
}
