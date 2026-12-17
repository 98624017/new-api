package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

type rootParentTarget struct {
	ParentID int `json:"parent_id"`
	Version  int `json:"version"`
}

func (target rootParentTarget) principal(c *gin.Context, prepare bool) (model.ParentPrincipal, bool) {
	c.Set("parent_target", target.ParentID)
	sid, err := channelKeySessionID(c, prepare)
	if err == nil && prepare {
		err = sessions.Default(c).Save()
	}
	if err != nil {
		parentRootProofFailure(c, err)
		return model.ParentPrincipal{}, false
	}
	p, err := model.ParentRootPrincipal(c.GetInt("id"), sid, target.ParentID, target.Version)
	if err != nil {
		parentLedgerResult(c, nil, err)
		return model.ParentPrincipal{}, false
	}
	c.Set("parent", p)
	return p, true
}

// 核对页只登记待确认单。提交和取密仍由 RequireParentRootAction 分别消费本人证明。
func ParentRootPrepare(c *gin.Context) {
	site := c.GetHeader("Sec-Fetch-Site")
	if c.ContentType() != "application/json" || c.GetHeader("X-Requested-With") != "XMLHttpRequest" ||
		(site != "" && site != "same-origin") || c.Request.URL.RawQuery != "" {
		parentRootDenied(c)
		return
	}
	var in struct {
		rootParentTarget
		model.ParentOrderInput
	}
	if !readParentLedger(c, &in) {
		return
	}
	p, ok := in.principal(c, true)
	if !ok {
		return
	}
	o, err := model.PrepareParentOrder(p, in.ParentOrderInput)
	parentLedgerResult(c, o, err)
}

func ParentRootOrder(c *gin.Context) {
	o, err := model.LookupParentOrder(parentReportID(c, true), c.Query("order_id"))
	parentLedgerResult(c, o, err)
}

type rootParentOrder struct {
	rootParentTarget
	OrderID string `json:"order_id"`
}

func ParentRootCommit(c *gin.Context) {
	var in rootParentOrder
	if !readParentLedger(c, &in) {
		return
	}
	p, ok := in.principal(c, false)
	if !ok {
		return
	}
	o, err := model.CommitParentOrder(p, in.OrderID, "")
	parentLedgerResult(c, o, err)
}

func ParentRootClose(c *gin.Context) {
	var in rootParentOrder
	if !readParentLedger(c, &in) {
		return
	}
	p, ok := in.principal(c, false)
	if !ok {
		return
	}
	o, err := model.CloseParentOrder(p, in.OrderID)
	parentLedgerResult(c, o, err)
}

type parentCopyTarget struct {
	TokenID       int    `json:"token_id"`
	ConfigVersion string `json:"config_version"`
}

func ParentRootCopyKey(c *gin.Context) {
	var in struct {
		rootParentTarget
		parentCopyTarget
	}
	if !readParentLedger(c, &in) {
		return
	}
	p, ok := in.principal(c, false)
	if !ok {
		return
	}
	key, err := model.CopyParentKey(p, in.TokenID, in.ConfigVersion, "")
	parentLedgerResult(c, key, err)
}

func ParentCopyKey(c *gin.Context) {
	var in struct {
		parentCopyTarget
		Password string `json:"password"`
	}
	c.Header("Cache-Control", "private, no-store")
	if !readParentLedger(c, &in) {
		return
	}
	key, err := model.CopyParentKey(c.MustGet("parent").(model.ParentPrincipal), in.TokenID, in.ConfigVersion, in.Password)
	parentLedgerResult(c, key, err)
}
