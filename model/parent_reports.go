package model

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type ParentSummary struct {
	ParentBalance
	WalletQuota     int64    `json:"wallet_quota,string"`
	KeyQuota        int64    `json:"key_quota,string"`
	UsableQuota     int64    `json:"usable_quota,string"`
	UsedQuota       int64    `json:"used_quota,string"`
	TodayUsedQuota  int64    `json:"today_used_quota,string"`
	AvailableTrend  []string `json:"available_trend"`
	DayStart        int64    `json:"day_start"`
	AsOf            int64    `json:"as_of"`
	IssuanceEnabled bool     `json:"issuance_enabled"`
	RateCompatible  bool     `json:"rate_compatible"`
	QuotaPerUnit    string   `json:"quota_per_unit"`
	RateVersion     string   `json:"rate_version"`
	PointsPerUnit   int      `json:"points_per_unit"`
}

func GetParentSummary(parentID int) (*ParentSummary, error) {
	var result ParentSummary
	var userID int
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		a, err := parentAccountTx(tx, parentID)
		if err != nil {
			return err
		}
		var balance ParentBalance
		if err := tx.Where("parent_id = ?", parentID).First(&balance).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		w, err := managedWalletTx(tx, a)
		if err != nil {
			return err
		}
		result.ParentBalance = balance
		result.ParentID = parentID
		result.WalletQuota = int64(w.Quota)
		userID = w.Id
		result.PointsPerUnit = ParentPointsPerUnit
		result.QuotaPerUnit = ParentRateVersion()
		result.RateVersion = result.QuotaPerUnit
		result.RateCompatible = result.RateVersion == parentClientRateVersion
		result.IssuanceEnabled = result.RateCompatible && !a.Frozen && !a.TokensDisabled && !balance.Blocked
		result.AsOf = common.GetTimestamp()
		result.DayStart = parentDay(result.AsOf)*parentDaySeconds - parentDayOffset
		if err := result.dailyEntries(tx); err != nil {
			return err
		}
		// 钱包的累计统计不冲销任务退款。按原 Token 净扣统计，包含归档、停用和欠费项。
		var totals struct{ Used, Held, Usable, Balance int64 }
		if err := tx.Model(&Token{}).Where("parent_id = ? AND user_id = ?", parentID, userID).
			Select(`COALESCE(SUM(used_quota),0) AS used, COALESCE(SUM((?)),0) AS held, COALESCE(SUM(remain_quota),0) AS balance,
				COALESCE(SUM(CASE WHEN managed_status = ? AND status = ? AND remain_quota > 0 AND
				(expired_time = -1 OR expired_time > ?) THEN remain_quota ELSE 0 END),0) AS usable`,
				pendingTokenTasks(tx).Select("SUM(tasks.quota)"), "active", common.TokenStatusEnabled, result.AsOf).
			Scan(&totals).Error; err != nil {
			return err
		}
		result.KeyQuota = totals.Balance
		result.HeldQuota = totals.Held
		result.UsedQuota = max(0, totals.Used-totals.Held)
		if !a.TokensDisabled {
			result.UsableQuota = totals.Usable
		}
		return nil
	})
	if err == nil {
		result.TodayUsedQuota, err = parentDailyUsage(parentID, userID, result.DayStart, result.AsOf)
	}
	return &result, err
}

func (s *ParentSummary) dailyEntries(tx *gorm.DB) error {
	entries := tx.Model(&ParentEntry{}).Where("parent_id = ? AND created_at BETWEEN ? AND ?", s.ParentID, s.DayStart, s.AsOf).Session(&gorm.Session{})
	// 同一批明细共享一笔入账后的余额。趋势只取真实入账点，并保留当日首尾。
	var values []int64
	if err := entries.Where("available_delta <> 0").Order("id").Pluck("available_quota", &values).Error; err != nil {
		return err
	}
	values = slices.Compact(values)
	const trendLimit = 120
	size := min(len(values), trendLimit)
	s.AvailableTrend = make([]string, size)
	for i := range s.AvailableTrend {
		index := i * (len(values) - 1) / max(size-1, 1)
		s.AvailableTrend[i] = strconv.FormatInt(values[index], 10)
	}
	return nil
}

