package model

import (
	"encoding/json"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

type logOperatorSnapshot struct {
	userID    int
	other     map[string]json.RawMessage
	adminInfo map[string]json.RawMessage
}

func readLogOperator(log *Log) (logOperatorSnapshot, bool) {
	var operator logOperatorSnapshot
	if log.Type != LogTypeManage || log.Other == "" {
		return operator, false
	}
	if err := common.UnmarshalJsonStr(log.Other, &operator.other); err != nil {
		return operator, false
	}
	if err := common.Unmarshal(operator.other["admin_info"], &operator.adminInfo); err != nil {
		return operator, false
	}
	var adminID json.Number
	if err := common.Unmarshal(operator.adminInfo["admin_id"], &adminID); err != nil {
		return operator, false
	}
	userID, err := strconv.Atoi(adminID.String())
	operator.userID = userID
	return operator, err == nil && userID > 0
}

func (operator logOperatorSnapshot) withUsername(username string) (string, error) {
	if recorded, ok := operator.adminInfo["admin_username"]; ok {
		operator.adminInfo["recorded_admin_username"] = recorded
	}
	current, err := common.Marshal(username)
	if err != nil {
		return "", err
	}
	operator.adminInfo["admin_username"] = current
	adminInfo, err := common.Marshal(operator.adminInfo)
	if err != nil {
		return "", err
	}
	operator.other["admin_info"] = adminInfo
	other, err := common.Marshal(operator.other)
	return string(other), err
}

func applyCurrentRootLogUsernames(logs []*Log) error {
	userIDs := types.NewSet[int]()
	operators := make(map[*Log]logOperatorSnapshot)
	for _, log := range logs {
		if log.UserId > 0 {
			userIDs.Add(log.UserId)
		}
		// 旧管理记录的归属者可能是被操作用户，详情按管理员 ID 查找。
		if operator, ok := readLogOperator(log); ok {
			operators[log] = operator
			userIDs.Add(operator.userID)
		}
	}
	if userIDs.Len() == 0 {
		return nil
	}
	var users []struct {
		Id       int
		Username string
	}
	if err := DB.Model(&User{}).Select("id", "username").Where("id IN ? AND role = ?", userIDs.Items(), common.RoleRootUser).Find(&users).Error; err != nil {
		return err
	}
	usernames := make(map[int]string, len(users))
	for _, user := range users {
		usernames[user.Id] = user.Username
	}
	for _, log := range logs {
		if username := usernames[log.UserId]; username != "" && username != log.Username {
			log.RecordedUsername = log.Username
			log.Username = username
		}
	}
	for log, operator := range operators {
		username := usernames[operator.userID]
		if username == "" {
			continue
		}
		var recorded string
		if err := common.Unmarshal(operator.adminInfo["admin_username"], &recorded); err == nil && recorded == username {
			continue
		}
		other, err := operator.withUsername(username)
		if err != nil {
			return err
		}
		log.Other = other
	}
	return nil
}
