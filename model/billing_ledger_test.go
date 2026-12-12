package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBillingLedgerTest(t *testing.T) {
	t.Helper()
	oldDB, oldRedis := DB, common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	DB, common.RedisEnabled = db, false
	t.Cleanup(func() { DB, common.RedisEnabled = oldDB, oldRedis; _ = sqlDB.Close() })
	require.NoError(t, DB.AutoMigrate(&User{}, &Token{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &BillingLedger{}))
}

type billingLedgerCommitErrorPool struct{ *sql.DB }

type billingLedgerCommitErrorTx struct{ *sql.Tx }

var errBillingLedgerCommitResponse = errors.New("commit succeeded but response failed")

func (pool billingLedgerCommitErrorPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := pool.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &billingLedgerCommitErrorTx{tx}, nil
}

func (tx billingLedgerCommitErrorTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errBillingLedgerCommitResponse
}

func TestBillingLedgerCommitResponseFailure(t *testing.T) {
	for _, leg := range []string{"wallet", "token", "subscription"} {
		t.Run(leg, func(t *testing.T) {
			setupBillingLedgerTest(t)
			user := createReserveTestUser(t, 100)
			token := createReserveTestToken(t, 100)
			sub := UserSubscription{UserId: user.Id, AmountTotal: 100}
			require.NoError(t, DB.Create(&sub).Error)
			entry := BillingLedger{IdemKey: "commit:settle:" + leg, UserId: user.Id, TokenId: token.Id, FundingSource: leg, SubscriptionId: sub.Id, Leg: "funding", Kind: "settle", Amount: 25}
			if leg == "token" {
				entry.Leg = "token"
			}
			cache := miniredis.RunT(t)
			oldRDB := common.RDB
			client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
			common.RDB, common.RedisEnabled = client, true
			t.Cleanup(func() { common.RDB = oldRDB; _ = client.Close() })
			cacheKey := getUserCacheKey(user.Id)
			if leg == "token" {
				cacheKey = getTokenCacheKey(token.Key)
			}
			cache.Set(cacheKey, "stale quota")
			originalDB := DB
			sqlDB, err := DB.DB()
			require.NoError(t, err)
			DB = DB.Session(&gorm.Session{NewDB: true, Context: context.Background()})
			DB.Statement.ConnPool = billingLedgerCommitErrorPool{sqlDB}
			err = ApplyBillingLedger(&entry)
			DB = originalDB
			require.ErrorIs(t, err, errBillingLedgerCommitResponse)
			if leg != "subscription" {
				assert.False(t, cache.Exists(cacheKey), "uncertain commit must also invalidate cached quota")
			}
			// Replay uses the same persisted key despite the failed commit acknowledgement.
			require.NoError(t, ApplyBillingLedger(&entry))
			switch leg {
			case "wallet":
				assert.Equal(t, 75, getUserQuotaFromDB(t, user.Id))
			case "token":
				assert.Equal(t, 75, getTokenFromDB(t, token.Id).RemainQuota)
				assert.Equal(t, 25, getTokenFromDB(t, token.Id).UsedQuota)
			case "subscription":
				require.NoError(t, DB.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 25, sub.AmountUsed)
			}
			var count int64
			require.NoError(t, DB.Model(&BillingLedger{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestBillingLedgerConcurrentSameKey(t *testing.T) {
	setupBillingLedgerTest(t)
	user := createReserveTestUser(t, 100)
	start := make(chan struct{})
	errs := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			<-start
			errs <- ApplyBillingLedger(&BillingLedger{IdemKey: "request:settle:funding", UserId: user.Id, FundingSource: "wallet", Leg: "funding", Kind: "settle", Amount: 30})
		})
	}
	close(start)
	workers.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 70, getUserQuotaFromDB(t, user.Id))
	var count int64
	require.NoError(t, DB.Model(&BillingLedger{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestBillingLedgerDuplicateMatchedRowsDoesNotConsumeAgain(t *testing.T) {
	setupBillingLedgerTest(t)
	user := createReserveTestUser(t, 100)
	callback := "test:ledger-client-found-rows"
	require.NoError(t, DB.Callback().Create().After("gorm:create").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "billing_ledgers" && db.Error == nil && db.RowsAffected == 0 {
			// MySQL CLIENT_FOUND_ROWS reports its duplicate-key no-op as a match.
			db.RowsAffected = 1
		}
	}))
	t.Cleanup(func() { _ = DB.Callback().Create().Remove(callback) })
	for range 2 {
		require.NoError(t, ApplyBillingLedger(&BillingLedger{IdemKey: "matched:settle:funding", UserId: user.Id, FundingSource: "wallet", Leg: "funding", Kind: "settle", Amount: 30}))
	}
	assert.Equal(t, 70, getUserQuotaFromDB(t, user.Id))
}

func TestBillingLedgerQuotaLegs(t *testing.T) {
	for _, leg := range []string{"wallet", "token", "subscription"} {
		t.Run(leg, func(t *testing.T) {
			setupBillingLedgerTest(t)
			user := createReserveTestUser(t, 100)
			token := createReserveTestToken(t, 100)
			sub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 0}
			require.NoError(t, DB.Create(&sub).Error)
			entry := BillingLedger{IdemKey: "legs:settle:" + leg, RequestId: "legs", UserId: user.Id, TokenId: token.Id, SubscriptionId: sub.Id, FundingSource: leg, Leg: "funding", Kind: "settle", Amount: 25}
			if leg == "token" {
				entry.Leg = "token"
				require.NoError(t, DB.Delete(&token).Error)
			}
			require.NoError(t, ApplyBillingLedger(&entry))
			retry := entry
			retry.TokenKey = ""
			require.NoError(t, ApplyBillingLedger(&retry))
			switch leg {
			case "wallet":
				assert.Equal(t, 75, getUserQuotaFromDB(t, user.Id))
			case "token":
				var updated Token
				require.NoError(t, DB.Unscoped().First(&updated, token.Id).Error)
				assert.Equal(t, 75, updated.RemainQuota)
				assert.Equal(t, 25, updated.UsedQuota)
				assert.Positive(t, updated.AccessedTime)
				assert.Equal(t, token.Key, retry.TokenKey)
			case "subscription":
				require.NoError(t, DB.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 25, sub.AmountUsed)
			}
			// A failing later operation in the caller's transaction rolls back both writes.
			entry.IdemKey = "legs:rollback:" + leg
			entry.Id = 0
			failure := errors.New("abort transaction")
			require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
				if err := applyBillingLedgerTx(tx, &entry); err != nil {
					return err
				}
				return failure
			}), failure)
			var count int64
			require.NoError(t, DB.Model(&BillingLedger{}).Where("idem_key = ?", entry.IdemKey).Count(&count).Error)
			assert.Zero(t, count)
			switch leg {
			case "wallet":
				assert.Equal(t, 75, getUserQuotaFromDB(t, user.Id))
			case "token":
				var updated Token
				require.NoError(t, DB.Unscoped().First(&updated, token.Id).Error)
				assert.Equal(t, 75, updated.RemainQuota)
			case "subscription":
				require.NoError(t, DB.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 25, sub.AmountUsed)
			}
		})
	}
}

func TestBillingLedgerRetryAfterRollback(t *testing.T) {
	setupBillingLedgerTest(t)
	user := createReserveTestUser(t, 100)
	entry := BillingLedger{IdemKey: "retry:settle:funding", UserId: user.Id, FundingSource: "wallet", Leg: "funding", Kind: "settle", Amount: 10}
	failure := errors.New("rollback")
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		if err := applyBillingLedgerTx(tx, &entry); err != nil {
			return err
		}
		return failure
	}), failure)
	// SQLite may assign the rolled-back ID to another request before the retry.
	require.NoError(t, ApplyBillingLedger(&BillingLedger{IdemKey: "other:settle:funding", UserId: user.Id, FundingSource: "wallet", Leg: "funding", Kind: "settle", Amount: 5}))
	require.NoError(t, ApplyBillingLedger(&entry))
	assert.Equal(t, 85, getUserQuotaFromDB(t, user.Id))
}

