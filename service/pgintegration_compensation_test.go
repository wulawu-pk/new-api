//go:build pgintegration

package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const pgCompensationWorkers = 32

type pgCompensationResult struct {
	applied bool
	err     error
}

// 全部并发请求结束后才能断言和清理 schema。
func pgConcurrentCompensationCalls(call func(int) (bool, error)) []pgCompensationResult {
	results := make([]pgCompensationResult, pgCompensationWorkers)
	start := make(chan struct{})
	var ready, workers sync.WaitGroup
	ready.Add(pgCompensationWorkers)
	for i := range pgCompensationWorkers {
		workers.Go(func() {
			ready.Done()
			<-start
			results[i].applied, results[i].err = call(i)
		})
	}
	ready.Wait()
	close(start)
	workers.Wait()
	return results
}

func pgRequireCompensationResults(t *testing.T, results []pgCompensationResult, wantApplied int) {
	t.Helper()
	applied := 0
	for i, result := range results {
		require.NoError(t, result.err, "worker %d", i)
		if result.applied {
			applied++
		}
	}
	assert.Equal(t, wantApplied, applied)
}

func TestPGApplyBillingCompensationConcurrentWalletAndToken(t *testing.T) {
	for _, leg := range []string{"funding", "token"} {
		for _, amount := range []int{17, -17} {
			t.Run(fmt.Sprintf("%s/amount_%d", leg, amount), func(t *testing.T) {
				db := setupPGIntegration(t, &model.User{}, &model.Token{}, &model.BillingCompensation{})
				user := model.User{Username: "pg-compensation-user", Quota: 200, UsedQuota: 70}
				require.NoError(t, db.Create(&user).Error)
				token := model.Token{UserId: user.Id, Key: "pg-compensation-token", RemainQuota: 200, UsedQuota: 70}
				require.NoError(t, db.Create(&token).Error)
				kind := "settle"
				if amount < 0 {
					kind = "refund"
				}
				entry := model.BillingCompensation{
					UserId: user.Id, TokenId: token.Id, FundingSource: "wallet",
					RequestId: "pg-compensation", Amount: amount, Leg: leg,
					Kind: kind, Status: "pending", LastError: "original failure",
				}
				require.NoError(t, db.Create(&entry).Error)

				results := pgConcurrentCompensationCalls(func(int) (bool, error) {
					return model.ApplyBillingCompensation(entry.Id)
				})
				pgRequireCompensationResults(t, results, 1)
				applied, err := model.ApplyBillingCompensation(entry.Id)
				require.NoError(t, err)
				assert.False(t, applied)
				require.NoError(t, db.First(&user, user.Id).Error)
				require.NoError(t, db.First(&token, token.Id).Error)
				if leg == "funding" {
					assert.Equal(t, 200-amount, user.Quota)
					assert.Equal(t, 200, token.RemainQuota)
					assert.Equal(t, 70, token.UsedQuota)
				} else {
					assert.Equal(t, 200, user.Quota)
					assert.Equal(t, 200-amount, token.RemainQuota)
					assert.Equal(t, 70+amount, token.UsedQuota)
				}
				assert.Equal(t, 70, user.UsedQuota)
				require.NoError(t, db.First(&entry, entry.Id).Error)
				assert.Equal(t, "completed", entry.Status)
				assert.Empty(t, entry.LastError)
				assert.Zero(t, entry.Attempts)
			})
		}
	}
}

func TestPGRunBillingCompensationOnceConcurrentSameScan(t *testing.T) {
	db := setupPGIntegration(t, &model.User{}, &model.Token{}, &model.BillingCompensation{})
	user := model.User{Username: "pg-compensation-runner", Quota: 200}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "pg-compensation-runner-token", RemainQuota: 200, UsedQuota: 70}
	require.NoError(t, db.Create(&token).Error)
	entries := []model.BillingCompensation{
		{UserId: user.Id, TokenId: token.Id, FundingSource: "wallet", Amount: -17, Leg: "funding", Kind: "refund", Status: "pending", LastError: "wallet failure"},
		{UserId: user.Id, TokenId: token.Id, FundingSource: "wallet", Amount: -17, Leg: "token", Kind: "refund", Status: "pending", LastError: "token failure"},
	}
	require.NoError(t, db.Create(&entries).Error)

	// 等所有执行器读到同一批待补偿记录后，再一起开始认领。
	// 查询回调位于 GORM 关闭结果集之后。
	var scans sync.WaitGroup
	scans.Add(pgCompensationWorkers)
	const callback = "pgtest:compensation-same-scan"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]model.BillingCompensation); ok {
			scans.Done()
			scans.Wait()
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	results := pgConcurrentCompensationCalls(func(int) (bool, error) {
		return false, RunBillingCompensationOnce(context.Background())
	})
	pgRequireCompensationResults(t, results, 0)
	require.NoError(t, db.Callback().Query().Remove(callback))
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 217, user.Quota)
	assert.Equal(t, 217, token.RemainQuota)
	assert.Equal(t, 53, token.UsedQuota)
	var saved []model.BillingCompensation
	require.NoError(t, db.Order("id").Find(&saved).Error)
	require.Len(t, saved, 2)
	for _, entry := range saved {
		assert.Equal(t, "completed", entry.Status)
		assert.Empty(t, entry.LastError)
		assert.Zero(t, entry.Attempts)
	}
	// 先核对并发执行的结果，再验证后续重复扫描不会再次入账。
	require.NoError(t, RunBillingCompensationOnce(context.Background()))
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, 217, user.Quota)
	assert.Equal(t, 217, token.RemainQuota)
	assert.Equal(t, 53, token.UsedQuota)
}

