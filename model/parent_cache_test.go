package model

import (
	"context"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupParentCache(t *testing.T) (ParentPrincipal, func() *redis.Client) {
	t.Helper()
	port := os.Getenv("PARENT_TEST_REDIS_PORT")
	if port == "" {
		t.Skip("requires disposable loopback Redis")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	require.NoError(t, err)
	require.Greater(t, n, uint64(1024))
	password := os.Getenv("PARENT_TEST_PASSWORD")
	require.Regexp(t, "^[a-f0-9]{48}$", password)
	p := setupParentLedger(t)
	oldRDB, oldRedis, oldBatch, oldFrequency := common.RDB, common.RedisEnabled, common.BatchUpdateEnabled, common.SyncFrequency
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled, common.BatchUpdateEnabled, common.SyncFrequency = oldRDB, oldRedis, oldBatch, oldFrequency
	})
	open := func() *redis.Client {
		client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:" + port, Password: password})
		require.NoError(t, client.Ping(context.Background()).Err())
		return client
	}
	common.RDB = open()
	common.RedisEnabled = true
	common.BatchUpdateEnabled = true
	common.SyncFrequency = 60
	return p, open
}

func TestParentCacheFailureRecovery(t *testing.T) {
	p, open := setupParentCache(t)
	depositLedger(t, p, "600")
	require.NoError(t, common.RDB.Close())
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "600"})
	key := ledgerKey(t, o.Items[0].TokenID)
	assertLedgerBalances(t, p, 0, 5000000, 0)
	replay, err := CommitParentOrder(p, o.OrderID, ledgerPassword)
	require.NoError(t, err)
	assert.Equal(t, o.OrderID, replay.OrderID)
	assertLedgerBalances(t, p, 0, 5000000, 0)
	common.RDB = open()
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	current, err := GetTokenByKey(key.Key, false)
	require.NoError(t, err)
	require.Equal(t, key.RemainQuota, current.RemainQuota)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: key.Id})
	_, err = ValidateUserToken(key.Key)
	assert.Error(t, err)
	assertLedgerBalances(t, p, 0, 5000000, 0)
}

func TestParentOrdinaryRedeemDuringOldBalanceRefill(t *testing.T) {
	setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	u := User{Id: 55, Username: "refill", AffCode: "refill", Status: common.UserStatusEnabled, Quota: 10}
	k := Token{Id: 55, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10}
	code := Redemption{Key: common.GetUUID(), Quota: 5}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&k).Error)
	require.NoError(t, DB.Create(&code).Error)
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))

	// 另一请求读到了提交前的旧值，在核销期间完成异步回填。
	refilled := false
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("test:refill_old_balance", func(tx *gorm.DB) {
		if tx.Statement.Table != "redemptions" || refilled {
			return
		}
		refilled = true
		tx.AddError(cacheSetToken(k))
	}))
	attempt := common.GetUUID()
	for range 2 {
		amount, err := RedeemByTokenAttempt(code.Key, u.Id, k.Id, k.Key, attempt)
		require.NoError(t, err)
		require.Equal(t, 5, amount)
	}
	require.True(t, refilled)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 15, u.Quota)
	assert.Equal(t, 15, ledgerKey(t, k.Id).RemainQuota)
	wallet, err := cacheGetUserBase(u.Id)
	require.NoError(t, err)
	assert.Equal(t, 15, wallet.Quota)
	token, err := cacheGetTokenByKey(k.Key)
	require.NoError(t, err)
	assert.Equal(t, 15, token.RemainQuota)
}

