package model

import (
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	parentIssueKey     = "issue_key"
	parentIssueCode    = "issue_code"
	parentAddQuota     = "add"
	parentVoidCode     = "void"
	parentReclaimKey   = "reclaim"
	parentPauseKey     = "pause"
	parentResumeKey    = "resume"
	parentResetKey     = "reset"
	parentEditKey      = "edit"
	parentArchiveKey   = "archive"
	parentUnarchiveKey = "unarchive"
)

type ParentOrderInput struct {
	RequestID   string            `json:"request_id"`
	RateVersion string            `json:"rate_version"`
	Action      string            `json:"action"`
	Force       bool              `json:"force"`
	Items       []ParentOrderLine `json:"items"`
}

type ParentOrderLine struct {
	TokenID       int      `json:"token_id"`
	TargetTokenID int      `json:"target_token_id"`
	CodeID        int      `json:"code_id"`
	Points        string   `json:"points"`
	AllDirect     bool     `json:"all_direct,omitempty"`
	ConfigVersion string   `json:"config_version,omitempty"`
	Note          string   `json:"note"`
	Group         string   `json:"group"`
	ExpiresAt     int64    `json:"expires_at"`
	Models        []string `json:"models"`
	LowPoints     string   `json:"low_points"`
}

func parentTextOK(s string, limit int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) == -1
}

func parentKeyConfigVersion(t *Token) (string, error) {
	return parentDigest([]any{t.Id, t.CredentialVersion, t.Name, t.ManagedGroup, t.ModelLimits,
		t.ModelLimitsEnabled, t.LowPoints, t.ExpiredTime})
}

func parentOrderNeedsConfig(action string) bool {
	return action == parentEditKey || action == parentResetKey || action == parentReclaimKey
}

func parentOrderSpendsBalance(action string) bool {
	return action == parentIssueKey || action == parentIssueCode || action == parentAddQuota
}

func parentOrderNeedsRate(action string) bool {
	return !keyStateAction(action) || action == parentEditKey
}

func validParentOrderRate(action, rate string) bool {
	if rate == "" || rate != ParentRateVersion() {
		return false
	}
	return !parentOrderSpendsBalance(action) || rate == parentClientRateVersion
}

func (in ParentOrderLine) prepare(action, rate string, now int64) (ParentOrderItem, error) {
	item := ParentOrderItem{TokenID: in.TokenID, CodeID: in.CodeID, Points: in.Points, Note: strings.TrimSpace(in.Note), GroupName: strings.TrimSpace(in.Group), LowPoints: in.LowPoints, ExpiresAt: in.ExpiresAt, Models: in.Models, Status: "prepared"}
	if !parentTextOK(in.Note, 80) || !parentTextOK(in.Group, 64) || len(in.Models) > 100 ||
		(in.ExpiresAt != 0 && (in.ExpiresAt <= now || in.ExpiresAt > 253402300799)) {
		return item, ErrParentRequest
	}
	switch in.LowPoints {
	case "":
	case "0", "0.0", "0.00", "0.000":
		item.LowPoints = "0"
	default:
		if _, err := quoteParentAmount(in.LowPoints, rate, 1); err != nil {
			return item, err
		}
	}
	for _, model := range in.Models {
		if strings.TrimSpace(model) != model || model == "" || strings.Contains(model, ",") || !parentTextOK(model, 128) {
			return item, ErrParentRequest
		}
	}
	item.ModelLimits = strings.Join(in.Models, ",")
	if in.AllDirect || in.TargetTokenID != 0 {
		return item, ErrParentRequest
	}
	if parentOrderNeedsConfig(action) != (in.ConfigVersion != "") {
		return item, ErrParentRequest
	}
	item.ConfigVersion = in.ConfigVersion
	if parentOrderSpendsBalance(action) {
		q, err := quoteParentPoints(in.Points, rate)
		if err != nil {
			return item, err
		}
		item.Quota = q
		// 老看板响应 data 为 JSON number，单码不得越过安全整数范围。
		if action == parentIssueCode && q > parentMaxLegacyQuota {
			return item, ErrParentAmount
		}
	} else if !allowedParentAction(action) || in.Points != "" {
		return item, ErrParentRequest
	}
	configuresKey := action == parentIssueKey || action == parentEditKey
	if !configuresKey && (len(in.Models) > 0 || in.LowPoints != "") {
		return item, ErrParentRequest
	}
	if !configuresKey && action != parentIssueCode && (in.ExpiresAt != 0 || in.Group != "") {
		return item, ErrParentRequest
	}
	key := action != parentIssueKey && action != parentIssueCode && action != parentVoidCode
	if in.TokenID < 0 || in.CodeID < 0 || key != (in.TokenID > 0) || (in.CodeID > 0) != (action == parentVoidCode) {
		return item, ErrParentRequest
	}
	return item, nil
}