func TestBillingLedgerRefundsAndFailedQuotaRollback(t *testing.T) {
	setupBillingLedgerTest(t)
	user := createReserveTestUser(t, 100)
	token := createReserveTestToken(t, 100)
	require.NoError(t, DB.Model(&token).Update("used_quota", 30).Error)
	sub := UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 30}
	require.NoError(t, DB.Create(&sub).Error)
	record := SubscriptionPreConsumeRecord{RequestId: "refund", UserId: user.Id, UserSubscriptionId: sub.Id, PreConsumed: 30, Status: "consumed"}
	require.NoError(t, DB.Create(&record).Error)
	for _, leg := range []string{"wallet", "token", "subscription"} {
		entry := BillingLedger{IdemKey: "refund:refund:" + leg, RequestId: record.RequestId, UserId: user.Id, TokenId: token.Id, FundingSource: leg, SubscriptionId: sub.Id, Leg: "funding", Kind: "refund", Amount: -30}
		if leg == "token" {
			entry.Leg = "token"
		}
		require.NoError(t, ApplyBillingLedger(&entry))
		require.NoError(t, ApplyBillingLedger(&entry))
	}
	assert.Equal(t, 130, getUserQuotaFromDB(t, user.Id))
	assert.Equal(t, 130, getTokenFromDB(t, token.Id).RemainQuota)
	assert.Zero(t, getTokenFromDB(t, token.Id).UsedQuota)
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	require.NoError(t, DB.First(&record, record.Id).Error)
	assert.Equal(t, "refunded", record.Status)
	// A distinct retry key still honors the existing pre-consume refund marker.
	require.NoError(t, ApplyBillingLedger(&BillingLedger{IdemKey: "refund:refund:alias", RequestId: record.RequestId, UserId: user.Id, SubscriptionId: sub.Id, FundingSource: "subscription", Leg: "funding", Kind: "refund", Amount: -30}))
	for _, entry := range []BillingLedger{
		{IdemKey: "fail:subscription", UserId: user.Id, SubscriptionId: sub.Id, FundingSource: "subscription", Leg: "funding", Kind: "settle", Amount: 101},
		{IdemKey: "fail:mismatch", UserId: user.Id + 1, SubscriptionId: sub.Id, FundingSource: "subscription", Leg: "funding", Kind: "refund", RequestId: record.RequestId, Amount: -30},
		{IdemKey: "fail:token", TokenId: token.Id + 1, Leg: "token", Amount: 10},
		{IdemKey: "fail:wallet", UserId: user.Id + 1, FundingSource: "wallet", Leg: "funding", Amount: 10},
	} {
		require.Error(t, ApplyBillingLedger(&entry))
		var count int64
		require.NoError(t, DB.Model(&BillingLedger{}).Where("idem_key = ?", entry.IdemKey).Count(&count).Error)
		assert.Zero(t, count)
	}
	require.NoError(t, DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
}

