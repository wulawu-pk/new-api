package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBillingCompensationDB(t *testing.T) {
	t.Helper()
	oldDB := model.DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB; _ = sqlDB.Close() })
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingCompensation{}, &model.BillingLedger{}))
}

type billingCommitResponsePool struct {
	*sql.DB
	failed atomic.Bool
}

type billingCommitResponseTx struct {
	*sql.Tx
	pool *billingCommitResponsePool
}

func (pool *billingCommitResponsePool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := pool.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &billingCommitResponseTx{Tx: tx, pool: pool}, nil
}

func (tx *billingCommitResponseTx) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	if tx.pool.failed.CompareAndSwap(false, true) {
		return errors.New("injected error after successful commit")
	}
	return nil
}

func TestBillingCompensationCommittedSettlementIsNotRepeated(t *testing.T) {
	for _, leg := range []string{"wallet", "token", "subscription"} {
		t.Run(leg, func(t *testing.T) {
			setupBillingCompensationDB(t)
			user := model.User{Username: "commit-response-user", Quota: 100}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "commit-response-token", RemainQuota: 100}
			require.NoError(t, model.DB.Create(&token).Error)
			sub := model.UserSubscription{UserId: user.Id, AmountTotal: 100}
			require.NoError(t, model.DB.Create(&sub).Error)
			info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, RequestId: "commit-response", SubscriptionId: sub.Id}
			var funding FundingSource = &WalletFunding{userId: user.Id}
			if leg == "token" {
				funding = &settleTestFunding{}
			}
			if leg == "subscription" {
				funding = &SubscriptionFunding{userId: user.Id, subscriptionId: sub.Id, requestId: info.RequestId}
			}
			session := &BillingSession{relayInfo: info, funding: funding}
			originalDB := model.DB
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			model.DB = model.DB.Session(&gorm.Session{NewDB: true, Context: context.Background()})
			model.DB.Statement.ConnPool = &billingCommitResponsePool{DB: sqlDB}
			err = session.Settle(25)
			model.DB = originalDB
			require.ErrorContains(t, err, "after successful commit")
			var entries []model.BillingCompensation
			require.NoError(t, model.DB.Find(&entries).Error)
			require.NotEmpty(t, entries)
			// The original quota write really committed before the error reached the caller.
			switch leg {
			case "wallet":
				require.NoError(t, model.DB.First(&user, user.Id).Error)
				require.Equal(t, 75, user.Quota)
			case "token":
				require.NoError(t, model.DB.First(&token, token.Id).Error)
				require.Equal(t, 75, token.RemainQuota)
			case "subscription":
				require.NoError(t, model.DB.First(&sub, sub.Id).Error)
				require.EqualValues(t, 25, sub.AmountUsed)
			}
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, session.Settle(25))
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, model.DB.First(&user, user.Id).Error)
			require.NoError(t, model.DB.First(&token, token.Id).Error)
			require.NoError(t, model.DB.First(&sub, sub.Id).Error)
			if leg == "wallet" {
				require.Equal(t, 75, user.Quota)
			}
			require.Equal(t, 75, token.RemainQuota)
			require.Equal(t, 25, token.UsedQuota)
			if leg == "subscription" {
				require.EqualValues(t, 25, sub.AmountUsed)
			}
			for _, entry := range entries {
				require.NoError(t, model.DB.First(&entry, entry.Id).Error)
				require.Equal(t, "completed", entry.Status)
			}
		})
	}
}

