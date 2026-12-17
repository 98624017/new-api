package model

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

func cacheSetToken(token Token) error {
	return cacheSetTokenAtRevision(token, "token:"+common.GenerateHMAC(token.Key), "*")
}

func cacheSetTokenAtRevision(token Token, key, revision string) error {
	if token.ParentID != 0 {
		return nil
	}
	token.Clean()
	return common.RedisHSetObjAtRevision(key, &token, time.Duration(common.RedisKeyCacheSeconds())*time.Second, revision)
}

func cacheDeleteToken(key string) error {
	key = common.GenerateHMAC(key)
	err := common.RedisDelKey(fmt.Sprintf("token:%s", key))
	if err != nil {
		return err
	}
	return nil
}

func cacheIncrTokenQuota(key string, increment int64) error {
	key = common.GenerateHMAC(key)
	err := common.RedisHIncrBy(fmt.Sprintf("token:%s", key), constant.TokenFiledRemainQuota, increment)
	if err != nil {
		return err
	}
	return nil
}

func cacheDecrTokenQuota(key string, decrement int64) error {
	return cacheIncrTokenQuota(key, -decrement)
}

func cacheSetTokenField(key string, field string, value string) error {
	key = common.GenerateHMAC(key)
	err := common.RedisHSetField(fmt.Sprintf("token:%s", key), field, value)
	if err != nil {
		return err
	}
	return nil
}

// CacheGetTokenByKey 从缓存中获取 token，如果缓存中不存在，则从数据库中获取
func cacheGetTokenByKey(key string) (*Token, error) {
	hmacKey := common.GenerateHMAC(key)
	if !common.RedisEnabled {
		return nil, fmt.Errorf("redis is not enabled")
	}
	var token Token
	err := common.RedisHGetObj(fmt.Sprintf("token:%s", hmacKey), &token)
	if err != nil {
		return nil, err
	}
	token.Key = key
	return &token, nil
}

// 受管 Token 的凭据经常轮换。只有余额使用稳定标识，鉴权始终核对主库原钥与状态。
func TokenQuotaKey(id int, key string, managed bool) string {
	if !managed {
		return key
	}
	return fmt.Sprintf("\x00managed-balance:%d", id)
}

func GetTokenForBilling(id int, key string, managed bool) (*Token, error) {
	if !managed {
		return GetTokenByKey(key, false)
	}
	token, err := GetTokenById(id)
	if err != nil {
		return nil, err
	}
	if token.ParentID <= 0 {
		return nil, ErrParentAsset
	}
	return managedTokenBalance(token)
}

func managedTokenBalance(token *Token) (*Token, error) {
	if !common.RedisEnabled {
		return token, nil
	}
	key := "token:" + common.GenerateHMAC(TokenQuotaKey(token.Id, "", true))
	var balance struct {
		Id, ParentID, RemainQuota int
		ManagedOrder              string
	}
	if err := common.RedisHGetObj(key, &balance); err == nil && balance.Id == token.Id && balance.ParentID == token.ParentID && balance.ManagedOrder == token.ManagedOrder {
		token.RemainQuota = balance.RemainQuota
		return token, nil
	}
	// 先拿到版本再读余额，避免并发充值完成后才写回旧快照。
	revision := common.RedisCreditRevision(key)
	if err := parentDB().Model(&Token{}).Select("id", "parent_id", "remain_quota", "managed_order").
		Where("id = ? AND parent_id = ?", token.Id, token.ParentID).Take(&balance).Error; err != nil {
		return nil, err
	}
	token.RemainQuota = balance.RemainQuota
	if err := common.RedisHSetObjAtRevision(key, &balance, time.Duration(common.RedisKeyCacheSeconds())*time.Second, revision); err != nil {
		common.SysError("managed token balance cache unavailable")
	}
	return token, nil
}
