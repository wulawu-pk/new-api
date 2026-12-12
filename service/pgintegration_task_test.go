//go:build pgintegration

package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const pgTaskWorkers = 32

// pgTaskFixture 表示已预扣 100 额度的任务。
// 钱包场景也建立无关订阅，用于验证结算不会误改订阅额度。
type pgTaskFixture struct {
	db           *gorm.DB
	task         model.Task
	subscription model.UserSubscription
}

func newPGTaskFixture(t *testing.T, source string) pgTaskFixture {
	t.Helper()
	db := setupPGIntegration(t, &model.User{}, &model.Token{}, &model.Channel{},
		&model.UserSubscription{}, &model.Task{}, &model.Log{})
	previousLogConsume := common.LogConsumeEnabled
	previousDataExport := common.DataExportEnabled
	common.LogConsumeEnabled = true
	common.DataExportEnabled = false
	t.Cleanup(func() {
		common.LogConsumeEnabled = previousLogConsume
		common.DataExportEnabled = previousDataExport
	})

	user := model.User{
		Username: "pg-task-user", Quota: 900, UsedQuota: 100, RequestCount: 1,
		Status: common.UserStatusEnabled, Group: "default",
	}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{
		UserId: user.Id, Key: "synthetic-pg-task-token", Name: "pg-task-token",
		Status: common.TokenStatusEnabled, RemainQuota: 900, UsedQuota: 100,
	}
	require.NoError(t, db.Create(&token).Error)
	channel := model.Channel{
		Name: "pg-task-channel", Key: "synthetic-pg-task-channel",
		Status: common.ChannelStatusEnabled, UsedQuota: 100,
	}
	require.NoError(t, db.Create(&channel).Error)
	subscription := model.UserSubscription{
		UserId: user.Id, AmountTotal: 1000, AmountUsed: 100, Status: "active",
		StartTime: time.Now().Unix(), EndTime: time.Now().Add(24 * time.Hour).Unix(),
	}
	require.NoError(t, db.Create(&subscription).Error)
	subscriptionID := 0
	if source == BillingSourceSubscription {
		subscriptionID = subscription.Id
	}
	task := model.Task{
		TaskID: "pg-task", UserId: user.Id, ChannelId: channel.Id,
		Quota: 100, Status: model.TaskStatusSuccess, Group: "default",
		Properties: model.Properties{OriginModelName: "pg-task-model"},
		PrivateData: model.TaskPrivateData{
			BillingSource: source, SubscriptionId: subscriptionID, TokenId: token.Id,
			BillingContext: &model.TaskBillingContext{
				OriginModelName: "pg-task-model", ModelPrice: 0.02, GroupRatio: 1,
			},
		},
	}
	task.SetData(map[string]any{})
	require.NoError(t, db.Create(&task).Error)
	return pgTaskFixture{db: db, task: task, subscription: subscription}
}

type pgTaskResult struct {
	applied bool
	err     error
}

// 每个请求使用独立 Task 快照，计费上下文只读。
// 收齐全部结果后再断言，确保 schema 清理前所有请求均已退出。
func racePGTask(task model.Task, operation func(*model.Task) (bool, error)) []pgTaskResult {
	results := make([]pgTaskResult, pgTaskWorkers)
	start := make(chan struct{})
	var ready, workers sync.WaitGroup
	ready.Add(pgTaskWorkers)
	for i := range pgTaskWorkers {
		workers.Go(func() {
			copy := task
			ready.Done()
			<-start
			results[i].applied, results[i].err = operation(&copy)
		})
	}
	ready.Wait()
	close(start)
	workers.Wait()
	return results
}

func requirePGTaskWinner(t *testing.T, results []pgTaskResult) {
	t.Helper()
	winners := 0
	for i, result := range results {
		require.NoError(t, result.err, "worker %d", i)
		if result.applied {
			winners++
		}
	}
	assert.Equal(t, 1, winners)
}

