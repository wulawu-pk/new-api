package service

import (
	"context"
	"errors"
	"net/http/httptest"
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
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingCompensation{}))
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
			require.Equal(t, "refund", entries[0].Kind)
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
	entry := model.BillingCompensation{UserId: 8, TokenId: token.Id, Amount: 10, Leg: "token", Kind: "settle", Status: "pending"}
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