func TestBillingCompensationCommittedRefundIsNotRepeated(t *testing.T) {
	for _, leg := range []string{"wallet", "token", "subscription"} {
		t.Run(leg, func(t *testing.T) {
			setupBillingCompensationDB(t)
			user := model.User{Username: "committed-refund", Quota: 75}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "committed-refund", RemainQuota: 75, UsedQuota: 25}
			require.NoError(t, model.DB.Create(&token).Error)
			info := &relaycommon.RelayInfo{RequestId: "refund-response", UserId: user.Id, TokenId: token.Id, TokenKey: token.Key}
			var funding FundingSource = &WalletFunding{userId: user.Id, consumed: 25}
			var sub model.UserSubscription
			if leg == "subscription" {
				sub = model.UserSubscription{UserId: user.Id, AmountTotal: 100, AmountUsed: 25}
				require.NoError(t, model.DB.Create(&sub).Error)
				require.NoError(t, model.DB.Create(&model.SubscriptionPreConsumeRecord{RequestId: info.RequestId, UserId: user.Id, UserSubscriptionId: sub.Id, PreConsumed: 25, Status: "consumed"}).Error)
				info.SubscriptionId = sub.Id
				funding = &SubscriptionFunding{userId: user.Id, requestId: info.RequestId, subscriptionId: sub.Id, preConsumed: 25}
			}
			session := &BillingSession{relayInfo: info, funding: funding, preConsumedQuota: 25, tokenConsumed: 25, fundingRefunded: leg == "token"}
			originalDB := model.DB
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			pool := &billingCommitResponsePool{DB: sqlDB}
			model.DB = model.DB.Session(&gorm.Session{NewDB: true, Context: context.Background()})
			model.DB.Statement.ConnPool = pool
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			session.Refund(ctx)
			require.Eventually(t, func() bool {
				session.mu.Lock()
				defer session.mu.Unlock()
				return !session.refundInProgress
			}, 2*time.Second, time.Millisecond)
			model.DB = originalDB
			require.True(t, pool.failed.Load())
			var entries []model.BillingCompensation
			require.NoError(t, model.DB.Find(&entries).Error)
			require.Len(t, entries, 1)
			require.Equal(t, "refund-response:refund:"+entries[0].Leg, entries[0].IdemKey)
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			session.Refund(ctx)
			require.False(t, session.NeedsRefund())
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, model.DB.First(&token, token.Id).Error)
			require.Equal(t, 100, token.RemainQuota)
			require.Zero(t, token.UsedQuota)
			if leg == "wallet" {
				require.NoError(t, model.DB.First(&user, user.Id).Error)
				require.Equal(t, 100, user.Quota)
			}
			if leg == "subscription" {
				require.NoError(t, model.DB.First(&sub, sub.Id).Error)
				require.Zero(t, sub.AmountUsed)
			}
			require.NoError(t, model.DB.First(&entries[0], entries[0].Id).Error)
			require.Equal(t, "completed", entries[0].Status)
		})
	}
}

