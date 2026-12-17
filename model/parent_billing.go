package model

import "gorm.io/gorm"

// 原生异步任务先扣 Token，终态结算时再记差额。只按稳定 Token 和钱包双重归属统计在途。
func pendingTokenTasks(tx *gorm.DB) *gorm.DB {
	return tx.Model(&Task{}).Where("tasks.token_id = tokens.id AND tasks.user_id = tokens.user_id").
		Where("tasks.status NOT IN ?", []TaskStatus{TaskStatusSuccess, TaskStatusFailure})
}

// 同一条查询取得余额和预扣，避免终态事务在两次读取之间提交。
func GetManagedBillingToken(id int) (*Token, int64, error) {
	var row struct {
		Token
		HeldQuota int64
	}
	err := parentDB().Model(&Token{}).Select("tokens.*, (?) AS held_quota",
		pendingTokenTasks(parentDB()).Select("COALESCE(SUM(tasks.quota), 0)")).
		Where("tokens.id = ? AND tokens.parent_id > 0", id).Take(&row).Error
	if err != nil {
		return nil, 0, err
	}
	if row.HeldQuota < 0 {
		return nil, 0, ErrParentAmount
	}
	return &row.Token, row.HeldQuota, nil
}