func TestParentOrdinaryRedeemPreservesUnflushedDebits(t *testing.T) {
	_, open := setupParentCache(t)
	u := User{Id: 52, Username: "ordinary", AffCode: "ord", Status: common.UserStatusEnabled, Quota: 10}
	k := Token{Id: 52, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 10}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&k).Error)
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	// 确定地停在两层缓存已扣、两个写库增量都尚未提交的时刻。
	require.NoError(t, cacheDecrUserQuota(u.Id, 8))
	require.NoError(t, cacheDecrTokenQuota(k.Key, 8))
	beforeUser, err := cacheGetUserBase(u.Id)
	require.NoError(t, err)
	require.Equal(t, 2, beforeUser.Quota)
	beforeToken, err := cacheGetTokenByKey(k.Key)
	require.NoError(t, err)
	require.Equal(t, 2, beforeToken.RemainQuota)
	addNewRecord(BatchUpdateTypeUserQuota, u.Id, -8)
	addNewRecord(BatchUpdateTypeTokenQuota, k.Id, -8)
	t.Cleanup(batchUpdate)
	code := Redemption{Key: common.GetUUID(), Quota: 5}
	require.NoError(t, DB.Create(&code).Error)
	attempt := common.GetUUID()
	for range 2 {
		amount, err := RedeemByTokenAttempt(code.Key, u.Id, k.Id, k.Key, attempt)
		require.NoError(t, err)
		require.Equal(t, 5, amount)
	}
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 15, u.Quota)
	assert.Equal(t, 15, ledgerKey(t, k.Id).RemainQuota)
	wallet, err := GetUserQuota(u.Id, false)
	require.NoError(t, err)
	token, err := GetTokenByKey(k.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 7, wallet)
	assert.Equal(t, 7, token.RemainQuota)
	batchUpdate()
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 7, u.Quota)
	assert.Equal(t, 7, ledgerKey(t, k.Id).RemainQuota)
	assert.Equal(t, 8, ledgerKey(t, k.Id).UsedQuota)

	// Redis 断开时仍以主库回执为准，网络恢复后同号查询不再增加额度。
	require.NoError(t, common.RDB.Close())
	lost := Redemption{Key: common.GetUUID(), Quota: 3}
	require.NoError(t, DB.Create(&lost).Error)
	attempt = common.GetUUID()
	_, err = RedeemByTokenAttempt(lost.Key, u.Id, k.Id, k.Key, attempt)
	require.NoError(t, err)
	common.RDB = open()
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	_, err = RedeemByTokenAttempt(lost.Key, u.Id, k.Id, k.Key, attempt)
	require.NoError(t, err)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 10, u.Quota)
	assert.Equal(t, 10, ledgerKey(t, k.Id).RemainQuota)
}

func TestParentOrdinaryRedeemNegativeWalletAndOverflow(t *testing.T) {
	setupParentLedger(t)
	u := User{Id: 53, Username: "overdrawn", AffCode: "over", Status: common.UserStatusEnabled, Quota: -20}
	k := Token{Id: 53, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusExhausted, ExpiredTime: -1, RemainQuota: -20}
	require.NoError(t, DB.Create(&u).Error)
	require.NoError(t, DB.Create(&k).Error)
	code := Redemption{Key: common.GetUUID(), Quota: 600}
	require.NoError(t, DB.Create(&code).Error)
	attempt := common.GetUUID()
	for range 2 {
		amount, err := RedeemByTokenAttempt(code.Key, u.Id, k.Id, k.Key, attempt)
		require.NoError(t, err)
		assert.Equal(t, code.Quota, amount)
	}
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 580, u.Quota)
	assert.Equal(t, 580, ledgerKey(t, k.Id).RemainQuota)
	assert.Equal(t, common.TokenStatusEnabled, ledgerKey(t, k.Id).Status)
	more := Redemption{Key: common.GetUUID(), Quota: 600}
	require.NoError(t, DB.Create(&more).Error)
	require.NoError(t, DB.Model(&u).Update("quota", int64(math.MaxInt64)-1).Error)
	_, err := RedeemByToken(more.Key, u.Id, k.Id, k.Key)
	require.ErrorIs(t, err, ErrRedeemFailed)
	require.NoError(t, DB.First(&more, more.Id).Error)
	assert.Equal(t, common.RedemptionCodeStatusEnabled, more.Status)
	assert.Equal(t, 580, ledgerKey(t, k.Id).RemainQuota)
	require.NoError(t, DB.Model(&u).Update("quota", -20).Error)
	_, err = Redeem(more.Key, u.Id)
	require.NoError(t, err)
	require.NoError(t, DB.First(&u, u.Id).Error)
	assert.Equal(t, 580, u.Quota)
}

