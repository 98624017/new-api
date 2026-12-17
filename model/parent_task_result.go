package model

import "gorm.io/gorm"

type ParentTaskResult struct {
	Result        string
	FailureReason string
	TokenID       int
}

func ParentGrantResults(ids []string) (map[string]ParentTaskResult, error) {
	out := make(map[string]ParentTaskResult, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []ParentGrant
	if err := parentDB().Select("task_id", "token_id", "result", "failure_reason").Where("task_id IN ? AND result <> ?", ids, "").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.TaskID] = ParentTaskResult{Result: row.Result, FailureReason: row.FailureReason, TokenID: row.TokenID}
	}
	return out, nil
}

// 网关结果只用于展示，不驱动结算。失败原因限定为枚举，不能把原始响应写进报表。
func RecordParentGrantResult(in ParentTaskControlRequest) (*ParentTaskIdentity, error) {
	if !validParentImageID.MatchString(in.TaskID) {
		return nil, errParentGrant
	}
	switch in.Result {
	case "succeeded":
		if in.FailureReason != "" {
			return nil, errParentGrant
		}
	case "uncertain":
		if in.FailureReason != "transport_unknown" {
			return nil, errParentGrant
		}
	case "failed":
		switch in.FailureReason {
		case "invalid_request", "upstream_rate_limited", "insufficient_balance", "grant_denied", "auth_failed", "upstream_error", "safety_blocked":
		default:
			return nil, errParentGrant
		}
	default:
		return nil, errParentGrant
	}
	var g ParentGrant
	err := parentDB().Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("task_id = ?", in.TaskID).First(&g).Error; err != nil {
			return err
		}
		if g.Status != grantDispatched && !(g.Status == grantCancelled && in.Result == "failed") {
			return errParentGrant
		}
		if g.Result == in.Result && g.FailureReason == in.FailureReason {
			return nil
		}
		if g.Result != "" {
			return errParentGrant
		}
		res := tx.Model(&g).Where("status = ? AND (result IS NULL OR result = ?)", g.Status, "").
			Updates(map[string]any{"result": in.Result, "failure_reason": in.FailureReason})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errParentGrant
		}
		return nil
	})
	return &ParentTaskIdentity{Kind: "managed", TokenID: g.TokenID, Version: g.CredentialVersion, State: in.Result}, err
}
