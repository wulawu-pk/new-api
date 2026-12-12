package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const billingCompensationMaxAttempts = 10

type billingCompensationHandler struct{}

func (billingCompensationHandler) Type() string { return "billing_compensation" }

// Enabled 只在有待补偿记录时排期，空闲时不每分钟新建系统任务行。
func (billingCompensationHandler) Enabled() bool {
	var id int
	err := model.DB.Model(&model.BillingCompensation{}).Where("status = ?", "pending").Limit(1).Pluck("id", &id).Error
	return err == nil && id != 0
}
func (billingCompensationHandler) Interval() time.Duration { return time.Minute }
func (billingCompensationHandler) NewPayload() any         { return nil }
func (billingCompensationHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	if err := RunBillingCompensationOnce(ctx); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}
func init() { RegisterSystemTaskHandler(billingCompensationHandler{}) }

func RunBillingCompensationOnce(ctx context.Context) error {
	var entries []model.BillingCompensation
	if err := model.DB.WithContext(ctx).Where("status = ?", "pending").Order("id").Limit(200).Find(&entries).Error; err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := model.ApplyBillingCompensation(entry.Id); err != nil {
			result := model.DB.Model(&model.BillingCompensation{}).Where("id = ? AND status = ?", entry.Id, "pending").Updates(map[string]any{
				"attempts": gorm.Expr("attempts + 1"), "last_error": err.Error(),
			})
			if result.Error != nil {
				return result.Error
			}
			result = model.DB.Model(&model.BillingCompensation{}).Where("id = ? AND status = ? AND attempts >= ?", entry.Id, "pending", billingCompensationMaxAttempts).Update("status", "manual")
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected > 0 {
				common.SysError(common.LogText("billing compensation requires manual handling (id=%d, userId=%d, tokenId=%d, amount=%d, leg=%s): %s", entry.Id, entry.UserId, entry.TokenId, entry.Amount, entry.Leg, err.Error()))
			}
		}
	}
	return nil
}

func (s *BillingSession) recordCompensations(kind string, amount int, cause error, legs ...string) bool {
	entries := make([]model.BillingCompensation, 0, len(legs))
	for _, leg := range legs {
		entries = append(entries, model.BillingCompensation{UserId: s.relayInfo.UserId, TokenId: s.relayInfo.TokenId, FundingSource: s.funding.Source(), SubscriptionId: s.relayInfo.SubscriptionId, RequestId: s.relayInfo.RequestId, Amount: amount, Leg: leg, Kind: kind, Status: "pending", LastError: cause.Error()})
	}
	if err := model.DB.Create(&entries).Error; err != nil {
		for _, leg := range legs {
			common.SysError(common.LogText("failed to persist billing compensation (userId=%d, tokenId=%d, amount=%d, leg=%s): %s", s.relayInfo.UserId, s.relayInfo.TokenId, amount, leg, err.Error()))
		}
		return false
	}
	if kind == "settle" {
		for _, entry := range entries {
			s.compensationIDs = append(s.compensationIDs, entry.Id)
		}
		s.compensationDelta = amount
	}
	return true
}
