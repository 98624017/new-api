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

func (item *ParentOrderItem) checkKeyConfig(t *Token) error {
	version, err := parentKeyConfigVersion(t)
	if err != nil {
		return err
	}
	if item.ConfigVersion != version {
		return ErrParentAsset
	}
	return nil
}

func parentOrderNeedsRate(action string) bool {
	switch action {
	case "pause", "resume", "reset", "archive", "unarchive":
		return false
	}
	return true
}

func validParentOrderRate(action, rate string) bool {
	if rate == "" || rate != ParentRateVersion() {
		return false
	}
	switch action {
	case "issue_key", "issue_code", "add":
		return rate == parentClientRateVersion
	}
	return true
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
	if (action == "edit" || action == "reset") != (in.ConfigVersion != "") {
		return item, ErrParentRequest
	}
	item.ConfigVersion = in.ConfigVersion
	switch action {
	case "issue_key", "issue_code", "add":
		q, err := quoteParentPoints(in.Points, rate)
		if err != nil {
			return item, err
		}
		item.Quota = q
		// 老看板响应 data 为 JSON number，单码不得越过安全整数范围。
		if action == "issue_code" && q > parentMaxLegacyQuota {
			return item, ErrParentAmount
		}
	case "void", "pause", "resume", "reset", "edit", "archive", "unarchive":
		if in.Points != "" {
			return item, ErrParentRequest
		}
	default:
		return item, ErrParentRequest
	}
	if action != "issue_key" && action != "edit" && (len(in.Models) > 0 || in.LowPoints != "") {
		return item, ErrParentRequest
	}
	if action != "issue_key" && action != "edit" && action != "issue_code" && (in.ExpiresAt != 0 || in.Group != "") {
		return item, ErrParentRequest
	}
	key := action != "issue_key" && action != "issue_code" && action != "void"
	if in.TokenID < 0 || in.CodeID < 0 || key != (in.TokenID > 0) || (in.CodeID > 0) != (action == "void") {
		return item, ErrParentRequest
	}
	return item, nil
}

func keyStateAction(action string) bool {
	switch action {
	case "pause", "resume", "reset", "edit", "archive", "unarchive":
		return true
	}
	return false
}

func allowedParentAction(action string) bool {
	switch action {
	case "issue_key", "issue_code", "add", "void":
		return true
	}
	return keyStateAction(action)
}

func PrepareParentOrder(p ParentPrincipal, in ParentOrderInput) (*ParentOrder, error) {
	count := len(in.Items)
	if !allowedParentAction(in.Action) || !parentReference.MatchString(in.RequestID) || count == 0 || count > MaxParentBatch ||
		(in.Action == "reset" && count != 1) || (in.Force && (in.Action != "void" || count != 1)) {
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
		if count > a.MaxBatch || (a.TokensDisabled && in.Action != "pause") {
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
			if o.Action == "edit" || o.Action == "reset" {
				if err := item.checkKeyConfig(key); err != nil {
					return err
				}
			}
			if err := validateParentKeyAction(key, o.Action); err != nil {
				return err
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
	if o.Action == "void" && o.TotalQuota == 0 {
		return ErrParentAsset
	}
	if a.MaxOrderQuota > 0 && o.TotalQuota > a.MaxOrderQuota {
		return ErrParentAmount
	}
	o.AvailableAfter = b.AvailableQuota
	return adjustParentQuota(&o.AvailableAfter, o.availableDelta())
}

func (o *ParentOrder) availableDelta() int64 {
	switch o.Action {
	case "issue_key", "issue_code", "add":
		return -o.TotalQuota
	case "void":
		return o.TotalQuota
	}
	return 0
}

func validateParentKeyAction(t *Token, action string) error {
	switch action {
	case "add":
		if !canReceiveQuota(t) {
			return ErrParentAsset
		}
	case "archive", "unarchive":
		if t.Archived == (action == "archive") {
			return ErrParentAsset
		}
	case "reset":
		if t.ManagedStatus != "active" && t.ManagedStatus != "paused" && t.ManagedStatus != "lost" {
			return ErrParentAsset
		}
	case "pause":
		if t.ManagedStatus != "active" {
			return ErrParentAsset
		}
	case "edit":
		if t.ManagedStatus == "lost" {
			return ErrParentAsset
		}
	case "resume":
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
	if o.Status == "posted" && (o.Action == "issue_key" || o.Action == "issue_code") {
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
	if o.Count > a.MaxBatch || a.MaxOrderQuota > 0 && o.TotalQuota > a.MaxOrderQuota {
		return ErrParentAmount
	}
	if a.TokensDisabled && o.Action != "pause" {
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
