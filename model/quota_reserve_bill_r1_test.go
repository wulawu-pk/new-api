package model

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 用命令故障模拟 Redis 中断，保留恢复后仍可能存在的旧余额。
type billR1RedisFailure struct {
	failEval atomic.Bool
	failDel  atomic.Bool
}

func (h *billR1RedisFailure) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if (strings.EqualFold(cmd.Name(), "eval") && h.failEval.Load()) ||
		(strings.EqualFold(cmd.Name(), "del") && h.failDel.Load()) {
		return ctx, errors.New("BILL-R1 injected Redis failure")
	}
	return ctx, nil
}

func (*billR1RedisFailure) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (*billR1RedisFailure) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*billR1RedisFailure) AfterProcessPipeline(context.Context, []redis.Cmder) error {
	return nil
}

func TestBillR1ConcurrentReservationsRespectDatabaseBalance(t *testing.T) {
	for _, wallet := range []bool{true, false} {
		for _, fallback := range []bool{true, false} {
			name := "token"
			if wallet {
				name = "wallet"
			}
			if fallback {
				name += "/database_fallback"
			} else {
				name += "/stale_cache"
			}
			t.Run(name, func(t *testing.T) {
				truncateTables(t)
				resetBatchUpdateTestState(t)
				server := useUserCacheMiniRedis(t)
				var reserve func(int) (bool, error)
				var cacheKey string
				var user User
				var token Token
				if wallet {
					user = createReserveTestUser(t, 100)
					require.NoError(t, populateUserCache(user))
					cacheKey = getUserCacheKey(user.Id)
					reserve = func(amount int) (bool, error) { return TryReserveUserQuota(user.Id, amount) }
					if !fallback {
						ok, err := reserveUserQuotaDB(user.Id, 80)
						require.NoError(t, err)
						require.True(t, ok)
					}
				} else {
					token = createReserveTestToken(t, 100)
					_, err := GetTokenByKey(token.Key, true)
					require.NoError(t, err)
					cacheKey = getTokenCacheKey(token.Key)
					reserve = func(amount int) (bool, error) { return TryReserveTokenQuota(token.Id, token.Key, amount, false) }
					if !fallback {
						ok, err := reserveTokenQuotaDB(token.Id, 80)
						require.NoError(t, err)
						require.True(t, ok)
					}
				}
				if fallback {
					hook := &billR1RedisFailure{}
					hook.failEval.Store(true)
					common.RDB.AddHook(hook)
				}
				var accepted atomic.Int64
				var wg sync.WaitGroup
				start := make(chan struct{})
				errors := make(chan error, 16)
				for range 16 {
					wg.Go(func() {
						<-start
						ok, err := reserve(10)
						if err != nil {
							errors <- err
						}
						if ok {
							accepted.Add(10)
						}
					})
				}
				close(start)
				wg.Wait()
				close(errors)
				for err := range errors {
					assert.NoError(t, err)
				}
				available := int64(20)
				if fallback {
					available = 100
					assert.False(t, server.Exists(cacheKey), "降级成功后应尽力删除缓存")
				}
				assert.LessOrEqual(t, accepted.Load(), available)
				if fallback {
					assert.Equal(t, available, accepted.Load())
				}
				if wallet {
					assert.EqualValues(t, available-accepted.Load(), getUserQuotaFromDB(t, user.Id))
				} else {
					loaded := getTokenFromDB(t, token.Id)
					assert.EqualValues(t, available-accepted.Load(), loaded.RemainQuota)
					assert.Equal(t, 100-loaded.RemainQuota, loaded.UsedQuota)
				}
			})
		}
	}
}

func TestBillR1UnlimitedTokenKeepsAccounting(t *testing.T) {
	truncateTables(t)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
	token := createReserveTestToken(t, 5)
	token.UnlimitedQuota = true
	require.NoError(t, DB.Model(&token).Update("unlimited_quota", true).Error)
	_, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)

	ok, err := TryReserveTokenQuota(token.Id, token.Key, 10, true)
	require.NoError(t, err)
	assert.True(t, ok)
	loaded := getTokenFromDB(t, token.Id)
	assert.Equal(t, -5, loaded.RemainQuota)
	assert.Equal(t, 10, loaded.UsedQuota)
	// 无限额路径沿用异步缓存增量，等待它结束以免影响后续测试的全局 Redis。
	require.Eventually(t, func() bool {
		cached, err := cacheGetTokenByKey(token.Key)
		return err == nil && cached.RemainQuota == -5 && cached.UsedQuota == 10
	}, time.Second, time.Millisecond)
}

func TestBillR1RedisRecoveryRejectsStaleQuota(t *testing.T) {
	for _, wallet := range []bool{true, false} {
		name := "token"
		if wallet {
			name = "wallet"
		}
		t.Run(name, func(t *testing.T) {
			truncateTables(t)
			resetBatchUpdateTestState(t)
			server := useUserCacheMiniRedis(t)
			var reserve func(int) (bool, error)
			var balance func() int
			var cacheKey string
			if wallet {
				user := createReserveTestUser(t, 100)
				require.NoError(t, populateUserCache(user))
				cacheKey = getUserCacheKey(user.Id)
				reserve = func(amount int) (bool, error) { return TryReserveUserQuota(user.Id, amount) }
				balance = func() int { return getUserQuotaFromDB(t, user.Id) }
			} else {
				token := createReserveTestToken(t, 100)
				_, err := GetTokenByKey(token.Key, true)
				require.NoError(t, err)
				cacheKey = getTokenCacheKey(token.Key)
				reserve = func(amount int) (bool, error) { return TryReserveTokenQuota(token.Id, token.Key, amount, false) }
				balance = func() int {
					loaded := getTokenFromDB(t, token.Id)
					assert.Equal(t, 100-loaded.RemainQuota, loaded.UsedQuota)
					return loaded.RemainQuota
				}
			}
			hook := &billR1RedisFailure{}
			common.RDB.AddHook(hook)
			hook.failEval.Store(true)
			hook.failDel.Store(true)
			ok, err := reserve(80)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, 20, balance())
			require.True(t, server.Exists(cacheKey), "故障期间删除失败，旧缓存仍存在")

			hook.failEval.Store(false)
			hook.failDel.Store(false)
			ok, err = reserve(80)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Equal(t, 20, balance())
			assert.False(t, server.Exists(cacheKey), "数据库拒绝预扣后必须使旧缓存失效")

			ok, err = reserve(20)
			require.NoError(t, err)
			assert.True(t, ok, "下次请求应从数据库水合并消费真实余额")
			assert.Zero(t, balance())
			ok, err = reserve(1)
			require.NoError(t, err)
			assert.False(t, ok)
		})
	}
}
