//go:build pgintegration

package model

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pgReserveInitialQuota = 100
	pgReserveAmount       = 10
	pgReserveWorkers      = 32
)

// pgReserveConcurrent 同时发起并发预扣，并在每次调用完成后检查数据库余额。
func pgReserveConcurrent(t *testing.T, workers int, reserve func() (bool, error), balance func() (int, error)) int64 {
	t.Helper()

	start := make(chan struct{})
	var accepted atomic.Int64
	results := make(chan error, workers)
	var ready, wg sync.WaitGroup
	ready.Add(workers)
	for range workers {
		wg.Go(func() {
			ready.Done()
			<-start

			reserved, err := reserve()
			if err != nil {
				results <- err
				return
			}
			if reserved {
				accepted.Add(pgReserveAmount)
			}

			remaining, err := balance()
			if err != nil {
				results <- err
				return
			}
			if remaining < 0 {
				results <- fmt.Errorf("database quota became negative: %d", remaining)
			}
		})
	}
	ready.Wait()
	close(start)
	wg.Wait()
	close(results)

	for err := range results {
		assert.NoError(t, err)
	}
	return accepted.Load()
}

func TestPGTryReserveUserQuotaWithoutRedisConcurrent(t *testing.T) {
	setupPGIntegration(t, &User{}, &Token{})
	user := createReserveTestUser(t, pgReserveInitialQuota)

	accepted := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) { return TryReserveUserQuota(user.Id, pgReserveAmount) },
		func() (int, error) {
			var loaded User
			err := DB.Select("quota").First(&loaded, user.Id).Error
			return loaded.Quota, err
		},
	)

	assert.LessOrEqual(t, accepted, int64(pgReserveInitialQuota))
	assert.Equal(t, int64(pgReserveInitialQuota), accepted)
	assert.Equal(t, 0, getUserQuotaFromDB(t, user.Id))
}

func TestPGTryReserveTokenQuotaWithoutRedisConcurrent(t *testing.T) {
	setupPGIntegration(t, &User{}, &Token{})
	token := createReserveTestToken(t, pgReserveInitialQuota)

	accepted := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) {
			return TryReserveTokenQuota(token.Id, token.Key, pgReserveAmount, false)
		},
		func() (int, error) {
			var loaded Token
			err := DB.Select("remain_quota").First(&loaded, token.Id).Error
			return loaded.RemainQuota, err
		},
	)

	assert.LessOrEqual(t, accepted, int64(pgReserveInitialQuota))
	assert.Equal(t, int64(pgReserveInitialQuota), accepted)
	loaded := getTokenFromDB(t, token.Id)
	assert.Equal(t, 0, loaded.RemainQuota)
	assert.Equal(t, pgReserveInitialQuota, loaded.UsedQuota)
}

func TestPGTryReserveUserQuotaWithWarmRedisConcurrent(t *testing.T) {
	setupPGIntegration(t, &User{})
	server := useUserCacheMiniRedis(t)
	common.RedisEnabled = true
	common.BatchUpdateEnabled = false
	user := createReserveTestUser(t, pgReserveInitialQuota)
	require.NoError(t, populateUserCache(user))

	accepted := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) { return TryReserveUserQuota(user.Id, pgReserveAmount) },
		func() (int, error) {
			var loaded User
			err := DB.Select("quota").First(&loaded, user.Id).Error
			return loaded.Quota, err
		},
	)

	assert.LessOrEqual(t, accepted, int64(pgReserveInitialQuota))
	assert.Equal(t, int64(pgReserveInitialQuota), accepted)
	assert.Equal(t, 0, getUserQuotaFromDB(t, user.Id))
	cached, err := cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 0, cached.Quota)
	assert.True(t, server.Exists(getUserCacheKey(user.Id)))
}

func TestPGTryReserveTokenQuotaWithWarmRedisConcurrent(t *testing.T) {
	setupPGIntegration(t, &Token{})
	server := useUserCacheMiniRedis(t)
	common.RedisEnabled = true
	common.BatchUpdateEnabled = false
	token := createReserveTestToken(t, pgReserveInitialQuota)
	_, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)

	accepted := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) {
			return TryReserveTokenQuota(token.Id, token.Key, pgReserveAmount, false)
		},
		func() (int, error) {
			var loaded Token
			err := DB.Select("remain_quota").First(&loaded, token.Id).Error
			return loaded.RemainQuota, err
		},
	)

	assert.LessOrEqual(t, accepted, int64(pgReserveInitialQuota))
	assert.Equal(t, int64(pgReserveInitialQuota), accepted)
	loaded := getTokenFromDB(t, token.Id)
	assert.Equal(t, 0, loaded.RemainQuota)
	assert.Equal(t, pgReserveInitialQuota, loaded.UsedQuota)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 0, cached.RemainQuota)
	assert.Equal(t, pgReserveInitialQuota, cached.UsedQuota)
	assert.True(t, server.Exists(getTokenCacheKey(token.Key)))
}

