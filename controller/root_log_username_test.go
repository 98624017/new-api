package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminLogsDisplayCurrentRootUsername(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	root := model.User{Id: 1, Username: "root-before", Role: common.RoleRootUser, AffCode: "ROOT"}
	recipient := model.User{Id: 2, Username: "recipient", Role: common.RoleCommonUser, AffCode: "RCPT"}
	admin := model.User{Id: 3, Username: "admin-now", Role: common.RoleAdminUser, AffCode: "ADMN"}
	require.NoError(t, db.Create(&[]model.User{root, recipient, admin}).Error)

	cases := []struct {
		name             string
		log              model.Log
		username         string
		recordedUsername string
		other            string
	}{
		{
			name: "root audit",
			log: model.Log{UserId: root.Id, CreatedAt: 1, Type: model.LogTypeManage, Username: root.Username,
				Other: `{"op":{"action":"option.update","params":{"key":"example"}},"admin_info":{"admin_id":1,"admin_username":"root-before","auth_method":"session"}}`},
			username:         "root-after",
			recordedUsername: "root-before",
			other:            `{"op":{"action":"option.update","params":{"key":"example"}},"admin_info":{"admin_id":1,"admin_username":"root-after","recorded_admin_username":"root-before","auth_method":"session"}}`,
		},
		{
			name: "root usage",
			log: model.Log{UserId: root.Id, CreatedAt: 2, Type: model.LogTypeConsume, Username: root.Username,
				Other: `{"model_ratio":1}`},
			username:         "root-after",
			recordedUsername: "root-before",
			other:            `{"model_ratio":1}`,
		},
		{
			name: "legacy audit belongs to recipient",
			log: model.Log{UserId: recipient.Id, CreatedAt: 3, Type: model.LogTypeManage, Username: recipient.Username,
				Other: `{"admin_info":{"admin_id":"1","admin_username":"root-before"}}`},
			username: "recipient",
			other:    `{"admin_info":{"admin_id":"1","admin_username":"root-after","recorded_admin_username":"root-before"}}`,
		},
		{
			name: "ordinary administrator",
			log: model.Log{UserId: admin.Id, CreatedAt: 4, Type: model.LogTypeManage, Username: "admin-before",
				Other: `{"admin_info":{"admin_id":3,"admin_username":"admin-before"}}`},
			username: "admin-before",
			other:    `{"admin_info":{"admin_id":3,"admin_username":"admin-before"}}`,
		},
		{
			name: "legacy audit has no recorded administrator ID",
			log: model.Log{UserId: recipient.Id, CreatedAt: 5, Type: model.LogTypeManage, Username: recipient.Username,
				Other: `{"admin_info":{"admin_username":"root-before"}}`},
			username: "recipient",
			other:    `{"admin_info":{"admin_username":"root-before"}}`,
		},
	}
	for i := range cases {
		require.NoError(t, db.Create(&cases[i].log).Error)
	}
	require.NoError(t, db.Model(&root).Update("username", "root-after").Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/log/?page_size=10", nil, root.Id)
	GetAllLogs(ctx)
	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)

	type logItem struct {
		Id               int    `json:"id"`
		UserId           int    `json:"user_id"`
		Username         string `json:"username"`
		RecordedUsername string `json:"recorded_username"`
		Other            string `json:"other"`
	}
	var page struct {
		Items []logItem `json:"items"`
		Total int       `json:"total"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &page))
	require.Equal(t, len(cases), page.Total)
	require.Len(t, page.Items, len(cases))
	items := make(map[int]logItem, len(page.Items))
	for _, item := range page.Items {
		items[item.Id] = item
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item, ok := items[tc.log.Id]
			require.True(t, ok)
			assert.Equal(t, tc.log.UserId, item.UserId)
			assert.Equal(t, tc.username, item.Username)
			assert.Equal(t, tc.recordedUsername, item.RecordedUsername)
			assert.JSONEq(t, tc.other, item.Other)

			var stored model.Log
			require.NoError(t, db.First(&stored, tc.log.Id).Error)
			assert.Equal(t, tc.log.Username, stored.Username)
			assert.Equal(t, tc.log.Other, stored.Other)
		})
	}
}