func TestBillingLedgerCleanupMissingCompensationKey(t *testing.T) {
	setupBillingLedgerTest(t)
	require.NoError(t, DB.Exec("CREATE TABLE billing_compensations (id integer PRIMARY KEY, status varchar(32))").Error)
	cutoff := time.Now()
	require.NoError(t, DB.Create(&BillingLedger{IdemKey: "keep", CreatedAt: cutoff.Add(-time.Hour)}).Error)
	require.Error(t, DeleteExpiredBillingLedgers(context.Background(), cutoff))
	var count int64
	require.NoError(t, DB.Model(&BillingLedger{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestBillingLedgerMigrationCleanup(t *testing.T) {
	setupBillingLedgerTest(t)
	require.NoError(t, DB.AutoMigrate(&BillingCompensation{}))
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, key := range []string{"expired", "boundary", "fresh", "pending", "processing", "manual", "completed"} {
		created := cutoff.Add(-time.Second)
		if key == "boundary" {
			created = cutoff
		}
		if key == "fresh" {
			created = cutoff.Add(time.Second)
		}
		require.NoError(t, DB.Create(&BillingLedger{IdemKey: key, CreatedAt: created}).Error)
	}
	for _, status := range []string{"pending", "processing", "manual", "completed"} {
		require.NoError(t, DB.Create(&BillingCompensation{IdemKey: status, Status: status}).Error)
	}
	for range 2 {
		require.NoError(t, DB.AutoMigrate(&BillingLedger{}))
	}
	assert.Error(t, DB.Create(&BillingLedger{IdemKey: "expired"}).Error)
	assert.True(t, HasExpiredBillingLedgers(cutoff))
	require.NoError(t, DeleteExpiredBillingLedgers(context.Background(), cutoff))
	var keys []string
	require.NoError(t, DB.Model(&BillingLedger{}).Order("idem_key").Pluck("idem_key", &keys).Error)
	assert.Equal(t, []string{"boundary", "fresh", "manual", "pending", "processing"}, keys)
	assert.False(t, HasExpiredBillingLedgers(cutoff))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, DeleteExpiredBillingLedgers(ctx, cutoff), context.Canceled)
}