type ParentKeyView struct {
	ID            int      `json:"id"`
	ParentID      int      `json:"parent_id"`
	OrderID       string   `json:"order_id"`
	Mask          string   `json:"mask"`
	Status        string   `json:"status"`
	Note          string   `json:"note"`
	Group         string   `json:"group"`
	Models        []string `json:"models"`
	LowPoints     string   `json:"low_points"`
	CreatedAt     int64    `json:"created_at"`
	LastUsedAt    int64    `json:"last_used_at"`
	ExpiresAt     int64    `json:"expires_at"`
	RemainQuota   int64    `json:"remain_quota,string"`
	UsedQuota     int64    `json:"used_quota,string"`
	HeldQuota     int64    `json:"held_quota,string"`
	Archived      bool     `json:"archived"`
	InFlight      bool     `json:"in_flight"`
	ConfigVersion string   `json:"config_version,omitempty"`
	*ParentReclaimStatus
}

type ParentReclaimStatus struct {
	CanReclaim             bool `json:"can_reclaim"`
	ReclaimWalletShortfall bool `json:"reclaim_wallet_shortfall"`
}

type ParentCodeView struct {
	ID            int    `json:"id"`
	ParentID      int    `json:"parent_id"`
	OrderID       string `json:"order_id"`
	Mask          string `json:"mask"`
	Status        string `json:"status"`
	Note          string `json:"note"`
	Group         string `json:"group"`
	Quota         int64  `json:"quota,string"`
	CreatedAt     int64  `json:"created_at"`
	ExpiresAt     int64  `json:"expires_at"`
	ExtractedAt   int64  `json:"extracted_at"`
	RedeemedAt    int64  `json:"redeemed_at"`
	Refunded      bool   `json:"refunded"`
	TargetTokenID int    `json:"target_token_id,omitempty"`
	IssuerID      int    `json:"issuer_id,omitempty"`
}

type ParentListFilter struct {
	ParentID                        int
	Root                            bool
	Page, Limit, TokenID            int
	From, To                        int64
	Q, Status, Batch, Source, Model string
	MinQuota, MaxQuota              string
	LowBalance, Archived            bool
}
type ParentList struct {
	Total int64 `json:"total"`
	Items any   `json:"items"`
}

func (f ParentListFilter) base(v any, asset bool) (*gorm.DB, error) {
	if f.Page < 1 || f.Page > 1000000 || f.Limit < 1 || f.Limit > 100 || f.From < 0 || f.To < 0 || f.To != 0 && f.From > f.To || !parentTextOK(f.Q, 100) || !parentTextOK(f.Status, 32) || !parentTextOK(f.Model, 191) || !parentTextOK(f.Batch, 128) {
		return nil, ErrParentRequest
	}
	db := parentDB().Model(v)
	if f.ParentID > 0 {
		db = db.Where("parent_id = ?", f.ParentID)
	} else if !f.Root {
		return nil, ErrParentAccessDenied
	}
	if f.Source != "" {
		if !f.Root {
			return nil, ErrParentAccessDenied
		}
		switch f.Source {
		case "platform":
			db = db.Where("parent_id = 0")
		case "parent":
			db = db.Where("parent_id > 0")
		default:
			return nil, ErrParentRequest
		}
	}
	created, batch := "created_at", "order_id"
	if asset {
		created, batch = "created_time", "managed_order"
	}
	if f.From != 0 {
		db = db.Where(created+" >= ?", f.From)
	}
	if f.To != 0 {
		db = db.Where(created+" <= ?", f.To)
	}
	if f.Batch != "" {
		db = db.Where(batch+" = ?", f.Batch)
	}
	return db, nil
}

func (f ParentListFilter) list(db *gorm.DB, v any) (*ParentList, error) {
	var result ParentList
	if err := db.Count(&result.Total).Error; err != nil {
		return nil, err
	}
	if err := db.Order("id DESC").Limit(f.Limit).Offset((f.Page - 1) * f.Limit).Find(v).Error; err != nil {
		return nil, err
	}
	result.Items = v
	return &result, nil
}

