package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ApplyTaskRefund clears the durable claim in the same transaction as all credits.
// The caller records the refund log only if this invocation won the claim.
func ApplyTaskRefund(ctx context.Context, task *Task, subscriptionID int) (bool, error) {
	quota := task.Quota
	if err := common.ValidateWalletQuota(quota); err != nil {
		return false, err
	}
	var token Token
	var applied bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := tx.Model(&Task{}).Where("id = ? AND quota = ?", task.ID, quota).Updates(map[string]any{"quota": 0, "refund_pending": false})
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		if subscriptionID > 0 {
			if err := postConsumeUserSubscriptionDelta(tx, subscriptionID, -int64(quota)); err != nil {
				return err
			}
		} else if err := increaseUserQuotaTx(tx, task.UserId, quota); err != nil {
			return err
		}
		if id := task.PrivateData.TokenId; id > 0 {
			err := tx.First(&token, id).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				if err := increaseTokenQuotaTx(tx, id, quota); err != nil {
					return err
				}
			}
		}
		if err := tx.Model(&User{}).Where("id = ?", task.UserId).Update("used_quota", gorm.Expr("used_quota - ?", quota)).Error; err != nil {
			return err
		}
		applied = true
		return tx.Model(&Channel{}).Where("id = ?", task.ChannelId).Update("used_quota", gorm.Expr("used_quota - ?", quota)).Error
	})
	if err != nil || !applied {
		return false, err
	}
	if common.RedisEnabled {
		if subscriptionID == 0 {
			if err := cacheIncrUserQuota(task.UserId, int64(quota)); err != nil {
				common.SysError(common.LogText("task refund user cache update failed: %v", err))
			}
		}
		if token.Id != 0 {
			if _, err := cacheApplyTokenQuotaDelta(token.Id, token.Key, int64(quota)); err != nil {
				common.SysError(common.LogText("task refund token cache update failed: %v", err))
			}
		}
	}
	return true, nil
}