func TestBillingCompensationMultipleReserveRollbacksHaveDistinctKeys(t *testing.T) {
	setupBillingCompensationDB(t)
	user := model.User{Username: "multiple-rollbacks", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "multiple-rollbacks", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	session := &BillingSession{relayInfo: &relaycommon.RelayInfo{RequestId: "multiple-rollbacks", UserId: user.Id, TokenId: token.Id, TokenKey: token.Key}, funding: &WalletFunding{userId: user.Id}}
	callback := "test:multiple-reserve-rollbacks"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "tokens" {
			db.AddError(errors.New("token reserve failed"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(callback) })
	for range 2 {
		require.Error(t, session.ReserveBeforeSubmit(10))
	}
	var keys []string
	require.NoError(t, model.DB.Model(&model.BillingLedger{}).Order("idem_key").Pluck("idem_key", &keys).Error)
	require.Equal(t, []string{"multiple-rollbacks:reserve_rollback:funding:1", "multiple-rollbacks:reserve_rollback:funding:2"}, keys)
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.Equal(t, 100, user.Quota)
}

func TestBillingCompensationCommittedRollbacksAreNotRepeated(t *testing.T) {
	for _, path := range []string{"preconsume_token", "reserve_wallet", "reserve_subscription"} {
		t.Run(path, func(t *testing.T) {
			setupBillingCompensationDB(t)
			user := model.User{Username: "committed-rollback", Quota: 100}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "committed-rollback", RemainQuota: 100}
			require.NoError(t, model.DB.Create(&token).Error)
			sub := model.UserSubscription{UserId: user.Id, AmountTotal: 100}
			require.NoError(t, model.DB.Create(&sub).Error)
			info := &relaycommon.RelayInfo{RequestId: "committed-rollback", UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, SubscriptionId: sub.Id}
			var funding FundingSource = &WalletFunding{userId: user.Id}
			fundingTable := "users"
			kind, leg := "reserve_rollback", "funding"
			if path == "preconsume_token" {
				funding = failingPreConsumeFunding{}
				fundingTable, kind, leg = "tokens", "preconsume_rollback", "token"
			}
			if path == "reserve_subscription" {
				funding = &SubscriptionFunding{userId: user.Id, requestId: info.RequestId, subscriptionId: sub.Id}
				fundingTable, leg = "user_subscriptions", "subscription_extra"
			}
			session := &BillingSession{relayInfo: info, funding: funding}
			originalDB := model.DB
			sqlDB, err := model.DB.DB()
			require.NoError(t, err)
			pool := &billingCommitResponsePool{DB: sqlDB}
			pool.failed.Store(true)
			model.DB = model.DB.Session(&gorm.Session{NewDB: true, Context: context.Background()})
			model.DB.Statement.ConnPool = pool
			callback := "test:committed-rollback"
			updates := 0
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
				if db.Statement.Table == fundingTable {
					updates++
					if updates == 2 {
						pool.failed.Store(false)
					}
				}
				if path != "preconsume_token" && db.Statement.Table == "tokens" {
					db.AddError(errors.New("token reserve rejected"))
				}
			}))
			if path == "preconsume_token" {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				require.NotNil(t, session.preConsume(ctx, 10))
			} else {
				require.Error(t, session.ReserveBeforeSubmit(10))
			}
			require.NoError(t, model.DB.Callback().Update().Remove(callback))
			model.DB = originalDB
			var entries []model.BillingCompensation
			require.NoError(t, model.DB.Find(&entries).Error)
			require.Len(t, entries, 1)
			require.Equal(t, kind, entries[0].Kind)
			require.Equal(t, leg, entries[0].Leg)
			require.Contains(t, entries[0].LastError, "after successful commit")
			expectedKey := "committed-rollback:" + kind + ":" + leg + ":1"
			if path == "preconsume_token" {
				expectedKey = "committed-rollback:preconsume_rollback:token:wallet"
			}
			require.Equal(t, expectedKey, entries[0].IdemKey)
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, model.DB.First(&user, user.Id).Error)
			require.NoError(t, model.DB.First(&token, token.Id).Error)
			require.NoError(t, model.DB.First(&sub, sub.Id).Error)
			require.Equal(t, 100, user.Quota)
			require.Equal(t, 100, token.RemainQuota)
			require.Zero(t, token.UsedQuota)
			require.Zero(t, sub.AmountUsed)
			require.NoError(t, model.DB.First(&entries[0], entries[0].Id).Error)
			require.Equal(t, "completed", entries[0].Status)
		})
	}
}

func TestBillingLedgerCleanupOnlySchedulesExpiredUnprotectedRows(t *testing.T) {
	setupBillingCompensationDB(t)
	handler := billingLedgerCleanupHandler{}
	require.False(t, handler.Enabled())
	old := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, model.DB.Create(&model.BillingLedger{IdemKey: "protected", CreatedAt: old}).Error)
	require.NoError(t, model.DB.Create(&model.BillingCompensation{IdemKey: "protected", Status: "pending"}).Error)
	require.False(t, handler.Enabled())
	require.NoError(t, model.DB.Create(&model.BillingLedger{IdemKey: "fresh"}).Error)
	require.False(t, handler.Enabled())
	require.NoError(t, model.DB.Create(&model.BillingLedger{IdemKey: "expired", CreatedAt: old}).Error)
	require.True(t, handler.Enabled())
	require.NoError(t, model.DeleteExpiredBillingLedgers(context.Background(), time.Now().Add(-7*24*time.Hour)))
	require.False(t, handler.Enabled())
	var keys []string
	require.NoError(t, model.DB.Model(&model.BillingLedger{}).Order("idem_key").Pluck("idem_key", &keys).Error)
	require.Equal(t, []string{"fresh", "protected"}, keys)
}

type failingPreConsumeFunding struct{}