// assertAccounting 核对资金、令牌、用户与渠道统计以及持久化任务标记。
func (f pgTaskFixture) assertAccounting(t *testing.T, quota, target int, pending, refundPending bool) {
	t.Helper()
	var user model.User
	var token model.Token
	var channel model.Channel
	var subscription model.UserSubscription
	var task model.Task
	require.NoError(t, f.db.First(&user, f.task.UserId).Error)
	require.NoError(t, f.db.First(&token, f.task.PrivateData.TokenId).Error)
	require.NoError(t, f.db.First(&channel, f.task.ChannelId).Error)
	require.NoError(t, f.db.First(&subscription, f.subscription.Id).Error)
	require.NoError(t, f.db.First(&task, f.task.ID).Error)
	wallet := 1000 - quota
	subscriptionUsed := int64(100)
	if f.task.PrivateData.BillingSource == BillingSourceSubscription {
		wallet = 900
		subscriptionUsed = int64(quota)
	}
	assert.Equal(t, wallet, user.Quota, "wallet balance")
	assert.Equal(t, quota, user.UsedQuota, "user usage")
	assert.Equal(t, 1, user.RequestCount, "request count")
	assert.Equal(t, 1000-quota, token.RemainQuota, "token balance")
	assert.Equal(t, quota, token.UsedQuota, "token usage")
	assert.EqualValues(t, quota, channel.UsedQuota, "channel usage")
	assert.Equal(t, subscriptionUsed, subscription.AmountUsed, "subscription usage")
	assert.EqualValues(t, 1000, subscription.AmountTotal, "subscription limit")
	assert.Equal(t, quota, task.Quota, "task quota")
	assert.Equal(t, target, task.SettleTargetQuota, "durable settlement target")
	assert.Equal(t, pending, task.SettlePending, "durable settlement marker")
	assert.Equal(t, refundPending, task.RefundPending, "durable refund marker")
}

func TestPGTaskPrepareAndApplySettlementConcurrent(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		for _, target := range []int{50, 150} {
			t.Run(fmt.Sprintf("%s/target_%d", source, target), func(t *testing.T) {
				fixture := newPGTaskFixture(t, source)
				ctx := context.Background()
				results := racePGTask(fixture.task, func(task *model.Task) (bool, error) {
					return model.PrepareTaskSettlement(ctx, task, target)
				})
				requirePGTaskWinner(t, results)
				fixture.assertAccounting(t, 100, target, true, false)
				var pending model.Task
				require.NoError(t, fixture.db.First(&pending, fixture.task.ID).Error)
				results = racePGTask(pending, func(task *model.Task) (bool, error) {
					return model.ApplyTaskSettlement(ctx, task, task.PrivateData.SubscriptionId)
				})
				requirePGTaskWinner(t, results)
				fixture.assertAccounting(t, target, target, false, false)
			})
		}
	}
}

func TestPGTaskRecalculateQuotaConcurrent(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		for _, target := range []int{50, 150} {
			t.Run(fmt.Sprintf("%s/target_%d", source, target), func(t *testing.T) {
				fixture := newPGTaskFixture(t, source)
				results := racePGTask(fixture.task, func(task *model.Task) (bool, error) {
					RecalculateTaskQuota(context.Background(), task, target, common.NewMessage("PG task settlement"))
					return task.Quota == target && !task.SettlePending, nil
				})
				requirePGTaskWinner(t, results)
				fixture.assertAccounting(t, target, target, false, false)
				var logs []model.Log
				require.NoError(t, fixture.db.Where("user_id = ?", fixture.task.UserId).Find(&logs).Error)
				require.Len(t, logs, 1)
				wantType, wantQuota := model.LogTypeConsume, target-100
				if target < 100 {
					wantType, wantQuota = model.LogTypeRefund, 100-target
				}
				assert.Equal(t, wantType, logs[0].Type)
				assert.Equal(t, wantQuota, logs[0].Quota)
				assert.Equal(t, fixture.task.PrivateData.TokenId, logs[0].TokenId)
				assert.Equal(t, fixture.task.ChannelId, logs[0].ChannelId)
			})
		}
	}
}