func keyStateAction(action string) bool {
	switch action {
	case parentPauseKey, parentResumeKey, parentResetKey, parentEditKey, parentArchiveKey, parentUnarchiveKey:
		return true
	}
	return false
}

func allowedParentAction(action string) bool {
	return parentOrderSpendsBalance(action) || keyStateAction(action) || action == parentVoidCode || action == parentReclaimKey
}

func PrepareParentOrder(p ParentPrincipal, in ParentOrderInput) (*ParentOrder, error) {
	count := len(in.Items)
	if !allowedParentAction(in.Action) || !parentReference.MatchString(in.RequestID) || count == 0 || count > MaxParentBatch ||
		((in.Action == parentResetKey || in.Action == parentReclaimKey) && count != 1) || (in.Force && (in.Action != parentVoidCode || count != 1)) {
		return nil, ErrParentRequest
	}
	intent, err := parentDigest(in)
	if err != nil {
		return nil, err
	}
	var order ParentOrder
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := p.lockAction(tx, in.Action)
		if err != nil {
			return err
		}
		err = tx.Where("parent_id = ? AND request_id = ?", a.ID, in.RequestID).First(&order).Error
		if err == nil {
			if order.Intent != intent || !p.ownsOrder(&order) {
				return ErrParentOrder
			}
			return loadParentItems(tx, &order)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// 状态操作不依赖金额换算，只记录服务端当前可用的显示比例。
		if !parentOrderNeedsRate(in.Action) {
			in.RateVersion = ParentRateVersion()
		} else if !validParentOrderRate(in.Action, in.RateVersion) {
			return ErrParentRate
		}
		if count > a.MaxBatch || (a.TokensDisabled && in.Action != parentPauseKey) {
			return ErrParentAsset
		}
		balance, err := parentBalanceTx(tx, a.ID)
		if err != nil {
			return err
		}
		if balance.Blocked && !keyStateAction(in.Action) {
			return ErrParentBlocked
		}
		now := common.GetTimestamp()
		order = ParentOrder{ParentID: a.ID, RequestID: in.RequestID, OrderID: common.GetUUID(), Version: p.Version, FundsVersion: p.FundsVersion, SessionID: p.SessionID, Action: in.Action, Force: in.Force, Status: "prepared", Intent: intent, Count: count, AvailableBefore: balance.AvailableQuota, RateVersion: in.RateVersion, CreatedAt: now, ExpiresAt: now + int64(parentOrderWindow/time.Second)}
		order.ActorType, order.ActorID = p.actor()
		for _, line := range in.Items {
			item, err := line.prepare(in.Action, in.RateVersion, now)
			if err != nil {
				return err
			}
			item.OrderID = order.OrderID
			order.Items = append(order.Items, item)
		}
		for _, item := range order.Items {
			if item.Note == "" {
				continue
			}
			if order.Note == "" {
				order.Note = item.Note
				continue
			}
			if item.Note != order.Note {
				order.Note += " 等"
				break
			}
		}
		if err := order.quote(tx, balance, a); err != nil {
			return err
		}
		order.Digest, err = parentDigest(order)
		if err != nil {
			return err
		}
		if err := tx.Create(&order).Error; err != nil {
			return err
		}
		return tx.CreateInBatches(order.Items, 20).Error
	})
	if err != nil {
		return nil, err
	}
	return &order, nil
}

