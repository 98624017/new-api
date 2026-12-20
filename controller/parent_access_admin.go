package controller

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var parentBindingID = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,64}$`)

func parentPage(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if page <= 0 || page > 1000000 {
		page = 1
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	return (page - 1) * limit, limit
}

type parentAccountListItem struct {
	model.ParentAccount
	AvailableQuota int64 `json:"available_quota,string"`
	FundsReady     bool  `json:"funds_ready"`
}

func ParentAccounts(c *gin.Context) {
	var accounts []model.ParentAccount
	var total int64
	offset, limit := parentPage(c)
	query := model.DB.Model(&model.ParentAccount{})
	if id := parentReportID(c, true); id < 0 {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	} else if c.Query("parent_id") != "" {
		query = query.Where("id = ?", id)
	}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		query = query.Where("name LIKE ? OR email = ?", "%"+q+"%", model.NormalizeEmail(q))
	}
	if err := query.Count(&total).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	if err := query.Order("id DESC").Limit(limit).Offset(offset).Find(&accounts).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	availableByID := make(map[int]int64, len(accounts))
	if len(accounts) > 0 {
		ids := make([]int, len(accounts))
		for i, a := range accounts {
			ids[i] = a.ID
		}
		var balances []model.ParentBalance
		if err := model.DB.Select("parent_id", "available_quota").Where("parent_id IN ?", ids).Find(&balances).Error; err != nil {
			parentAccessFailure(c, err)
			return
		}
		for _, b := range balances {
			availableByID[b.ParentID] = b.AvailableQuota
		}
	}
	items := make([]parentAccountListItem, len(accounts))
	for i, a := range accounts {
		items[i] = parentAccountListItem{
			ParentAccount:  a,
			AvailableQuota: availableByID[a.ID],
			FundsReady:     a.PasswordHash != "",
		}
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}

func ParentAuditLog(c *gin.Context) {
	var items []model.ParentAudit
	var total int64
	offset, limit := parentPage(c)
	query := model.DB.Model(&model.ParentAudit{})
	if id := parentReportID(c, true); id < 0 {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	} else if c.Query("parent_id") != "" {
		query = query.Where("parent_id = ?", id)
	}
	if err := query.Count(&total).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	if err := query.Order("id DESC").Limit(limit).Offset(offset).Find(&items).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": items, "total": total})
}

func syncParentResponse(c *gin.Context, a *model.ParentAccount) {
	client := service.NewParentAccessClient()
	if err := client.Sync(c.Request.Context(), a); err != nil {
		if err := model.RecordParentAudit(model.DB, a.ID, c.GetInt("id"), "parent.sync", "", "pending"); err != nil {
			parentAccessFailure(c, err)
			return
		}
	}
	if err := model.DB.First(a, a.ID).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	if a.PendingChannelID != "" && !a.ChannelConflict && a.AccessEnabled() {
		req, err := a.PendingBinding()
		if err != nil {
			parentAccessFailure(c, err)
			return
		}
		if _, err := client.Bind(c.Request.Context(), req); err != nil && !errors.Is(err, model.ErrParentChanged) {
			if err := model.RecordParentAudit(model.DB, a.ID, req.ActorID, "parent.binding", req.RequestID, "pending"); err != nil {
				parentAccessFailure(c, err)
				return
			}
		}
		if err := model.DB.First(a, a.ID).Error; err != nil {
			parentAccessFailure(c, err)
			return
		}
	}
	common.ApiSuccess(c, a)
}

func ParentCreate(c *gin.Context) {
	var profile model.ParentProfile
	if c.ShouldBindJSON(&profile) != nil {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	a, err := model.CreateParentAccount(c.GetInt("id"), profile)
	if err != nil {
		parentAccessFailure(c, err)
		return
	}
	syncParentResponse(c, a)
}

func ParentUpdate(c *gin.Context) {
	var req model.ParentChange
	if c.ShouldBindJSON(&req) != nil {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	a, err := model.UpdateParentAccount(c.GetInt("id"), req)
	if err != nil {
		parentAccessFailure(c, err)
		return
	}
	syncParentResponse(c, a)
}

func ParentSync(c *gin.Context) {
	var req struct {
		ParentID int `json:"parent_id"`
		Version  int `json:"version"`
	}
	if c.ShouldBindJSON(&req) != nil || req.ParentID <= 0 || req.Version <= 0 {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	var a model.ParentAccount
	if err := model.DB.Where("id = ? AND version = ?", req.ParentID, req.Version).Take(&a).Error; err != nil {
		parentAccessFailure(c, err)
		return
	}
	syncParentResponse(c, &a)
}

func ParentSetupCode(c *gin.Context) {
	var req struct {
		ParentID int  `json:"parent_id"`
		Verified bool `json:"verified"`
		Version  int  `json:"version"`
	}
	if c.ShouldBindJSON(&req) != nil || req.ParentID <= 0 || !req.Verified {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	code, expires, err := model.IssueParentSetupCode(req.ParentID, req.Version, c.GetInt("id"))
	if err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"code": code, "expires_at": expires})
}

func ParentEntrances(c *gin.Context) {
	origin := model.ParentManageOrigin()
	entries := []model.ParentEntrance{}
	if origin != "" {
		if err := model.DB.Where("origin = ?", origin).Find(&entries).Error; err != nil {
			parentAccessFailure(c, err)
			return
		}
	}
	common.ApiSuccess(c, gin.H{"configured_origin": origin, "items": entries, "total": len(entries)})
}

func ParentSaveEntrance(c *gin.Context) {
	var req model.ParentEntrance
	if c.ShouldBindJSON(&req) != nil || req.Version < 0 {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	req.UpdatedAt = 0
	if err := model.SetParentEntrance(c.GetInt("id"), req); err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func ParentClientChannels(c *gin.Context) {
	offset, limit := parentPage(c)
	data, err := service.NewParentAccessClient().Channels(c.Request.Context(), c.GetInt("id"), c.Query("q"), offset, limit)
	if err != nil {
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, data)
}

func ParentBindChannel(c *gin.Context) {
	var req model.ParentBindingRequest
	if c.ShouldBindJSON(&req) != nil || !parentBindingID.MatchString(req.RequestID) ||
		strings.TrimSpace(req.ChannelID) == "" || len(req.ChannelID) > 128 || req.ParentID < 0 || req.ExpectedVersion < 0 {
		parentAccessFailure(c, model.ErrParentInvalid)
		return
	}
	req.ActorID, req.Version, req.CreatedAt = c.GetInt("id"), 0, 0
	version, err := service.NewParentAccessClient().Bind(c.Request.Context(), req)
	if err != nil {
		if auditErr := model.RecordParentAudit(model.DB, req.ParentID, req.ActorID, "parent.binding", req.RequestID, "failed"); auditErr != nil {
			parentAccessFailure(c, auditErr)
			return
		}
		parentAccessFailure(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"version": version})
}