// 通过真实预扣入口创建并重放退款记录。
// 保留无关的 70 额度消费，使重复退款可被观测。
func pgSubscriptionRefundFixture(t *testing.T, db *gorm.DB) (model.UserSubscription, model.SubscriptionPreConsumeRecord) {
	t.Helper()
	plan := model.SubscriptionPlan{Title: "PG compensation plan", QuotaResetPeriod: model.SubscriptionResetNever}
	require.NoError(t, db.Create(&plan).Error)
	model.InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { model.InvalidateSubscriptionPlanCache(plan.Id) })
	sub := model.UserSubscription{
		UserId: 71, PlanId: plan.Id, AmountTotal: 200, AmountUsed: 70,
		Status: "active", StartTime: time.Now().Add(-time.Hour).Unix(), EndTime: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&sub).Error)
	requestID := "pg-subscription-refund"
	consumed, err := model.PreConsumeUserSubscription(requestID, sub.UserId, "pg-model", 0, 20)
	require.NoError(t, err)
	require.NotNil(t, consumed)
	assert.Equal(t, sub.Id, consumed.UserSubscriptionId)
	assert.EqualValues(t, 20, consumed.PreConsumed)
	assert.EqualValues(t, 70, consumed.AmountUsedBefore)
	assert.EqualValues(t, 90, consumed.AmountUsedAfter)
	replayed, err := model.PreConsumeUserSubscription(requestID, sub.UserId, "pg-model", 0, 20)
	require.NoError(t, err)
	require.NotNil(t, replayed)
	assert.Equal(t, sub.Id, replayed.UserSubscriptionId)
	assert.EqualValues(t, 20, replayed.PreConsumed)
	assert.EqualValues(t, 90, replayed.AmountUsedBefore)
	assert.EqualValues(t, 90, replayed.AmountUsedAfter)
	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, db.Where("request_id = ?", requestID).First(&record).Error)
	assert.Equal(t, "consumed", record.Status)
	assert.EqualValues(t, 20, record.PreConsumed)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 90, sub.AmountUsed)
	return sub, record
}

