package model

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"gorm.io/gorm"
)

type Redemption struct {
	Id            int            `json:"id"`
	UserId        int            `json:"user_id"`
	Key           string         `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status        int            `json:"status" gorm:"default:1"`
	Name          string         `json:"name" gorm:"index"`
	Quota         int            `json:"quota" gorm:"type:bigint;default:100"`
	CreatedTime   int64          `json:"created_time" gorm:"bigint"`
	RedeemedTime  int64          `json:"redeemed_time" gorm:"bigint"`
	Count         int            `json:"count" gorm:"-:all"` // only for api request
	UsedUserId    int            `json:"used_user_id"`
	DeletedAt     gorm.DeletedAt `gorm:"index"`
	ExpiredTime   int64          `json:"expired_time" gorm:"bigint"` // 过期时间，0 表示不过期
	ParentID      int            `json:"-" gorm:"index;default:0"`
	ManagedOrder  string         `json:"-" gorm:"size:64;index"`
	ManagedGroup  string         `json:"-" gorm:"size:64"`
	TargetTokenID int            `json:"-" gorm:"index;default:0"`
	ExtractedAt   int64          `json:"-" gorm:"type:bigint;default:0"`
	ReleaseReason string         `json:"-" gorm:"size:16"`
}

func GetAllRedemptions(startIdx int, num int) (redemptions []*Redemption, total int64, err error) {
	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 获取总数
	err = tx.Model(&Redemption{}).Where("parent_id = 0").Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = tx.Where("parent_id = 0").Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func SearchRedemptions(keyword string, status string, startIdx int, num int) (redemptions []*Redemption, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&Redemption{}).Where("parent_id = 0")

	if keyword != "" {
		if id, err := strconv.Atoi(keyword); err == nil {
			query = query.Where("id = ? OR name LIKE ?", id, keyword+"%")
		} else {
			query = query.Where("name LIKE ?", keyword+"%")
		}
	}

	if status != "" {
		now := common.GetTimestamp()
		switch status {
		case "expired":
			query = query.Where(
				"status = ? AND expired_time != 0 AND expired_time < ?",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusEnabled):
			query = query.Where(
				"status = ? AND (expired_time = 0 OR expired_time >= ?)",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusDisabled):
			query = query.Where("status = ?", common.RedemptionCodeStatusDisabled)
		case strconv.Itoa(common.RedemptionCodeStatusUsed):
			query = query.Where("status = ?", common.RedemptionCodeStatusUsed)
		}
	}

	// Get total count
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated data
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func GetRedemptionById(id int) (*Redemption, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	var err error = nil
	err = DB.First(&redemption, "id = ? AND parent_id = 0", id).Error
	return &redemption, err
}

func defaultRedemptionLogContent(redemption *Redemption) string {
	return fmt.Sprintf("通过兑换码充值 %s，兑换码ID %d", logger.LogQuota(redemption.Quota), redemption.Id)
}

func Redeem(key string, userId int) (quota int, err error) {
	if key == "" {
		return 0, errors.New("未提供兑换码")
	}
	if userId == 0 {
		return 0, errors.New("无效的 user id")
	}
	redemption := &Redemption{}

	var user User
	snapshot := captureNativeCredit(userId, "")
	defer snapshot.release()
	keyCol := "`key`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		keyCol = `"key"`
	}
	common.RandomSleep()
	err = parentDB().Transaction(func(tx *gorm.DB) error {
		err := lockForUpdate(tx).Where(keyCol+" = ? AND parent_id = 0", key).First(redemption).Error
		if err != nil {
			return errors.New("无效的兑换码")
		}
		if redemption.Status != common.RedemptionCodeStatusEnabled {
			return errors.New("该兑换码已被使用")
		}
		if redemption.ExpiredTime != 0 && redemption.ExpiredTime < common.GetTimestamp() {
			return errors.New("该兑换码已过期")
		}
		// Compare-and-swap on status: only the transaction that flips
		// enabled -> used may credit quota, so a concurrent redeem of the
		// same code loses here even without a row lock (e.g. on SQLite).
		result := tx.Model(&Redemption{}).
			Where("id = ? AND status = ?", redemption.Id, common.RedemptionCodeStatusEnabled).
			Updates(map[string]interface{}{
				"redeemed_time": common.GetTimestamp(),
				"status":        common.RedemptionCodeStatusUsed,
				"used_user_id":  userId,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errors.New("该兑换码已被使用")
		}
		if err := creditNativeWallet(tx, userId, int64(redemption.Quota)); err != nil {
			return err
		}
		return tx.Select("username").First(&user, userId).Error
	})
	if err != nil {
		common.SysError("redemption failed: " + err.Error())
		return 0, ErrRedeemFailed
	}
	snapshot.sync(userId, int64(redemption.Quota), nil)
	recordNamedLog(userId, user.Username, LogTypeTopup, defaultRedemptionLogContent(redemption))
	return redemption.Quota, nil
}

func RedeemByToken(key string, userId int, tokenId int, tokenKey string) (quota int, err error) {
	return RedeemByTokenAttempt(key, userId, tokenId, tokenKey, "")
}

func (redemption *Redemption) Insert() error {
	var err error
	err = DB.Create(redemption).Error
	return err
}

// 平台旧码兑入受管 Key 后也是来源凭证。条件随写入执行，防止核销前打开的运营页面重新启用旧码。
func mutableRedemptions() *gorm.DB {
	managedTarget := DB.Model(&Token{}).Select("1").Where("tokens.id = redemptions.target_token_id AND tokens.parent_id > 0")
	return DB.Where("parent_id = 0 AND NOT EXISTS (?)", managedTarget)
}

func (redemption *Redemption) updateNative(fields ...string) error {
	if redemption.Id <= 0 || redemption.ParentID != 0 {
		return ErrParentAsset
	}
	result := mutableRedemptions().Model(redemption).Select(fields).Updates(redemption)
	if result.Error != nil || result.RowsAffected != 0 {
		return result.Error
	}
	// MySQL 对值未变化的更新也可返回 0 行，只有已不在可编辑范围内时才拒绝。
	var count int64
	if err := mutableRedemptions().Model(&Redemption{}).Where("id = ?", redemption.Id).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrParentAsset
	}
	return nil
}

func (redemption *Redemption) SelectUpdate() error {
	return redemption.updateNative("redeemed_time", "status")
}

// Update Make sure your token's fields is completed, because this will update non-zero values
func (redemption *Redemption) Update() error {
	return redemption.updateNative("name", "status", "quota", "redeemed_time", "expired_time")
}

func (redemption *Redemption) Delete() error {
	if redemption.Id <= 0 || redemption.ParentID != 0 {
		return ErrParentAsset
	}
	result := mutableRedemptions().Delete(redemption)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrParentAsset
	}
	return nil
}

func DeleteRedemptionById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	err = DB.Where(redemption).First(&redemption).Error
	if err != nil {
		return err
	}
	return redemption.Delete()
}

func DeleteInvalidRedemptions() (int64, error) {
	now := common.GetTimestamp()
	result := mutableRedemptions().Where("status IN ? OR (status = ? AND expired_time != 0 AND expired_time < ?)", []int{common.RedemptionCodeStatusUsed, common.RedemptionCodeStatusDisabled}, common.RedemptionCodeStatusEnabled, now).Delete(&Redemption{})
	return result.RowsAffected, result.Error
}
