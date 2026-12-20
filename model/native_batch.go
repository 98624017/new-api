package model

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/bytedance/gopkg/util/gopool"
)

// 普通中转已完成身份核验，批写时直接入队，不在钱包和 Key 两次入队间查库。
func SettleRelayWallet(id, charge int, managed bool) error {
	if charge == math.MinInt {
		return ErrParentAmount
	}
	if common.BatchUpdateEnabled && !managed {
		queueNativeQuota(BatchUpdateTypeUserQuota, id, "", -charge)
		return nil
	}
	return DeltaUpdateUserQuota(id, -charge)
}

// 回收可能在另一副本执行，受管钱包的扣退必须和回收在同一行上串行写入。
func batchWalletQuota(id, delta int) error {
	var account ParentAccount
	if err := parentDB().Select("id").Where("billing_user_id = ?", id).Find(&account).Error; err != nil {
		return err
	}
	if account.ID == 0 {
		queueNativeQuota(BatchUpdateTypeUserQuota, id, "", delta)
		return nil
	}
	if delta == 0 {
		return nil
	}
	snapshot := captureNativeCredit(id)
	defer snapshot.release()
	if err := settleWalletTx(parentDB(), id, account.ID, -delta); err != nil {
		return err
	}
	snapshot.sync(id, int64(delta), nil)
	return nil
}

func queueNativeQuota(kind, id int, tokenKey string, delta int) {
	addNewRecord(kind, id, delta)
	if !common.RedisEnabled {
		return
	}
	gopool.Go(func() {
		if err := cacheNativeBatchQuota(kind, id, tokenKey, delta); err != nil {
			common.SysError("batch quota cache update failed: " + err.Error())
		}
	})
}

func cacheNativeBatchQuota(kind, id int, tokenKey string, delta int) error {
	cacheKey, field := getUserCacheKey(id), "Quota"
	if kind == BatchUpdateTypeTokenQuota {
		cacheKey, field = getTokenCacheKey(tokenKey), constant.TokenFiledRemainQuota
	}
	return common.RDB.Eval(context.Background(), nativeBatchQuotaScript, []string{cacheKey}, id, field, delta).Err()
}

// 校验 ID 与增减在同一脚本内完成，不创建残缺缓存或续期。
const nativeBatchQuotaScript = `
if redis.call('HGET', KEYS[1], 'Id') ~= ARGV[1]
  or redis.call('HEXISTS', KEYS[1], ARGV[2]) == 0 then
  return 0
end
return redis.call('HINCRBY', KEYS[1], ARGV[2], ARGV[3])`