func (failingPreConsumeFunding) Source() string { return BillingSourceWallet }
func (failingPreConsumeFunding) PreConsume(int) error {
	return errors.New("injected funding pre-consume failure")
}
func (failingPreConsumeFunding) Settle(int) error { return nil }
func (failingPreConsumeFunding) Refund() error    { return nil }

func TestBillingCompensationPersistsFailedPreConsumeTokenRollback(t *testing.T) {
	setupBillingCompensationDB(t)
	token := model.Token{UserId: 777780, Key: "pre-consume-rollback-token", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	callback := "test:pre-consume-token-rollback-failure"
	callbackUpdates := 0
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "tokens" {
			callbackUpdates++
			if callbackUpdates == 2 {
				db.AddError(errors.New("injected token rollback failure"))
			}
		}
	}))
	defer model.DB.Callback().Update().Remove(callback)

	session := &BillingSession{
		relayInfo: &relaycommon.RelayInfo{UserId: token.UserId, TokenId: token.Id, TokenKey: token.Key},
		funding:   failingPreConsumeFunding{},
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	require.NotNil(t, session.preConsume(ctx, 10))

	var count int64
	require.NoError(t, model.DB.Model(&model.BillingCompensation{}).Where("leg = ? AND status = ?", "token", "pending").Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))

	var saved model.Token
	require.NoError(t, model.DB.First(&saved, token.Id).Error)
	require.Equal(t, 100, saved.RemainQuota)
	require.Equal(t, 0, saved.UsedQuota)
}

func TestBillingCompensationPersistsFailedReserveFundingRollback(t *testing.T) {
	setupBillingCompensationDB(t)
	user := model.User{Username: "reserve-rollback-user", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "reserve-rollback-token", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	updates := 0
	callback := "test:reserve-funding-rollback-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "users" {
			updates++
			if updates == 2 {
				db.AddError(errors.New("injected reserve funding rollback failure"))
			}
		}
		if db.Statement.Table == "tokens" {
			db.AddError(errors.New("injected reserve token failure"))
		}
	}))
	defer model.DB.Callback().Update().Remove(callback)

	session := &BillingSession{
		relayInfo: &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key},
		funding:   &WalletFunding{userId: user.Id},
	}
	require.Error(t, session.ReserveBeforeSubmit(10))

	var count int64
	require.NoError(t, model.DB.Model(&model.BillingCompensation{}).Where("leg = ? AND status = ?", "funding", "pending").Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))

	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.Equal(t, 100, user.Quota)

	// 回滚补偿完成后，会话仍须结算后续的实际用量。
	require.NoError(t, session.Settle(10))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.Equal(t, 90, user.Quota)
	require.Equal(t, 90, token.RemainQuota)
}

