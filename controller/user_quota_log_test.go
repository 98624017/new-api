package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManageUserQuotaAdditionInPersonalLogs(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	settings := operation_setting.GetGeneralSetting()
	previousDisplayType := settings.QuotaDisplayType
	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	t.Cleanup(func() { settings.QuotaDisplayType = previousDisplayType })

	admin := model.User{Id: 1, Username: "quota-admin", Role: common.RoleAdminUser, AffCode: "ADMN"}
	recipient := model.User{Id: 160, Username: "recipient", Role: common.RoleCommonUser, AffCode: "RCPT"}
	otherUser := model.User{Id: 16, Username: "other", Role: common.RoleCommonUser, AffCode: "OTHR"}
	require.NoError(t, db.Create(&[]model.User{admin, recipient, otherUser}).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId:    recipient.Id,
		CreatedAt: 1,
		Type:      model.LogTypeConsume,
		Content:   "Earlier usage",
	}).Error)

	const adminIP = "192.0.2.12"
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/user/manage", ManageRequest{
		Id: recipient.Id, Action: "add_quota", Value: 400, Mode: "add",
	}, admin.Id)
	ctx.Set("role", admin.Role)
	ctx.Set("username", admin.Username)
	ctx.Request.RemoteAddr = adminIP + ":12345"
	ManageUser(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	type logPage struct {
		Items []model.Log `json:"items"`
		Total int         `json:"total"`
	}
	getLogs := func(path string, userID int, handler gin.HandlerFunc) logPage {
		t.Helper()
		ctx, recorder := newAuthenticatedContext(t, http.MethodGet, path, nil, userID)
		handler(ctx)
		require.Equal(t, http.StatusOK, recorder.Code)
		response := decodeAPIResponse(t, recorder)
		require.True(t, response.Success, response.Message)
		var page logPage
		require.NoError(t, common.Unmarshal(response.Data, &page))
		return page
	}

	adminPage := getLogs("/api/log/?type=3", admin.Id, GetAllLogs)
	assert.Equal(t, 1, adminPage.Total)
	require.Len(t, adminPage.Items, 1)
	audit := adminPage.Items[0]
	assert.Equal(t, admin.Id, audit.UserId)
	assert.Equal(t, admin.Username, audit.Username)
	assert.Equal(t, adminIP, audit.Ip)
	assert.Contains(t, audit.Other, `"admin_info"`)

	page := getLogs("/api/log/self?type=3", recipient.Id, GetUserLogs)
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	visible := page.Items[0]
	assert.Equal(t, recipient.Id, visible.UserId)
	assert.Equal(t, model.LogTypeManage, visible.Type)
	assert.Equal(t, audit.CreatedAt, visible.CreatedAt)
	assert.Contains(t, visible.Content, "400 点额度")
	assert.NotEqual(t, admin.Username, visible.Username)
	assert.Empty(t, visible.Ip)
	assert.JSONEq(t, `{"op":{"action":"user.quota_add","params":{"quota":"400 点额度"}}}`, visible.Other)

	page = getLogs("/api/log/self?type=0&page_size=1", recipient.Id, GetUserLogs)
	assert.Equal(t, 2, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, visible.Content, page.Items[0].Content)

	page = getLogs("/api/log/self?type=0&start_timestamp=2", recipient.Id, GetUserLogs)
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, visible.Content, page.Items[0].Content)

	page = getLogs("/api/log/self?type=0&end_timestamp=1", recipient.Id, GetUserLogs)
	assert.Equal(t, 1, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "Earlier usage", page.Items[0].Content)

	page = getLogs("/api/log/self?type=0", otherUser.Id, GetUserLogs)
	assert.Zero(t, page.Total)
	assert.Empty(t, page.Items)

	recordManageAuditFor(ctx, recipient.Id, "user.quota_subtract", map[string]any{"quota": "200 点额度"})
	model.RecordOperationAuditLog(recipient.Id, "Increased user quota by 800 点额度", adminIP, "user.quota_add",
		map[string]any{"quota": "800 点额度"}, map[string]any{"admin_id": admin.Id}, nil)

	page = getLogs("/api/log/self?type=3", recipient.Id, GetUserLogs)
	assert.Equal(t, 2, page.Total)
	require.Len(t, page.Items, 2)
	assert.Contains(t, page.Items[0].Content, "800 点额度")
	assert.Empty(t, page.Items[0].Ip)
	assert.Equal(t, visible.RequestId, page.Items[1].RequestId)
}