func TestParentNativeCreditSkipsRehydratedBalances(t *testing.T) {
	setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	u := User{Id: 54, Username: "ordinary", Status: common.UserStatusEnabled, Quota: 10}
	k := Token{Id: 54, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, RemainQuota: 10}
	check := func(amount int) {
		t.Helper()
		wallet, err := cacheGetUserBase(u.Id)
		require.NoError(t, err)
		token, err := cacheGetTokenByKey(k.Key)
		require.NoError(t, err)
		assert.Equal(t, amount, wallet.Quota)
		assert.Equal(t, amount, token.RemainQuota)
	}
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	credit := captureNativeCredit(u.Id, k.Key)
	// 入账后有另一请求先从 DB 重建缓存，两侧不得再增加相同的额度。
	u.Quota, k.RemainQuota = 15, 15
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	credit.sync(u.Id, 5, &k)
	check(15)

	credit = captureNativeCredit(u.Id, k.Key)
	require.NoError(t, updateUserQuotaCache(u.Id, 20))
	k.RemainQuota = 20
	require.NoError(t, cacheSetToken(k))
	credit.sync(u.Id, 5, &k)
	check(20)

	// 升级前缓存没有代次。另一个请求的增量扣款和驱动重试均不应改变本次应入账金额。
	for _, key := range []string{getUserCacheKey(u.Id), "token:" + common.GenerateHMAC(k.Key)} {
		require.NoError(t, common.RDB.HDel(context.Background(), key, common.RedisQuotaSnapshotField).Err())
	}
	credit = captureNativeCredit(u.Id, k.Key)
	require.NoError(t, cacheDecrUserQuota(u.Id, 8))
	require.NoError(t, cacheDecrTokenQuota(k.Key, 8))
	credit.sync(u.Id, 5, &k)
	credit.sync(u.Id, 5, &k)
	check(17)
}

func TestParentNativeCreditRejectsLateRefillAndReleasesOnRollback(t *testing.T) {
	setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	u := User{Id: 58, Username: "late", Status: common.UserStatusEnabled, Quota: 10}
	k := Token{Id: 58, UserId: u.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, RemainQuota: 10}
	walletKey, tokenKey := getUserCacheKey(u.Id), "token:"+common.GenerateHMAC(k.Key)
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	walletRevision := common.RedisCreditRevision(walletKey)
	tokenRevision := common.RedisCreditRevision(tokenKey)
	first := captureNativeCredit(u.Id, k.Key)
	second := captureNativeCredit(u.Id, k.Key)
	first.sync(u.Id, 5, &k)
	// 第一笔完成后，第二笔仍在途。即便按新版本读到主库余额，也不能覆盖待刷扣款。
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeUserQuota, u.Id, "", -8))
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, k.Id, k.Key, -8))
	require.NoError(t, common.RedisHSetQuotaAtRevision(walletKey, "Quota", 15, common.RedisCreditRevision(walletKey)))
	require.NoError(t, cacheSetTokenAtRevision(k, tokenKey, common.RedisCreditRevision(tokenKey)))
	second.sync(u.Id, 3, &k)
	// 两笔完成后，入账前读到的快照才开始写缓存。
	u.Quota, k.RemainQuota = 2, 2
	require.NoError(t, common.RedisHSetObjAtRevision(walletKey, u.ToBaseUser(), time.Minute, walletRevision))
	require.NoError(t, cacheSetTokenAtRevision(k, tokenKey, tokenRevision))
	wallet, err := cacheGetUserBase(u.Id)
	require.NoError(t, err)
	token, err := cacheGetTokenByKey(k.Key)
	require.NoError(t, err)
	assert.Equal(t, 10, wallet.Quota)
	assert.Equal(t, 10, token.RemainQuota)

	require.NoError(t, invalidateUserCache(u.Id))
	require.NoError(t, cacheDeleteToken(k.Key))
	cancelled := captureNativeCredit(u.Id, k.Key)
	require.NoError(t, populateUserCache(u))
	require.NoError(t, cacheSetToken(k))
	_, err = cacheGetUserBase(u.Id)
	assert.Error(t, err)
	_, err = cacheGetTokenByKey(k.Key)
	assert.Error(t, err)
	cancelled.release()
	require.NoError(t, common.RedisHSetObjAtRevision(walletKey, u.ToBaseUser(), time.Minute, common.RedisCreditRevision(walletKey)))
	require.NoError(t, cacheSetTokenAtRevision(k, tokenKey, common.RedisCreditRevision(tokenKey)))
	wallet, err = cacheGetUserBase(u.Id)
	require.NoError(t, err)
	token, err = cacheGetTokenByKey(k.Key)
	require.NoError(t, err)
	assert.Equal(t, 2, wallet.Quota)
	assert.Equal(t, 2, token.RemainQuota)
}