func TestPGSubscriptionRefundConcurrentReplay(t *testing.T) {
	for _, path := range []string{"compensation_same_entry", "compensation_duplicate_entries", "billing_refund", "preconsume_refund"} {
		t.Run(path, func(t *testing.T) {
			db := setupPGIntegration(t, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingCompensation{})
			sub, record := pgSubscriptionRefundFixture(t, db)
			var entries []model.BillingCompensation
			if path == "compensation_same_entry" || path == "compensation_duplicate_entries" {
				count := 1
				if path == "compensation_duplicate_entries" {
					count = pgCompensationWorkers
				}
				for range count {
					entries = append(entries, model.BillingCompensation{
						UserId: sub.UserId, FundingSource: "subscription", SubscriptionId: sub.Id,
						RequestId: record.RequestId, Amount: -20, Leg: "funding", Kind: "refund", Status: "pending",
					})
				}
				require.NoError(t, db.Create(&entries).Error)
			}
			results := pgConcurrentCompensationCalls(func(i int) (bool, error) {
				switch path {
				case "compensation_same_entry":
					return model.ApplyBillingCompensation(entries[0].Id)
				case "compensation_duplicate_entries":
					return model.ApplyBillingCompensation(entries[i].Id)
				case "billing_refund":
					return false, model.RefundBillingSubscription(record.RequestId, sub.Id, sub.UserId)
				default:
					return false, model.RefundSubscriptionPreConsume(record.RequestId)
				}
			})
			pgRequireCompensationResults(t, results, len(entries))
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.NoError(t, db.First(&record, record.Id).Error)
			assert.EqualValues(t, 70, sub.AmountUsed)
			assert.Equal(t, "refunded", record.Status)
			assert.EqualValues(t, 20, record.PreConsumed)
			for _, entry := range entries {
				require.NoError(t, db.First(&entry, entry.Id).Error)
				assert.Equal(t, "completed", entry.Status)
			}
			// 并发状态已核对，再通过三个入口串行重放并检查幂等性。
			require.NoError(t, RunBillingCompensationOnce(context.Background()))
			require.NoError(t, model.RefundBillingSubscription(record.RequestId, sub.Id, sub.UserId))
			require.NoError(t, model.RefundSubscriptionPreConsume(record.RequestId))
			_, err := model.PreConsumeUserSubscription(record.RequestId, sub.UserId, "pg-model", 0, 20)
			require.EqualError(t, err, "subscription pre-consume already refunded")
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.EqualValues(t, 70, sub.AmountUsed)
			var count int64
			require.NoError(t, db.Model(&model.SubscriptionPreConsumeRecord{}).Where("request_id = ?", record.RequestId).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestPGApplyBillingCompensationRollbackAndConcurrentRetry(t *testing.T) {
	for _, leg := range []string{"funding", "token", "subscription"} {
		t.Run(leg, func(t *testing.T) {
			db := setupPGIntegration(t, &model.User{}, &model.Token{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}, &model.BillingCompensation{})
			user := model.User{Username: "pg-rollback-user", Quota: 200}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: "pg-rollback-token", RemainQuota: 200, UsedQuota: 70}
			require.NoError(t, db.Create(&token).Error)
			entry := model.BillingCompensation{UserId: user.Id, TokenId: token.Id, FundingSource: "wallet", Amount: -20, Leg: leg, Kind: "refund", Status: "pending", LastError: "original failure"}
			var sub model.UserSubscription
			var record model.SubscriptionPreConsumeRecord
			if leg == "subscription" {
				sub, record = pgSubscriptionRefundFixture(t, db)
				entry.UserId = sub.UserId
				entry.FundingSource = "subscription"
				entry.SubscriptionId = sub.Id
				entry.RequestId = record.RequestId
				entry.Leg = "funding"
			}
			require.NoError(t, db.Create(&entry).Error)
			injected := errors.New("injected compensation completion failure")
			const callback = "pgtest:compensation-completion-failure"
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
				values, ok := tx.Statement.Dest.(map[string]any)
				if ok && tx.Statement.Table == "billing_compensations" && values["status"] == "completed" {
					tx.AddError(injected)
				}
			}))
			t.Cleanup(func() { require.NoError(t, db.Callback().Update().Remove(callback)) })
			failed := pgConcurrentCompensationCalls(func(int) (bool, error) {
				return model.ApplyBillingCompensation(entry.Id)
			})
			for i, result := range failed {
				require.ErrorIs(t, result.err, injected, "worker %d", i)
				assert.False(t, result.applied)
			}
			require.NoError(t, db.Callback().Update().Remove(callback))
			require.NoError(t, db.First(&entry, entry.Id).Error)
			assert.Equal(t, "pending", entry.Status)
			assert.Equal(t, "original failure", entry.LastError)
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			assert.Equal(t, 200, user.Quota)
			assert.Equal(t, 200, token.RemainQuota)
			assert.Equal(t, 70, token.UsedQuota)
			if leg == "subscription" {
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.NoError(t, db.First(&record, record.Id).Error)
				assert.EqualValues(t, 90, sub.AmountUsed)
				assert.Equal(t, "consumed", record.Status)
			}
			results := pgConcurrentCompensationCalls(func(int) (bool, error) {
				return model.ApplyBillingCompensation(entry.Id)
			})
			pgRequireCompensationResults(t, results, 1)
			require.NoError(t, db.First(&entry, entry.Id).Error)
			assert.Equal(t, "completed", entry.Status)
			assert.Empty(t, entry.LastError)
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			switch leg {
			case "funding":
				assert.Equal(t, 220, user.Quota)
				assert.Equal(t, 200, token.RemainQuota)
				assert.Equal(t, 70, token.UsedQuota)
			case "token":
				assert.Equal(t, 200, user.Quota)
				assert.Equal(t, 220, token.RemainQuota)
				assert.Equal(t, 50, token.UsedQuota)
			case "subscription":
				assert.Equal(t, 200, user.Quota)
				assert.Equal(t, 200, token.RemainQuota)
				assert.Equal(t, 70, token.UsedQuota)
				require.NoError(t, db.First(&sub, sub.Id).Error)
				require.NoError(t, db.First(&record, record.Id).Error)
				assert.EqualValues(t, 70, sub.AmountUsed)
				assert.Equal(t, "refunded", record.Status)
			}
		})
	}
}
