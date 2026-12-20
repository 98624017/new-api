package model

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

// 管理接口只允许给普通钱包入账。受管发放和模型结算在各自事务内验证归属。
func creditNativeWallet(tx *gorm.DB, userID int, quota int64) error {
	return creditWalletBalance(tx, userID, 0, quota)
}

func creditWalletBalance(tx *gorm.DB, userID, parentID int, quota int64) error {
	if quota <= 0 || quota > math.MaxInt {
		return ErrParentAmount
	}
	result := tx.Model(&User{}).Where("id = ? AND parent_id = ? AND quota <= ?", userID, parentID, math.MaxInt-quota).
		Update("quota", gorm.Expr("quota + ?", quota))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrParentAmount
	}
	return nil
}

type nativeCreditSnapshot struct {
	marker      string
	generations map[string]string
}

// 在事务外登记每笔入账。多个请求共享钱包时，最后一笔结束才允许全量回填。
const beginNativeCreditScript = `
redis.call('HSET', KEYS[2], ARGV[1], redis.call('HGET', KEYS[2], 'committed') or '')
redis.call('EXPIRE', KEYS[2], ARGV[2])
return redis.call('HGET', KEYS[1], ARGV[3]) or ''`

func captureNativeCredit(userID int, tokenKeys ...string) nativeCreditSnapshot {
	if !common.RedisEnabled {
		return nativeCreditSnapshot{}
	}
	snapshot := nativeCreditSnapshot{marker: "credit:" + common.GetUUID(), generations: make(map[string]string, 2)}
	var keys []string
	if userID > 0 {
		keys = append(keys, getUserCacheKey(userID))
	}
	for _, tokenKey := range tokenKeys {
		if tokenKey != "" {
			keys = append(keys, getTokenCacheKey(tokenKey))
		}
	}
	for _, key := range keys {
		pending := common.RedisPendingCreditKey(key)
		value, err := common.RDB.Eval(context.Background(), beginNativeCreditScript, []string{key, pending},
			snapshot.marker, common.RedisKeyCacheSeconds(), common.RedisQuotaSnapshotField).Text()
		if err != nil {
			common.SysError("native credit cache version unavailable: " + err.Error())
			continue
		}
		snapshot.generations[key] = value
	}
	return snapshot
}

// 只清理回滚、回执重放或同步未成功的登记。正常提交在增量脚本中原子清理。
func (snapshot nativeCreditSnapshot) release() {
	for key := range snapshot.generations {
		if err := common.RDB.HDel(context.Background(), common.RedisPendingCreditKey(key), snapshot.marker).Err(); err != nil {
			common.SysError("native credit cache release failed: " + err.Error())
		}
	}
}

// 退款回执只证明主库已提交。重放时若有并发扣退，让下一次读取回源，避免覆盖新余额。
const restoreRefundCacheScript = `
local before = redis.call('HGET', KEYS[2], ARGV[1])
local committed = redis.call('HGET', KEYS[2], 'committed') or ''
redis.call('HDEL', KEYS[2], ARGV[1])
redis.call('HSET', KEYS[2], 'committed', ARGV[1])
redis.call('EXPIRE', KEYS[2], ARGV[6])
if redis.call('HGET', KEYS[1], 'Id') ~= ARGV[2] then
  return 0
end
if before ~= committed or redis.call('HLEN', KEYS[2]) > 1 then
  return redis.call('DEL', KEYS[1])
end
return redis.call('HSET', KEYS[1], ARGV[3], ARGV[4], ARGV[5], ARGV[1])`

func (snapshot nativeCreditSnapshot) restoreRefundCache(key string, id int, field string, quota int) error {
	err := common.RDB.Eval(context.Background(), restoreRefundCacheScript, []string{key, common.RedisPendingCreditKey(key)},
		snapshot.marker, id, field, quota, common.RedisQuotaSnapshotField, common.RedisKeyCacheSeconds()).Err()
	if err == nil {
		delete(snapshot.generations, key)
	}
	return err
}

// 沿用上游守卫式增量同步。批量扣费尚未刷库时删缓存会放回已消费额度。
// 消费本次登记，防止 Redis 回包丢失时重试两次加额。冷缓存也要挡住在途的旧回填。
const nativeCreditScript = `
if redis.call('HEXISTS', KEYS[2], ARGV[4]) == 0 then
  return 0
end
redis.call('HSET', KEYS[2], 'committed', ARGV[4])
redis.call('HDEL', KEYS[2], ARGV[4])
if redis.call('HGET', KEYS[1], 'Id') ~= ARGV[1]
  or (redis.call('HGET', KEYS[1], ARGV[8]) or '') ~= ARGV[9]
  or redis.call('HEXISTS', KEYS[1], ARGV[2]) == 0 then
  return 0
end
local balance = redis.call('HINCRBY', KEYS[1], ARGV[2], ARGV[3])
if ARGV[5] == '1' and balance > 0 and redis.call('HGET', KEYS[1], 'Status') == ARGV[6] then
  redis.call('HSET', KEYS[1], 'Status', ARGV[7])
end
return 1`

func (snapshot nativeCreditSnapshot) sync(userID int, quota int64, token *Token) bool {
	if !common.RedisEnabled || quota == 0 {
		return true
	}
	synced := true
	apply := func(key string, id int, field string, restore bool) {
		generation, ok := snapshot.generations[key]
		if !ok {
			synced = false
			return
		}
		err := common.RDB.Eval(context.Background(), nativeCreditScript, []string{key, common.RedisPendingCreditKey(key)},
			id, field, quota, snapshot.marker, restore, common.TokenStatusExhausted, common.TokenStatusEnabled,
			common.RedisQuotaSnapshotField, generation).Err()
		if err != nil {
			// 主库已入账，保留原缓存中尚未刷库的扣款，不重试已提交的兑换。
			common.SysError("native credit cache sync failed for " + field + ": " + err.Error())
			synced = false
			return
		}
		delete(snapshot.generations, key)
	}
	if userID > 0 {
		apply(getUserCacheKey(userID), userID, "Quota", false)
	}
	if token != nil {
		apply(getTokenCacheKey(TokenQuotaKey(token.Id, token.Key, token.ParentID > 0)), token.Id, constant.TokenFiledRemainQuota, token.Status == common.TokenStatusEnabled)
	}
	return synced
}