func TestParentDispatchUsesUnflushedKeyBalance(t *testing.T) {
	p, _ := setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	depositLedger(t, p, "1440")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "720"}, ParentOrderLine{Points: "720"})
	key := ledgerKey(t, o.Items[0].TokenID)
	require.Greater(t, key.RemainQuota, common.GetTrustQuota())
	req := ParentTaskControlRequest{Action: "register", TaskID: "img_aaaaaaaaaaaaaaaa", Model: "gpt-image-1",
		Path: "/v1/images/generations", BodyHash: strings.Repeat("a", 64), ExpiresAt: common.GetTimestamp() + 600}
	_, err := ResolveParentTask(key.Key, req)
	require.NoError(t, err)
	_, err = ChangeParentGrant(req.TaskID, "accept")
	require.NoError(t, err)
	_, err = ValidateUserToken(key.Key)
	require.NoError(t, err)
	// 另一笔消费已从缓存扣除，主库仍显示原余额。同户还有一把足额的 Key。
	cacheKey := TokenQuotaKey(key.Id, key.Key, true)
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, key.Id, cacheKey, -key.RemainQuota))
	_, err = ValidateUserToken(key.Key)
	require.ErrorIs(t, err, ErrTokenInvalid)
	account := TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id, TokenKey: cacheKey, ManagedToken: true}
	require.ErrorIs(t, account.Adjust(1), ErrTaskTokenQuota)
	current, err := ParentDispatchToken(req.TaskID, req.Path, req.Query, req.BodyHash, req.Model)
	require.NoError(t, err)
	assert.Zero(t, current.RemainQuota)
	assert.Equal(t, key.RemainQuota, ledgerKey(t, key.Id).RemainQuota)
}

func TestParentBatchRefundAfterRotation(t *testing.T) {
	p, _ := setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	depositLedger(t, p, "60")
	item := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}).Items[0]
	key := ledgerKey(t, item.TokenID)
	var wallet User
	require.NoError(t, DB.First(&wallet, key.UserId).Error)
	require.NoError(t, populateUserCache(wallet))
	account := TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id, TokenKey: TokenQuotaKey(key.Id, key.Key, true), ManagedToken: true}
	check := func(expected int) {
		t.Helper()
		cached, err := cacheGetUserBase(wallet.Id)
		require.NoError(t, err)
		assert.Equal(t, expected, cached.Quota)
		current := ledgerKey(t, key.Id)
		assert.Equal(t, expected, current.RemainQuota)
		token, err := ValidateUserToken(current.Key)
		require.NoError(t, err)
		assert.Equal(t, expected, token.RemainQuota)
		assertLedgerBalances(t, p, 0, int64(expected), 0)
	}
	require.NoError(t, account.Adjust(100))
	check(499900)
	ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: key.Id, ConfigVersion: item.ConfigVersion})
	requestID := common.NewRequestId()
	require.NoError(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, 100))
	require.NoError(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, 100))
	require.ErrorIs(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, 101), ErrParentOrder)
	check(500000)
	assert.Zero(t, ledgerKey(t, key.Id).UsedQuota)
}

func TestParentRefundReplayRepairsCache(t *testing.T) {
	p, _ := setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	depositLedger(t, p, "60")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	key := ledgerKey(t, o.Items[0].TokenID)
	var wallet User
	require.NoError(t, DB.First(&wallet, key.UserId).Error)
	require.NoError(t, populateUserCache(wallet))
	_, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	account := TaskQuotaAccount{UserID: key.UserId, TokenID: key.Id, TokenKey: TokenQuotaKey(key.Id, "", true), ManagedToken: true}
	require.NoError(t, account.Adjust(key.RemainQuota))
	requestID := common.NewRequestId()
	// 模拟主库退款已提交，进程尚未同步缓存就丢失提交结果。
	common.RedisEnabled = false
	err = RefundParentRelayOnce(requestID, wallet.Id, key.Id, key.RemainQuota)
	common.RedisEnabled = true
	require.NoError(t, err)
	_, err = ValidateUserToken(key.Key)
	require.ErrorIs(t, err, ErrTokenInvalid)
	require.NoError(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, key.RemainQuota))
	token, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	assert.Equal(t, key.RemainQuota, token.RemainQuota)
	require.NoError(t, SettleParentRelay(wallet.Id, key.Id, 17))
	// 只有一边缓存缺少退款，重放不能抹掉后来的消费或重复加钱。
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, key.Id, account.TokenKey, -key.RemainQuota))
	for range 2 {
		require.NoError(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, key.RemainQuota))
	}
	got, err := GetUserQuota(wallet.Id, false)
	require.NoError(t, err)
	assert.Equal(t, wallet.Quota-17, got)
	token, err = ValidateUserToken(key.Key)
	require.NoError(t, err)
	assert.Equal(t, key.RemainQuota-17, token.RemainQuota)
	assert.Equal(t, 17, ledgerKey(t, key.Id).UsedQuota)
	assertLedgerBalances(t, p, 0, int64(wallet.Quota-17), 0)
}

