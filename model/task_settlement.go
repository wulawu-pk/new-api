package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// PrepareTaskSettlement durably records a target without replacing an existing intent.
// The quota guard prevents stale callers from scheduling an already applied delta.
func PrepareTaskSettlement(ctx context.Context, task *Task, target int) (bool, error) {
	if err := common.ValidateWalletQuota(target); err != nil {
		return false, err
	}
	result := DB.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND quota = ? AND settle_pending = ? AND refund_pending = ?", task.ID, task.Quota, false, false).
		Updates(map[string]any{"settle_pending": true, "settle_target_quota": target})
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected > 0 {
		task.SettlePending = true
		task.SettleTargetQuota = target
		return true, nil
	}
	return false, nil
}

// ApplyTaskSettlement claims the pending intent and moves every accounting leg
// in one transaction. Only the winner may emit the corresponding billing log.
func ApplyTaskSettlement(ctx context.Context, task *Task, subscriptionID int) (bool, error) {
	target := task.SettleTargetQuota
	if err := common.ValidateWalletQuota(target); err != nil {
		return false, err
	}
	if err := common.ValidateWalletQuota(task.Quota); err != nil {
		return false, err
	}
	delta := target - task.Quota
	var token Token
	if common.RedisEnabled && delta != 0 {
		if id := task.PrivateData.TokenId; id > 0 {
			err := DB.WithContext(ctx).First(&token, id).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return false, err
			}
		}
		invalidateTaskBalanceCaches(task.UserId, subscriptionID, token.Key, "settlement")
	}
	applied := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := tx.Model(&Task{}).
			Where("id = ? AND quota = ? AND settle_pending = ? AND settle_target_quota = ?", task.ID, task.Quota, true, target).
			Updates(map[string]any{"quota": target, "settle_pending": false})
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		if delta != 0 {
			if subscriptionID > 0 {
				if err := postConsumeUserSubscriptionDelta(tx, subscriptionID, int64(delta)); err != nil {
					return err
				}
			} else {
				// Settlement may debit beyond the remaining balance, as existing final billing does.
				result := tx.Model(&User{}).Where("id = ?", task.UserId).Update("quota", gorm.Expr("quota - ?", delta))
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected == 0 {
					return fmt.Errorf("task settlement user %d is missing", task.UserId)
				}
			}
			if id := task.PrivateData.TokenId; id > 0 {
				err := tx.First(&token, id).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				// Deleted tokens have no remaining account to adjust, matching task refunds.
				if err == nil {
					if err := increaseTokenQuotaTx(tx, id, -delta); err != nil {
						return err
					}
				}
			}
			if err := tx.Model(&User{}).Where("id = ?", task.UserId).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
				return err
			}
			if err := tx.Model(&Channel{}).Where("id = ?", task.ChannelId).Update("used_quota", gorm.Expr("used_quota + ?", delta)).Error; err != nil {
				return err
			}
		}
		applied = true
		return nil
	})
	if err != nil || !applied {
		return false, err
	}
	if delta != 0 {
		invalidateTaskBalanceCaches(task.UserId, subscriptionID, token.Key, "settlement")
	}
	return true, nil
}

// invalidateTaskBalanceCaches drops balance snapshots before and after direct
// transactional updates. Subscription billing only changes the token balance.
func invalidateTaskBalanceCaches(userID, subscriptionID int, tokenKey, operation string) {
	if !common.RedisEnabled {
		return
	}
	if subscriptionID == 0 {
		if err := invalidateUserCache(userID); err != nil {
			common.SysError(common.LogText("task %s user cache invalidation failed: %v", operation, err))
		}
	}
	if tokenKey != "" {
		if err := common.RedisDelKey(getTokenCacheKey(tokenKey)); err != nil {
			common.SysError(common.LogText("task %s token cache invalidation failed: %v", operation, err))
		}
	}
}