func (f ParentListFilter) List(resource string) (*ParentList, error) {
	if resource != "keys" && (f.MinQuota != "" || f.MaxQuota != "" || f.LowBalance || f.Archived) {
		return nil, ErrParentRequest
	}
	var row, rows any
	switch resource {
	case "keys":
		return f.keys()
	case "codes":
		return f.codes()
	case "orders":
		row, rows = &ParentOrder{}, &[]ParentOrder{}
	case "entries":
		row, rows = &ParentEntry{}, &[]ParentEntry{}
	case "tasks":
		return f.tasks()
	default:
		return nil, ErrParentRequest
	}
	db, err := f.base(row, false)
	if err != nil {
		return nil, err
	}
	if f.TokenID > 0 {
		switch resource {
		case "orders":
			db = db.Where("order_id IN (?)", parentDB().Model(&ParentOrderItem{}).Select("order_id").Where("token_id = ?", f.TokenID))
		default:
			db = db.Where("token_id = ?", f.TokenID)
		}
	}
	if f.Status != "" {
		column := "status"
		if resource == "entries" {
			column = "action"
		}
		db = db.Where(column+" = ?", f.Status)
	}
	if f.Q != "" {
		switch resource {
		case "entries":
			db = db.Where("order_id LIKE ? OR note LIKE ? OR action = ?", f.pattern(), f.pattern(), f.Q)
		case "orders":
			db = db.Where("order_id LIKE ? OR action = ? OR order_id IN (?)", f.pattern(), f.Q, parentDB().Model(&ParentOrderItem{}).Select("order_id").Where("note LIKE ? OR mask LIKE ?", f.pattern(), f.pattern()))
		default:
			db = db.Where("order_id LIKE ?", f.pattern())
		}
	}
	return f.list(db, rows)
}

func (f ParentListFilter) pattern() string { return "%" + strings.TrimSpace(f.Q) + "%" }

func (f ParentListFilter) keys() (*ParentList, error) {
	db, err := f.base(&Token{}, true)
	if err != nil {
		return nil, err
	}
	if f.TokenID > 0 {
		db = db.Where("id = ?", f.TokenID)
	}
	if f.Archived {
		db = db.Where("archived = ?", true)
	} else {
		db = db.Where("(archived IS NULL OR archived = ?)", false)
	}
	db = f.searchParentAssets(db, true)
	now := common.GetTimestamp()
	status := gorm.Expr(`CASE WHEN managed_status <> '' AND managed_status <> 'active' THEN managed_status
		WHEN status = ? THEN 'paused'
		WHEN status = ? OR (expired_time != -1 AND expired_time <= ?) THEN 'expired'
		WHEN status = ? OR (remain_quota <= 0 AND unlimited_quota = ?) THEN 'exhausted'
		ELSE 'active' END`, common.TokenStatusDisabled, common.TokenStatusExpired, now, common.TokenStatusExhausted, false)
	db, err = f.filterKeyQuota(db, now)
	if err != nil {
		return nil, err
	}
	if f.Status != "" {
		db = db.Where("(?) = ?", status, f.Status)
	}
	// 同一条语句取得累计用量与在途，避免预扣或退款在分次读取之间提交。
	var keys []struct {
		Token
		DisplayStatus string
		LastUsedAt    int64
		Held          *int64
		Queued        bool
		WalletCovers  bool
	}
	// 最近消费取请求时间，排除充值、退款和补扣刷新 Token 时间的影响。
	columns := `tokens.*, ? AS display_status,
		(SELECT COALESCE(MAX(created_at), 0) FROM tasks WHERE token_id = tokens.id AND user_id = tokens.user_id) AS last_used_at,
		(?) AS held, EXISTS (SELECT 1 FROM parent_grants WHERE token_id = tokens.id AND parent_id = tokens.parent_id
		AND (status IN ? OR (status = ? AND COALESCE(result, '') = '')) AND expires_at > ?) AS queued`
	if !f.Root {
		columns += `, EXISTS (SELECT 1 FROM users WHERE id = tokens.user_id AND parent_id = tokens.parent_id AND quota >= tokens.remain_quota) AS wallet_covers`
	}
	db = db.Select(columns, status, pendingTokenTasks(parentDB()).Select("SUM(tasks.quota)"), []string{grantRegistered, grantAccepted}, grantDispatched, now)
	result, err := f.list(db, &keys)
	if err != nil {
		return nil, err
	}
	out := make([]ParentKeyView, 0, len(keys))
	var tokenIDs []int
	candidates := make(map[int]*Token)
	tokenIndex := make(map[int]int)
	for i, k := range keys {
		view := ParentKeyView{ID: k.Id, ParentID: k.ParentID, OrderID: k.ManagedOrder, Mask: k.ManagedMask, Note: k.Name, Group: k.ManagedGroup, Models: splitParentModels(k.ModelLimits), LowPoints: k.LowPoints, CreatedAt: k.CreatedTime, ExpiresAt: max(k.ExpiredTime, 0), RemainQuota: int64(k.RemainQuota), UsedQuota: int64(k.UsedQuota), Archived: k.Archived}
		tokenIDs = append(tokenIDs, k.Id)
		tokenIndex[k.Id] = i
		if k.ParentID == 0 {
			view.Mask = MaskTokenKey(k.Key)
		} else {
			if !f.Root {
				view.ParentReclaimStatus = &ParentReclaimStatus{}
				candidates[k.Id] = &keys[i].Token
			}
			view.LastUsedAt = k.LastUsedAt
			view.ConfigVersion, err = parentKeyConfigVersion(&k.Token)
			if err != nil {
				return nil, err
			}
			view.InFlight = k.Queued || k.Held != nil
			if k.Held != nil {
				view.HeldQuota = *k.Held
			}
			view.UsedQuota = max(0, view.UsedQuota-view.HeldQuota)
		}
		view.Status = k.DisplayStatus
		out = append(out, view)
	}
	// 日志库允许独立部署，按页核验用户和 Token 双重归属。
	if len(tokenIDs) > 0 {
		var usage []struct {
			TokenID, UserID int
			LastUsedAt      int64
		}
		if err := LOG_DB.Model(&Log{}).Select("token_id, user_id, MAX(created_at) AS last_used_at").
			Where("token_id IN ? AND type = ?", tokenIDs, LogTypeConsume).
			Group("token_id, user_id").Scan(&usage).Error; err != nil {
			return nil, err
		}
		for _, row := range usage {
			i, ok := tokenIndex[row.TokenID]
			if !ok || keys[i].UserId != row.UserID {
				continue
			}
			// 同一用户和 Key 的任何消费都阻止回收，创建时间只限制展示。
			delete(candidates, row.TokenID)
			if row.LastUsedAt >= keys[i].CreatedTime {
				out[i].LastUsedAt = max(out[i].LastUsedAt, row.LastUsedAt)
			}
		}
	}
	if len(candidates) > 0 {
		eligible, err := reclaimableParentKeys(parentDB(), candidates, false)
		if err != nil {
			return nil, err
		}
		for id := range eligible {
			i := tokenIndex[id]
			out[i].CanReclaim = keys[i].WalletCovers
			out[i].ReclaimWalletShortfall = !keys[i].WalletCovers
		}
	}
	result.Items = out
	return result, nil
}