func TestBillingCompensationReserveRollbackDoesNotRepeatRefund(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		t.Run(source, func(t *testing.T) {
			setupBillingCompensationDB(t)
			user := model.User{Username: "reserve-refund-user", Quota: 90}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "reserve-refund-token", RemainQuota: 90, UsedQuota: 10}
			require.NoError(t, model.DB.Create(&token).Error)
			info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, RequestId: "reserve-refund"}
			var funding FundingSource = &WalletFunding{userId: user.Id, consumed: 10}
			fundingTable := "users"
			leg := "funding"
			var sub model.UserSubscription
			if source == BillingSourceSubscription {
				sub = model.UserSubscription{UserId: user.Id, AmountUsed: 10, AmountTotal: 100}
				require.NoError(t, model.DB.Create(&sub).Error)
				record := model.SubscriptionPreConsumeRecord{RequestId: info.RequestId, UserId: user.Id, UserSubscriptionId: sub.Id, PreConsumed: 10, Status: "consumed"}
				require.NoError(t, model.DB.Create(&record).Error)
				info.SubscriptionId = sub.Id
				funding = &SubscriptionFunding{userId: user.Id, requestId: info.RequestId, subscriptionId: sub.Id, preConsumed: 10}
				fundingTable = "user_subscriptions"
				leg = "subscription_extra"
			}
			session := &BillingSession{relayInfo: info, funding: funding, preConsumedQuota: 10, tokenConsumed: 10}
			updates := 0
			callback := "test:reserve-rollback-refund-failure"
			require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
				if db.Statement.Table == fundingTable {
					updates++
					if updates == 2 {
						db.AddError(errors.New("injected reserve rollback failure"))
					}
				}
				if db.Statement.Table == "tokens" {
					db.AddError(errors.New("injected token reserve failure"))
				}
			}))
			defer model.DB.Callback().Update().Remove(callback)
			require.Error(t, session.ReserveBeforeSubmit(20))
			var entries []model.BillingCompensation
			require.NoError(t, model.DB.Find(&entries).Error)
			require.Len(t, entries, 1)
			require.Equal(t, -10, entries[0].Amount)
			require.Equal(t, leg, entries[0].Leg)
			require.Equal(t, "reserve_rollback", entries[0].Kind)
			require.NoError(t, model.DB.Callback().Update().Remove(callback))
			require.NoError(t, RunBillingCompensationOnce(context.Background()))

			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			session.Refund(ctx)
			require.Eventually(t, func() bool {
				session.mu.Lock()
				defer session.mu.Unlock()
				return !session.refundInProgress
			}, 2*time.Second, time.Millisecond)
			session.Refund(ctx)
			require.False(t, session.NeedsRefund())
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, model.DB.First(&token, token.Id).Error)
			require.Equal(t, 100, token.RemainQuota)
			require.Equal(t, 0, token.UsedQuota)
			if source == BillingSourceWallet {
				require.NoError(t, model.DB.First(&user, user.Id).Error)
				require.Equal(t, 100, user.Quota)
			} else {
				require.NoError(t, model.DB.First(&sub, sub.Id).Error)
				require.Zero(t, sub.AmountUsed)
			}
			require.NoError(t, model.DB.First(&entries[0], entries[0].Id).Error)
			require.Equal(t, "completed", entries[0].Status)
		})
	}
}

func TestBillingCompensationPersistsFailedTokenSettlement(t *testing.T) {
	setupBillingCompensationDB(t)
	token := model.Token{UserId: 777779, Key: "compensation-test-key", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	t.Cleanup(func() { model.DB.Unscoped().Delete(&token) })
	callback := "test:compensation-token-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "tokens" {
			db.AddError(errors.New("injected token failure"))
		}
	}))
	defer model.DB.Callback().Update().Remove(callback)
	session := &BillingSession{relayInfo: &relaycommon.RelayInfo{UserId: token.UserId, TokenId: token.Id, TokenKey: token.Key}, funding: &settleTestFunding{}, preConsumedQuota: 10}
	require.Error(t, session.Settle(20))
	var count int64
	require.NoError(t, model.DB.Table("billing_compensations").Where("token_id = ? AND status = ?", token.Id, "pending").Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	var saved model.Token
	require.NoError(t, model.DB.First(&saved, token.Id).Error)
	require.Equal(t, 90, saved.RemainQuota)
	require.Equal(t, 10, saved.UsedQuota)
	require.NoError(t, model.DB.Table("billing_compensations").Where("token_id = ? AND status = ?", token.Id, "completed").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestBillingCompensationPersistsFailedWalletSettlement(t *testing.T) {
	setupBillingCompensationDB(t)
	user := model.User{Username: "billing-compensation-user", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "wallet-compensation-test", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	callback := "test:compensation-wallet-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "users" {
			db.AddError(errors.New("injected wallet failure"))
		}
	}))
	session := &BillingSession{relayInfo: &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key}, funding: &WalletFunding{userId: user.Id}, preConsumedQuota: 10}
	require.Error(t, session.Settle(20))
	var count int64
	require.NoError(t, model.DB.Model(&model.BillingCompensation{}).Where("status = ?", "pending").Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.False(t, session.NeedsRefund())
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, session.Settle(20))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.Equal(t, 90, user.Quota)
	require.Equal(t, 90, token.RemainQuota)
}

