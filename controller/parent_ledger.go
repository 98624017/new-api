package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func parentLedgerResult(c *gin.Context, result any, err error) {
	c.Header("Cache-Control", "no-store")
	if err == nil {
		common.ApiSuccess(c, result)
		return
	}
	if p, ok := c.Get("parent"); ok {
		if auditErr := p.(model.ParentPrincipal).RecordAudit(model.DB, "ledger.denied", c.FullPath(), "denied"); auditErr != nil {
			parentAccessFailure(c, auditErr)
			return
		}
	} else if c.GetInt("id") > 0 {
		if auditErr := model.RecordParentAudit(model.DB, c.GetInt("parent_target"), c.GetInt("id"), "ledger.denied", c.FullPath(), "denied"); auditErr != nil {
			parentAccessFailure(c, auditErr)
			return
		}
	}
	if errors.Is(err, model.ErrParentFrozen) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": err.Error()})
		return
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = model.ErrParentAsset
	}
	for _, reason := range []error{model.ErrParentRequest, model.ErrParentAsset, model.ErrParentKeyUsed, model.ErrParentWalletShortfall, model.ErrParentAmount, model.ErrParentDelivery, model.ErrParentOrder, model.ErrParentShortfall, model.ErrParentRate, model.ErrParentBlocked} {
		if errors.Is(err, reason) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "message": reason.Error()})
			return
		}
	}
	parentAccessFailure(c, err)
}

func readParentLedger(c *gin.Context, req any) bool {
	if common.DecodeJsonStrict(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20), req) != nil {
		parentLedgerResult(c, nil, model.ErrParentRequest)
		return false
	}
	return true
}

func ParentPrepare(c *gin.Context) {
	var in model.ParentOrderInput
	if !readParentLedger(c, &in) {
		return
	}
	o, err := model.PrepareParentOrder(c.MustGet("parent").(model.ParentPrincipal), in)
	parentLedgerResult(c, o, err)
}

func ParentCommit(c *gin.Context) {
	var in struct {
		OrderID  string `json:"order_id"`
		Password string `json:"password"`
	}
	if !readParentLedger(c, &in) {
		return
	}
	o, err := model.CommitParentOrder(c.MustGet("parent").(model.ParentPrincipal), in.OrderID, in.Password)
	parentLedgerResult(c, o, err)
}

func ParentOrderDetail(c *gin.Context) {
	o, err := model.LookupParentOrder(c.MustGet("parent").(model.ParentPrincipal).ParentID, c.Param("order_id"))
	parentLedgerResult(c, o, err)
}

func ParentCloseOrder(c *gin.Context) {
	var in struct {
		OrderID string `json:"order_id"`
	}
	if !readParentLedger(c, &in) {
		return
	}
	o, err := model.CloseParentOrder(c.MustGet("parent").(model.ParentPrincipal), in.OrderID)
	parentLedgerResult(c, o, err)
}

func ParentExtract(c *gin.Context) {
	var in model.ParentExtraction
	if !readParentLedger(c, &in) {
		return
	}
	items, err := model.ExtractParentOrder(c.MustGet("parent").(model.ParentPrincipal), in)
	parentLedgerResult(c, gin.H{"items": items}, err)
}

func ParentAdjust(c *gin.Context) {
	var in model.ParentAdjustment
	if !readParentLedger(c, &in) {
		return
	}
	parentLedgerResult(c, nil, model.AdjustParentBalance(c.GetInt("id"), in))
}

func ParentReconcile(c *gin.Context) {
	var in struct {
		ParentID int `json:"parent_id"`
	}
	if !readParentLedger(c, &in) {
		return
	}
	parentLedgerResult(c, nil, model.ReconcileParentLedger(in.ParentID, c.GetInt("id")))
}

func parentReportID(c *gin.Context, root bool) int {
	if !root {
		if c.Query("parent_id") != "" {
			return -1
		}
		return c.MustGet("parent").(model.ParentPrincipal).ParentID
	}
	id, err := strconv.Atoi(c.DefaultQuery("parent_id", "0"))
	if err != nil {
		return -1
	}
	return id
}

func ParentSummary(root bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := parentReportID(c, root)
		if id <= 0 {
			parentLedgerResult(c, nil, model.ErrParentRequest)
			return
		}
		summary, err := model.GetParentSummary(id)
		parentLedgerResult(c, summary, err)
	}
}

func ParentReport(resource string, root bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		f := model.ParentListFilter{ParentID: parentReportID(c, root), Root: root, Source: c.Query("source"), Q: c.Query("q"), Status: c.Query("status"), Batch: c.Query("batch"), Model: c.Query("model"), Page: 1, Limit: 50}
		f.MinQuota, f.MaxQuota = c.Query("min_quota"), c.Query("max_quota")
		if f.ParentID < 0 {
			parentLedgerResult(c, nil, model.ErrParentRequest)
			return
		}
		for name, target := range map[string]*bool{"low_balance": &f.LowBalance, "archived": &f.Archived} {
			raw := c.Query(name)
			if raw != "" && raw != "0" && raw != "1" {
				parentLedgerResult(c, nil, model.ErrParentRequest)
				return
			}
			*target = raw == "1"
		}
		for name, target := range map[string]*int{"page": &f.Page, "limit": &f.Limit, "token_id": &f.TokenID} {
			if val := c.Query(name); val != "" {
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 {
					parentLedgerResult(c, nil, model.ErrParentRequest)
					return
				}
				*target = n
			}
		}
		for name, target := range map[string]*int64{"from": &f.From, "to": &f.To} {
			if val := c.Query(name); val != "" {
				n, err := strconv.ParseInt(val, 10, 64)
				if err != nil {
					parentLedgerResult(c, nil, model.ErrParentRequest)
					return
				}
				*target = n
			}
		}
		result, err := f.List(resource)
		parentLedgerResult(c, result, err)
	}
}