func TestPGTaskSettlementTokenFailureRollsBackAndRetries(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		for _, target := range []int{50, 150} {
			t.Run(fmt.Sprintf("%s/target_%d", source, target), func(t *testing.T) {
				fixture := newPGTaskFixture(t, source)
				ctx := context.Background()
				pending := fixture.task
				prepared, err := model.PrepareTaskSettlement(ctx, &pending, target)
				require.NoError(t, err)
				require.True(t, prepared)

				injected := errors.New("injected PG task token update failure")
				var observedFundingChanges atomic.Int32
				const callbackName = "pgtest:task-token-failure"
				require.NoError(t, fixture.db.Callback().Update().Before("gorm:update").Register(callbackName, func(tx *gorm.DB) {
					if tx.Statement.Table != "tokens" {
						return
					}
					// NewDB 清除当前令牌语句，同时沿用事务连接。
					// 确认事务内资金已变动，再注入下一账务腿故障。
					query := tx.Session(&gorm.Session{NewDB: true})
					var claimed model.Task
					if err := query.First(&claimed, pending.ID).Error; err != nil {
						tx.AddError(err)
						return
					}
					if claimed.Quota != target || claimed.SettlePending {
						tx.AddError(errors.New("task claim was not visible before token update"))
						return
					}
					if source == BillingSourceSubscription {
						var subscription model.UserSubscription
						if err := query.First(&subscription, fixture.subscription.Id).Error; err != nil {
							tx.AddError(err)
							return
						}
						if subscription.AmountUsed != int64(target) {
							tx.AddError(errors.New("subscription funding was not updated before token update"))
							return
						}
					} else {
						var user model.User
						if err := query.First(&user, fixture.task.UserId).Error; err != nil {
							tx.AddError(err)
							return
						}
						if user.Quota != 1000-target {
							tx.AddError(errors.New("wallet funding was not updated before token update"))
							return
						}
					}
					observedFundingChanges.Add(1)
					tx.AddError(injected)
				}))
				t.Cleanup(func() {
					if fixture.db.Callback().Update().Get(callbackName) != nil {
						assert.NoError(t, fixture.db.Callback().Update().Remove(callbackName))
					}
				})
				apply := func(task *model.Task) (bool, error) {
					return model.ApplyTaskSettlement(ctx, task, task.PrivateData.SubscriptionId)
				}
				results := racePGTask(pending, apply)
				for i, result := range results {
					assert.False(t, result.applied, "worker %d", i)
					assert.ErrorIs(t, result.err, injected, "worker %d", i)
				}
				assert.EqualValues(t, pgTaskWorkers, observedFundingChanges.Load())
				fixture.assertAccounting(t, 100, target, true, false)
				var logCount int64
				require.NoError(t, fixture.db.Model(&model.Log{}).Count(&logCount).Error)
				assert.Zero(t, logCount)

				require.NoError(t, fixture.db.Callback().Update().Remove(callbackName))
				var retry model.Task
				require.NoError(t, fixture.db.First(&retry, pending.ID).Error)
				require.True(t, retry.SettlePending)
				require.Equal(t, target, retry.SettleTargetQuota)
				requirePGTaskWinner(t, racePGTask(retry, apply))
				fixture.assertAccounting(t, target, target, false, false)
			})
		}
	}
}

func TestPGTaskFullRefundConcurrent(t *testing.T) {
	for _, source := range []string{BillingSourceWallet, BillingSourceSubscription} {
		t.Run(source, func(t *testing.T) {
			fixture := newPGTaskFixture(t, source)
			require.NoError(t, fixture.db.Model(&model.Task{}).Where("id = ?", fixture.task.ID).
				Updates(map[string]any{"status": model.TaskStatusFailure, "refund_pending": true}).Error)
			var pending model.Task
			require.NoError(t, fixture.db.First(&pending, fixture.task.ID).Error)
			results := racePGTask(pending, func(task *model.Task) (bool, error) {
				return model.ApplyTaskRefund(context.Background(), task, task.PrivateData.SubscriptionId)
			})
			requirePGTaskWinner(t, results)
			fixture.assertAccounting(t, 0, 0, false, false)
		})
	}
}