func TestBillingCompensationSubscriptionRefund(t *testing.T) {
	setupBillingCompensationDB(t)
	sub := model.UserSubscription{UserId: 7, AmountUsed: 30, AmountTotal: 100}
	require.NoError(t, model.DB.Create(&sub).Error)
	record := model.SubscriptionPreConsumeRecord{RequestId: "subscription-refund-compensation", UserId: 7, UserSubscriptionId: sub.Id, PreConsumed: 20, Status: "consumed"}
	require.NoError(t, model.DB.Create(&record).Error)
	entry := model.BillingCompensation{UserId: 7, FundingSource: "subscription", SubscriptionId: sub.Id, RequestId: record.RequestId, Amount: -20, Leg: "funding", Kind: "refund", Status: "pending"}
	require.NoError(t, model.DB.Create(&entry).Error)
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, model.DB.First(&sub, sub.Id).Error)
	require.NoError(t, model.DB.First(&record, record.Id).Error)
	require.EqualValues(t, 10, sub.AmountUsed)
	require.Equal(t, "refunded", record.Status)
}

func TestBillingCompensationPersistsFailedRefundLegs(t *testing.T) {
	setupBillingCompensationDB(t)
	user := model.User{Username: "billing-refund-user", Quota: 90}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "refund-compensation-test", RemainQuota: 90, UsedQuota: 10}
	require.NoError(t, model.DB.Create(&token).Error)
	callback := "test:compensation-refund-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "users" || db.Statement.Table == "tokens" {
			db.AddError(errors.New("injected refund failure"))
		}
	}))
	session := &BillingSession{relayInfo: &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key}, funding: &WalletFunding{userId: user.Id, consumed: 10}, preConsumedQuota: 10, tokenConsumed: 10}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	session.Refund(ctx)
	require.Eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return !session.refundInProgress
	}, 2*time.Second, time.Millisecond)
	var count int64
	require.NoError(t, model.DB.Model(&model.BillingCompensation{}).Where("status = ?", "pending").Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, model.DB.First(&user, user.Id).Error)
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.Equal(t, 100, user.Quota)
	require.Equal(t, 100, token.RemainQuota)
}

func TestBillingCompensationMarksRepeatedFailureForManualHandling(t *testing.T) {
	setupBillingCompensationDB(t)
	entry := model.BillingCompensation{UserId: 9876, FundingSource: "wallet", Amount: 10, Leg: "funding", Kind: "settle", Status: "pending"}
	require.NoError(t, model.DB.Create(&entry).Error)
	for attempt := 0; attempt < billingCompensationMaxAttempts; attempt++ {
		require.NoError(t, RunBillingCompensationOnce(context.Background()))
	}
	require.NoError(t, model.DB.First(&entry, entry.Id).Error)
	require.Equal(t, "manual", entry.Status)
	require.Equal(t, billingCompensationMaxAttempts, entry.Attempts)
	require.NotEmpty(t, entry.LastError)
}

func TestBillingCompensationRollsBackClaimAndQuotaTogether(t *testing.T) {
	setupBillingCompensationDB(t)
	token := model.Token{UserId: 8, Key: "compensation-rollback", RemainQuota: 100}
	require.NoError(t, model.DB.Create(&token).Error)
	entry := model.BillingCompensation{IdemKey: "compensation-rollback:settle:token", UserId: 8, TokenId: token.Id, Amount: 10, Leg: "token", Kind: "settle", Status: "pending"}
	require.NoError(t, model.DB.Create(&entry).Error)
	updates := 0
	callback := "test:compensation-completion-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callback, func(db *gorm.DB) {
		if db.Statement.Table == "billing_compensations" {
			updates++
			if updates == 2 {
				db.AddError(errors.New("injected completion failure"))
			}
		}
	}))
	_, err := model.ApplyBillingCompensation(entry.Id)
	require.Error(t, err)
	require.NoError(t, model.DB.Callback().Update().Remove(callback))
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.NoError(t, model.DB.First(&entry, entry.Id).Error)
	require.Equal(t, 100, token.RemainQuota)
	require.Equal(t, "pending", entry.Status)
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, model.DB.First(&token, token.Id).Error)
	require.Equal(t, 90, token.RemainQuota)
}
