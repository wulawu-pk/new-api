package model

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// BillingCompensation records one failed quota adjustment. Amount is the
// consumption delta: positive consumes quota, negative returns quota.
type BillingCompensation struct {
	Id             int `gorm:"primaryKey"`
	UserId         int `gorm:"index"`
	TokenId        int
	FundingSource  string
	SubscriptionId int
	RequestId      string
	Amount         int
	Leg            string
	Kind           string
	Status         string `gorm:"index"`
	Attempts       int
	LastError      string `gorm:"type:text"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// RefundBillingSubscription atomically updates the pre-consume marker and quota.
func RefundBillingSubscription(requestID string, subscriptionID, userID int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var record SubscriptionPreConsumeRecord
		if err := lockForUpdate(tx).Where("request_id = ?", requestID).First(&record).Error; err != nil {
			return err
		}
		if record.UserSubscriptionId != subscriptionID || record.UserId != userID {
			return fmt.Errorf("subscription refund record mismatch")
		}
		if record.Status == "refunded" {
			return nil
		}
		if err := postConsumeUserSubscriptionDelta(tx, record.UserSubscriptionId, -record.PreConsumed); err != nil {
			return err
		}
		return tx.Model(&record).Update("status", "refunded").Error
	})
}

// ApplyBillingCompensation claims and applies a single leg in one transaction.
// A rollback releases the claim, while a committed claim cannot be applied twice.
func ApplyBillingCompensation(id int) (bool, error) {
	var entry BillingCompensation
	var tokenKey string
	applied := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		claim := tx.Model(&BillingCompensation{}).Where("id = ? AND status = ?", id, "pending").Update("status", "processing")
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			return nil
		}
		if err := tx.First(&entry, id).Error; err != nil {
			return err
		}
		switch entry.Leg {
		case "token":
			var token Token
			if err := tx.Unscoped().First(&token, entry.TokenId).Error; err != nil {
				return err
			}
			tokenKey = token.Key
			result := tx.Unscoped().Model(&Token{}).Where("id = ?", entry.TokenId).Updates(map[string]any{
				"remain_quota":  gorm.Expr("remain_quota - ?", entry.Amount),
				"used_quota":    gorm.Expr("used_quota + ?", entry.Amount),
				"accessed_time": common.GetTimestamp(),
			})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		case "funding", "subscription_extra":
			switch entry.FundingSource {
			case "wallet":
				if entry.Amount < 0 {
					if err := increaseUserQuotaTx(tx, entry.UserId, -entry.Amount); err != nil {
						return err
					}
				} else {
					result := tx.Model(&User{}).Where("id = ?", entry.UserId).Update("quota", gorm.Expr("quota - ?", entry.Amount))
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected != 1 {
						return gorm.ErrRecordNotFound
					}
				}
			case "subscription":
				if entry.Kind == "refund" && entry.Leg == "funding" {
					var record SubscriptionPreConsumeRecord
					if err := lockForUpdate(tx).Where("request_id = ?", entry.RequestId).First(&record).Error; err != nil {
						return err
					}
					if record.UserSubscriptionId != entry.SubscriptionId || record.UserId != entry.UserId {
						return fmt.Errorf("subscription refund record mismatch")
					}
					if record.Status != "refunded" {
						if err := postConsumeUserSubscriptionDelta(tx, record.UserSubscriptionId, -record.PreConsumed); err != nil {
							return err
						}
						if err := tx.Model(&record).Update("status", "refunded").Error; err != nil {
							return err
						}
					}
				} else if err := postConsumeUserSubscriptionDelta(tx, entry.SubscriptionId, int64(entry.Amount)); err != nil {
					return err
				}
			default:
				return fmt.Errorf("unknown funding source %q", entry.FundingSource)
			}
		default:
			return fmt.Errorf("unknown billing leg %q", entry.Leg)
		}
		if err := tx.Model(&entry).Updates(map[string]any{"status": "completed", "last_error": ""}).Error; err != nil {
			return err
		}
		applied = true
		return nil
	})
	if err != nil {
		return false, err
	}
	if applied {
		var cacheErr error
		if entry.Leg == "token" {
			cacheErr = invalidateTokenCacheForMutation(tokenKey)
		} else if entry.FundingSource == "wallet" {
			cacheErr = invalidateUserCache(entry.UserId)
		}
		if cacheErr != nil {
			common.SysError(common.LogText("billing compensation cache invalidation failed (id=%d, userId=%d, tokenId=%d): %s", id, entry.UserId, entry.TokenId, cacheErr.Error()))
		}
	}
	return applied, nil
}