func (o *ParentOrder) keys(tx *gorm.DB) (map[int]*Token, error) {
	var ids []int
	seen := map[int]bool{}
	for _, item := range o.Items {
		id := item.TokenID
		if id <= 0 {
			continue
		}
		if seen[id] {
			return nil, ErrParentRequest
		}
		ids = append(ids, id)
		seen[id] = true
	}
	return parentKeysTx(tx, o.ParentID, ids)
}

func (o *ParentOrder) quote(tx *gorm.DB, b *ParentBalance, a *ParentAccount) error {
	var walletQuota int
	if o.Action == parentReclaimKey {
		wallet, err := managedWalletTx(tx, a)
		if err != nil {
			return err
		}
		walletQuota = wallet.Quota
	}
	keys, err := o.keys(tx)
	if err != nil {
		return err
	}
	codes := map[int]bool{}
	for i := range o.Items {
		item := &o.Items[i]
		if key := keys[item.TokenID]; key != nil {
			item.CredentialVersion = key.CredentialVersion
			item.RemainQuota = int64(key.RemainQuota)
			item.Mask = key.ManagedMask
			if err := item.validateKeyAction(tx, key, o.Action, walletQuota); err != nil {
				return err
			}
			if o.Action == parentReclaimKey {
				item.Quota = int64(key.RemainQuota)
			}
		}
		if item.CodeID > 0 {
			if codes[item.CodeID] {
				return ErrParentRequest
			}
			codes[item.CodeID] = true
			code, err := findParentCodeTx(tx, a.ID, item.CodeID)
			if err != nil {
				return err
			}
			item.Mask = MaskTokenKey(code.Key)
			if code.Status != common.RedemptionCodeStatusEnabled || (code.ExtractedAt > 0 && !o.Force) {
				item.Status = "excluded"
				o.ExcludedCount++
				continue
			}
			item.Quota = int64(code.Quota)
		}
		if err := adjustParentQuota(&o.TotalQuota, item.Quota); err != nil {
			return err
		}
	}
	if o.Action == parentVoidCode && o.TotalQuota == 0 {
		return ErrParentAsset
	}
	if o.exceedsOrderLimit(a) {
		return ErrParentAmount
	}
	o.AvailableAfter = b.AvailableQuota
	return adjustParentQuota(&o.AvailableAfter, o.availableDelta())
}

func (o *ParentOrder) availableDelta() int64 {
	if parentOrderSpendsBalance(o.Action) {
		return -o.TotalQuota
	}
	if o.Action == parentVoidCode || o.Action == parentReclaimKey {
		return o.TotalQuota
	}
	return 0
}

func (o *ParentOrder) exceedsOrderLimit(a *ParentAccount) bool {
	// 未使用 Key 一次退回全部直拨额，可能包含多笔合规的追加。
	return o.Action != parentReclaimKey && a.MaxOrderQuota > 0 && o.TotalQuota > a.MaxOrderQuota
}

func (item *ParentOrderItem) validateKeyAction(tx *gorm.DB, t *Token, action string, walletQuota int) error {
	if parentOrderNeedsConfig(action) {
		version, err := parentKeyConfigVersion(t)
		if err != nil {
			return err
		}
		if item.ConfigVersion != version {
			return ErrParentAsset
		}
	}
	switch action {
	case parentAddQuota:
		if !canReceiveQuota(t) {
			return ErrParentAsset
		}
	case parentReclaimKey:
		eligible, err := reclaimableParentKeys(tx, map[int]*Token{t.Id: t}, true)
		if err != nil {
			return err
		}
		if !eligible[t.Id] {
			return ErrParentKeyUsed
		}
		logDB := LOG_DB
		if LOG_DB == DB {
			logDB = tx
		}
		var count int64
		if err := logDB.Model(&Log{}).Where("token_id = ? AND user_id = ? AND type = ?", t.Id, t.UserId, LogTypeConsume).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrParentKeyUsed
		}
		if walletQuota < t.RemainQuota {
			return ErrParentWalletShortfall
		}
	case parentArchiveKey, parentUnarchiveKey:
		if t.Archived == (action == parentArchiveKey) {
			return ErrParentAsset
		}
	case parentResetKey:
		if t.ManagedStatus != "active" && t.ManagedStatus != "paused" && t.ManagedStatus != "lost" {
			return ErrParentAsset
		}
	case parentPauseKey:
		if t.ManagedStatus != "active" {
			return ErrParentAsset
		}
	case parentEditKey:
		if t.ManagedStatus == "lost" {
			return ErrParentAsset
		}
	case parentResumeKey:
		if t.ManagedStatus != "paused" {
			return ErrParentAsset
		}
	default:
		return ErrParentRequest
	}
	return nil
}