func (f ParentListFilter) codes() (*ParentList, error) {
	db, err := f.base(&Redemption{}, true)
	if err != nil {
		return nil, err
	}
	db = f.searchParentAssets(db, false)
	if f.TokenID > 0 && f.Root {
		db = db.Where("target_token_id = ?", f.TokenID)
	}
	now := common.GetTimestamp()
	if f.Status != "" {
		status := `CASE WHEN status = 3 THEN 'redeemed' WHEN release_reason = 'expired' OR (status = 1 AND expired_time > 0 AND expired_time <= ?) THEN 'expired' WHEN status = 2 THEN 'void' ELSE 'pending' END`
		db = db.Where("("+status+") = ?", now, f.Status)
	}
	var codes []Redemption
	result, err := f.list(db, &codes)
	if err != nil {
		return nil, err
	}
	out := make([]ParentCodeView, 0, len(codes))
	for _, r := range codes {
		view := ParentCodeView{ID: r.Id, ParentID: r.ParentID, OrderID: r.ManagedOrder, Mask: MaskTokenKey(r.Key), Note: r.Name, Group: r.ManagedGroup, Quota: int64(r.Quota), CreatedAt: r.CreatedTime, ExpiresAt: r.ExpiredTime, ExtractedAt: r.ExtractedAt, RedeemedAt: r.RedeemedTime}
		if f.Root {
			view.TargetTokenID = r.TargetTokenID
			view.IssuerID = r.UserId
		}
		view.Refunded = r.Status == common.RedemptionCodeStatusDisabled && (r.ReleaseReason == "expired" || r.ReleaseReason == "void")
		switch {
		case r.Status == common.RedemptionCodeStatusUsed:
			view.Status = "redeemed"
		case r.ReleaseReason == "expired" || r.Status == common.RedemptionCodeStatusEnabled && r.ExpiredTime > 0 && r.ExpiredTime <= now:
			view.Status = "expired"
		case r.Status == common.RedemptionCodeStatusDisabled:
			view.Status = "void"
		default:
			view.Status = "pending"
		}
		out = append(out, view)
	}
	result.Items = out
	return result, nil
}