func TestPGTryReserveUserQuotaRedisFailureRecoveryWithOldCache(t *testing.T) {
	setupPGIntegration(t, &User{})
	server := useUserCacheMiniRedis(t)
	common.RedisEnabled = true
	common.BatchUpdateEnabled = false
	user := createReserveTestUser(t, 300)
	require.NoError(t, populateUserCache(user))

	server.SetError("ERR injected Redis failure")
	acceptedDuringFailure := pgReserveConcurrent(
		t,
		20,
		func() (bool, error) { return TryReserveUserQuota(user.Id, pgReserveAmount) },
		func() (int, error) {
			var loaded User
			err := DB.Select("quota").First(&loaded, user.Id).Error
			return loaded.Quota, err
		},
	)
	assert.LessOrEqual(t, acceptedDuringFailure, int64(300))
	assert.Equal(t, int64(200), acceptedDuringFailure)
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	assert.True(t, server.Exists(getUserCacheKey(user.Id)), "Redis 故障时旧缓存应保留")

	server.SetError("")
	require.True(t, server.Exists(getUserCacheKey(user.Id)), "Redis 恢复前旧缓存应仍存在")
	acceptedAfterRecovery := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) { return TryReserveUserQuota(user.Id, pgReserveAmount) },
		func() (int, error) {
			var loaded User
			err := DB.Select("quota").First(&loaded, user.Id).Error
			return loaded.Quota, err
		},
	)
	assert.Equal(t, int64(100), acceptedAfterRecovery)
	assert.LessOrEqual(t, acceptedDuringFailure+acceptedAfterRecovery, int64(300))
	assert.Equal(t, 0, getUserQuotaFromDB(t, user.Id))
	if server.Exists(getUserCacheKey(user.Id)) {
		cached, err := cacheGetUserBase(user.Id)
		require.NoError(t, err)
		assert.Zero(t, cached.Quota, "恢复后的缓存应与数据库一致")
	}
}

func TestPGTryReserveTokenQuotaRedisFailureRecoveryWithOldCache(t *testing.T) {
	setupPGIntegration(t, &Token{})
	server := useUserCacheMiniRedis(t)
	common.RedisEnabled = true
	common.BatchUpdateEnabled = false
	token := createReserveTestToken(t, 300)
	_, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)

	server.SetError("ERR injected Redis failure")
	acceptedDuringFailure := pgReserveConcurrent(
		t,
		20,
		func() (bool, error) {
			return TryReserveTokenQuota(token.Id, token.Key, pgReserveAmount, false)
		},
		func() (int, error) {
			var loaded Token
			err := DB.Select("remain_quota").First(&loaded, token.Id).Error
			return loaded.RemainQuota, err
		},
	)
	assert.LessOrEqual(t, acceptedDuringFailure, int64(300))
	assert.Equal(t, int64(200), acceptedDuringFailure)
	loaded := getTokenFromDB(t, token.Id)
	assert.Equal(t, 100, loaded.RemainQuota)
	assert.Equal(t, 200, loaded.UsedQuota)
	assert.True(t, server.Exists(getTokenCacheKey(token.Key)), "Redis 故障时旧缓存应保留")

	server.SetError("")
	require.True(t, server.Exists(getTokenCacheKey(token.Key)), "Redis 恢复前旧缓存应仍存在")
	acceptedAfterRecovery := pgReserveConcurrent(
		t,
		pgReserveWorkers,
		func() (bool, error) {
			return TryReserveTokenQuota(token.Id, token.Key, pgReserveAmount, false)
		},
		func() (int, error) {
			var loaded Token
			err := DB.Select("remain_quota").First(&loaded, token.Id).Error
			return loaded.RemainQuota, err
		},
	)
	assert.Equal(t, int64(100), acceptedAfterRecovery)
	assert.LessOrEqual(t, acceptedDuringFailure+acceptedAfterRecovery, int64(300))
	loaded = getTokenFromDB(t, token.Id)
	assert.Equal(t, 0, loaded.RemainQuota)
	assert.Equal(t, 300, loaded.UsedQuota)
	if server.Exists(getTokenCacheKey(token.Key)) {
		cached, err := cacheGetTokenByKey(token.Key)
		require.NoError(t, err)
		assert.Equal(t, loaded.RemainQuota, cached.RemainQuota)
		assert.Equal(t, loaded.UsedQuota, cached.UsedQuota)
	}
}
