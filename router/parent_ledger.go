package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/gin-gonic/gin"
)

func registerParentLedgerRoutes(portal, root *gin.RouterGroup) {
	for _, resource := range []string{"keys", "codes", "orders", "entries", "tasks"} {
		portal.GET("/"+resource, controller.ParentReport(resource, false))
		root.GET("/"+resource, controller.ParentReport(resource, true))
	}
	portal.GET("/summary", controller.ParentSummary(false))
	root.GET("/summary", controller.ParentSummary(true))
	portal.POST("/orders/prepare", controller.ParentPrepare)
	portal.POST("/orders/commit", controller.ParentCommit)
	portal.POST("/orders/close", controller.ParentCloseOrder)
	portal.POST("/orders/extract", controller.ParentExtract)
	portal.POST("/key-copy", controller.ParentCopyKey)
	portal.GET("/orders/:order_id", controller.ParentOrderDetail)
	root.GET("/order", controller.ParentRootOrder)
	root.POST("/order-commit", controller.ParentRootCommit)
	root.POST("/order-close", controller.ParentRootClose)
	root.POST("/key-copy", controller.ParentRootCopyKey)
	root.POST("/adjust", controller.ParentAdjust)
	root.POST("/reconcile", controller.ParentReconcile)
}
