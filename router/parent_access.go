package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func registerParentRoutes(api *gin.RouterGroup) {
	portal := api.Group("/parent", middleware.ParentAccess())
	portal.GET("/session", controller.ParentSession)
	portal.POST("/check", controller.ParentSession)
	portal.POST("/logout", controller.ParentLogout)
	portal.POST("/password", controller.ParentPassword)
	portal.POST("/funds-lock", controller.ParentLockFunds)

	root := api.Group("/root/parent", middleware.RootAuth(), controller.ParentRootSession)
	root.POST("/authorize", middleware.CriticalRateLimit(), controller.ParentRootAuthorize)
	root.POST("/order-prepare", middleware.CriticalRateLimit(), controller.ParentRootPrepare)
	root.Use(controller.RequireParentRootAction)
	root.GET("/accounts", controller.ParentAccounts)
	root.GET("/audit", controller.ParentAuditLog)
	root.GET("/entrances", controller.ParentEntrances)
	root.GET("/channels", controller.ParentClientChannels)
	root.POST("/create", controller.ParentCreate)
	root.POST("/update", controller.ParentUpdate)
	root.POST("/sync", controller.ParentSync)
	root.POST("/setup-code", controller.ParentSetupCode)
	root.POST("/entrance", controller.ParentSaveEntrance)
	root.POST("/binding", controller.ParentBindChannel)
	registerParentLedgerRoutes(portal, root)
}