func loadParentItems(tx *gorm.DB, o *ParentOrder) error {
	if err := tx.Where("order_id = ?", o.OrderID).Order("id").Find(&o.Items).Error; err != nil {
		return err
	}
	if len(o.Items) != o.Count {
		return ErrParentOrder
	}
	for i := range o.Items {
		o.Items[i].Models = splitParentModels(o.Items[i].ModelLimits)
	}
	if o.Status == "posted" && (o.Action == parentIssueKey || o.Action == parentIssueCode) {
		return o.refreshDelivery(tx)
	}
	return nil
}

func LookupParentOrder(parentID int, orderID string) (*ParentOrder, error) {
	var o ParentOrder
	if !parentReference.MatchString(orderID) || parentID <= 0 {
		return nil, ErrParentOrder
	}
	if err := parentDB().Where("parent_id = ? AND order_id = ?", parentID, orderID).First(&o).Error; err != nil {
		return nil, err
	}
	if err := loadParentItems(parentDB(), &o); err != nil {
		return nil, err
	}
	return &o, nil
}

func CloseParentOrder(p ParentPrincipal, id string) (*ParentOrder, error) {
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		if _, err := p.lockAction(tx, "order-close"); err != nil {
			return err
		}
		var order ParentOrder
		if err := lockForUpdate(tx).Where("order_id = ? AND parent_id = ?", id, p.ParentID).First(&order).Error; err != nil {
			return err
		}
		if !p.ownsOrder(&order) {
			return ErrParentOrder
		}
		if order.Status != "prepared" {
			return nil
		}
		if err := tx.Model(&order).Where("status = ?", "prepared").Update("status", "closed").Error; err != nil {
			return err
		}
		return p.RecordAudit(tx, "order-close", id, "closed")
	})
	if err != nil {
		return nil, err
	}
	return LookupParentOrder(p.ParentID, id)
}

func (o *ParentOrder) applyLimits(a *ParentAccount, b *ParentBalance, now int64) error {
	if !allowedParentAction(o.Action) {
		return ErrParentRequest
	}
	if b.Blocked && !keyStateAction(o.Action) {
		return ErrParentBlocked
	}
	if parentOrderNeedsRate(o.Action) && !validParentOrderRate(o.Action, o.RateVersion) {
		return ErrParentRate
	}
	if o.Count > a.MaxBatch || o.exceedsOrderLimit(a) {
		return ErrParentAmount
	}
	if a.TokensDisabled && o.Action != parentPauseKey {
		return ErrParentAsset
	}
	if o.AvailableBefore != b.AvailableQuota {
		return ErrParentOrder
	}
	if o.availableDelta() < 0 {
		// 每日发放限额以 UTC+8 自然日重新计算，不通过撤销回退已使用的限额。
		day := strconv.FormatInt(parentDay(now), 10)
		if day != b.Day {
			b.Day = day
			b.IssuedToday = 0
		}
		if err := adjustParentQuota(&b.IssuedToday, o.TotalQuota); err != nil {
			return err
		}
		if a.DailyQuota > 0 && b.IssuedToday > a.DailyQuota {
			return ErrParentAmount
		}
	}
	return adjustParentQuota(&b.AvailableQuota, o.availableDelta())
}
