package model

import (
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func (f ParentListFilter) searchParentAssets(db *gorm.DB, keys bool) *gorm.DB {
	q := strings.TrimSpace(f.Q)
	if q == "" {
		return db
	}
	like := f.pattern()
	clause := "name LIKE ? OR managed_group LIKE ? OR managed_order LIKE ?"
	args := []any{like, like, like}
	if keys {
		clause += " OR managed_mask LIKE ?"
		args = append(args, like)
	}
	// 短凭据掩码不展示完整四位尾号。只比较可见尾号，不对明文执行通配搜索。
	if len(q) == 4 {
		key := commonKeyCol
		clause += " OR (LENGTH(" + key + ") > 8 AND SUBSTR(" + key + ", LENGTH(" + key + ") - 3) = ?)"
		args = append(args, q)
	}
	return db.Where("("+clause+")", args...)
}

func (f ParentListFilter) filterKeyQuota(db *gorm.DB, now int64) (*gorm.DB, error) {
	minimum := int64(math.MinInt64)
	for _, bound := range []struct {
		raw       string
		condition string
	}{{f.MinQuota, "remain_quota >= ?"}, {f.MaxQuota, "remain_quota <= ?"}} {
		if bound.raw == "" {
			continue
		}
		quota, err := strconv.ParseInt(bound.raw, 10, 64)
		if err != nil || strconv.FormatInt(quota, 10) != bound.raw || quota < minimum {
			return nil, ErrParentRequest
		}
		minimum = quota
		db = db.Where(bound.condition, quota)
	}
	if !f.LowBalance {
		return db, nil
	}
	unit, err := strconv.ParseInt(ParentRateVersion(), 10, 64)
	if err != nil || unit <= 0 {
		return nil, ErrParentRate
	}
	db = db.Where("managed_status = ? AND status IN ? AND (expired_time = -1 OR expired_time > ?)",
		"active", []int{common.TokenStatusEnabled, common.TokenStatusExhausted}, now).
		Where("low_points <> '' AND low_points <> '0' AND unlimited_quota = ?", false).
		Where("parent_id IN (?)", parentDB().Model(&ParentAccount{}).Select("id").Where("tokens_disabled = ?", false))
	// 与 quoteParentAmount 的逐份四舍五入一致，计数和分页均在筛选之后。
	const divisor = parentMilliPointsPerUnit
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// SQLite 先拆整美元和尾数，只有整美元折算不超过余额时才做乘法，避免转浮点。
		whole := gorm.Expr("CAST(low_points AS INTEGER) / ?", ParentPointsPerUnit)
		remainder := gorm.Expr(`((CAST(low_points AS INTEGER) % ?) * ? +
			CASE WHEN instr(low_points, '.') = 0 THEN 0
			ELSE CAST(substr(low_points || '000', instr(low_points, '.') + 1, 3) AS INTEGER) END)`,
			ParentPointsPerUnit, parentPointScale)
		return db.Where(`CASE WHEN remain_quota <= 0 OR ? > remain_quota / ? THEN 1
			ELSE remain_quota - (?) * ? <= ? * ? + (? * ? + ?) / ? END`,
			whole, unit, whole, unit, remainder, unit/divisor, remainder, unit%divisor, divisor/2, divisor), nil
	}
	return db.Where(`CAST(remain_quota AS DECIMAL(40,0)) * ? <= CAST(NULLIF(low_points, '') AS DECIMAL(40,3)) * ? + ?`,
		ParentPointsPerUnit, unit, ParentPointsPerUnit/2), nil
}
