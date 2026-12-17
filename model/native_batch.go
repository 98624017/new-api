package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/bytedance/gopkg/util/gopool"
)

// 中转已完成身份核验。钱包和 Key 入队之间不再依赖额外的数据库读取。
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
		cacheKey, field = "token:"+common.GenerateHMAC(tokenKey), constant.TokenFiledRemainQuota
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