func TestParentRefundReplayDuringSiblingSettlement(t *testing.T) {
	p, open := setupParentCache(t)
	depositLedger(t, p, "120")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"}, ParentOrderLine{Points: "60"})
	key, sibling := ledgerKey(t, o.Items[0].TokenID), ledgerKey(t, o.Items[1].TokenID)
	var wallet User
	require.NoError(t, DB.First(&wallet, key.UserId).Error)
	require.NoError(t, populateUserCache(wallet))
	_, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	require.NoError(t, SettleParentRelay(wallet.Id, key.Id, 100))
	requestID := common.NewRequestId()
	require.NoError(t, common.RDB.Close())
	require.Error(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, 100))
	common.RDB = open()
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })

	// 另一把 Key 已扣款，先重放退款回执，再同步这笔扣款的缓存。
	pending := captureNativeCredit(wallet.Id, TokenQuotaKey(sibling.Id, "", true))
	defer pending.release()
	require.NoError(t, parentDB().Transaction(func(tx *gorm.DB) error {
		_, err := settleParentRelayTx(tx, wallet.Id, sibling.Id, p.ParentID, 25)
		return err
	}))
	require.NoError(t, RefundParentRelayOnce(requestID, wallet.Id, key.Id, 100))
	pending.sync(wallet.Id, -25, &sibling)
	got, err := GetUserQuota(wallet.Id, false)
	require.NoError(t, err)
	assert.Equal(t, wallet.Quota-25, got)
	token, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	assert.Equal(t, key.RemainQuota, token.RemainQuota)
	assert.Equal(t, sibling.RemainQuota-25, ledgerKey(t, sibling.Id).RemainQuota)
	assertLedgerBalances(t, p, 0, int64(wallet.Quota-25), 0)
}

func TestParentBatchCacheSurvivesTopupAndRotation(t *testing.T) {
	p, _ := setupParentCache(t)
	t.Cleanup(func() { require.NoError(t, common.RDB.Close()) })
	depositLedger(t, p, "120")
	o := ledgerOrder(t, p, "issue_key", ParentOrderLine{Points: "60"})
	k := ledgerKey(t, o.Items[0].TokenID)
	var u User
	require.NoError(t, DB.First(&u, k.UserId).Error)
	require.NoError(t, populateUserCache(u))
	_, err := ValidateUserToken(k.Key)
	require.NoError(t, err)
	key := TokenQuotaKey(k.Id, k.Key, true)
	require.NoError(t, SettleRelayWallet(u.Id, 12, true))
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, k.Id, key, -12))
	require.NoError(t, cacheNativeBatchQuota(BatchUpdateTypeTokenQuota, k.Id+1, key, 3))
	add := ledgerOrder(t, p, "add", ParentOrderLine{TokenID: k.Id, Points: "60"})
	_, err = CommitParentOrder(p, add.OrderID, ledgerPassword)
	require.NoError(t, err)
	ledgerOrder(t, p, "reset", ParentOrderLine{TokenID: k.Id, ConfigVersion: o.Items[0].ConfigVersion})
	_, err = ValidateUserToken(k.Key)
	require.Error(t, err)
	current := ledgerKey(t, k.Id)
	got, err := ValidateUserToken(current.Key)
	require.NoError(t, err)
	assert.Equal(t, 999988, got.RemainQuota)
	wallet, err := cacheGetUserBase(u.Id)
	require.NoError(t, err)
	assert.Equal(t, 999988, wallet.Quota)
	r := Redemption{Key: common.GetUUID(), Quota: 5}
	require.NoError(t, DB.Create(&r).Error)
	_, err = RedeemByToken(r.Key, current.UserId, current.Id, current.Key)
	require.NoError(t, err)
	got, err = ValidateUserToken(current.Key)
	require.NoError(t, err)
	assert.Equal(t, 999993, got.RemainQuota)
	wallet, err = cacheGetUserBase(u.Id)
	require.NoError(t, err)
	assert.Equal(t, 999993, wallet.Quota)
	ledgerOrder(t, p, "pause", ParentOrderLine{TokenID: k.Id})
	_, err = ValidateUserToken(current.Key)
	require.Error(t, err)
}
