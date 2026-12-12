package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BillingLedger records one idempotent quota delta. Positive amounts consume quota.
type BillingLedger struct {
	Id             int    `gorm:"primaryKey"`
	IdemKey        string `gorm:"uniqueIndex;size:191"`
	UserId         int    `gorm:"index"`
	TokenId        int    `gorm:"index"`
	FundingSource  string
	SubscriptionId int
	RequestId      string
	Amount         int
	Leg            string
	Kind           string
	CreatedAt      time.Time `gorm:"index"`

	// TokenKey is populated for callers that need post-commit cache invalidation.
	TokenKey string `gorm:"-" json:"-"`
}

// ApplyBillingLedger applies one quota delta and its idempotency record atomically.
func ApplyBillingLedger(entry *BillingLedger) error {
	if entry == nil || entry.IdemKey == "" {
		return errors.New("billing ledger entry is invalid")
	}
	var tokenKey string
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := applyBillingLedgerTx(tx, entry); err != nil {
			return err
		}
		tokenKey = entry.TokenKey
		return nil
	})
	// Even a failed commit acknowledgement may follow a committed quota write.
	// Invalidating after the transaction returns also covers that outcome.
	var cacheErr error
	if tokenKey != "" {
		cacheErr = invalidateTokenCacheForMutation(tokenKey)
	} else if entry.Leg != "token" && entry.FundingSource == "wallet" {
		cacheErr = invalidateUserCache(entry.UserId)
	}
	if err != nil {
		return err
	}
	return cacheErr
}

// applyBillingLedgerTx inserts the ledger row and changes the matching quota in tx.
func applyBillingLedgerTx(tx *gorm.DB, entry *BillingLedger) error {
	if tx == nil || entry == nil || entry.IdemKey == "" {
		return errors.New("billing ledger arguments are invalid")
	}
	row := *entry
	row.Id = 0
	row.TokenKey = ""
	result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "idem_key"}}, DoNothing: true}).Create(&row)
	if result.Error != nil {
		return result.Error
	}
	*entry = row
	// MySQL CLIENT_FOUND_ROWS reports one matched row for the driver's
	// duplicate-key no-op. Only a new insert receives an auto-generated ID.
	if result.RowsAffected == 0 || row.Id == 0 {
		var existing BillingLedger
		if err := tx.Where("idem_key = ?", entry.IdemKey).First(&existing).Error; err != nil {
			return err
		}
		*entry = existing
		if existing.Leg == "token" {
			var token Token
			if err := tx.Unscoped().Where("id = ?", existing.TokenId).Find(&token).Error; err != nil {
				return err
			}
			entry.TokenKey = token.Key
		}
		return nil
	}
	switch entry.Leg {
	case "token":
		var token Token
		if err := tx.Unscoped().First(&token, entry.TokenId).Error; err != nil {
			return err
		}
		entry.TokenKey = token.Key
		result = tx.Unscoped().Model(&Token{}).Where("id = ?", entry.TokenId).Updates(map[string]any{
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
				return increaseUserQuotaTx(tx, entry.UserId, -entry.Amount)
			}
			result = tx.Model(&User{}).Where("id = ?", entry.UserId).Update("quota", gorm.Expr("quota - ?", entry.Amount))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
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
				if record.Status == "refunded" {
					return nil
				}
				if err := postConsumeUserSubscriptionDelta(tx, record.UserSubscriptionId, -record.PreConsumed); err != nil {
					return err
				}
				return tx.Model(&record).Update("status", "refunded").Error
			}
			return postConsumeUserSubscriptionDelta(tx, entry.SubscriptionId, int64(entry.Amount))
		default:
			return fmt.Errorf("unknown funding source %q", entry.FundingSource)
		}
	default:
		return fmt.Errorf("unknown billing leg %q", entry.Leg)
	}
	return nil
}

// DeleteExpiredBillingLedgers removes old rows unless a live compensation references them.
func DeleteExpiredBillingLedgers(ctx context.Context, cutoff time.Time) error {
	return DB.WithContext(ctx).Where("created_at < ?", cutoff).
		Where("NOT EXISTS (SELECT 1 FROM billing_compensations WHERE billing_compensations.idem_key = billing_ledgers.idem_key AND billing_compensations.status IN ('pending', 'processing', 'manual'))").
		Delete(&BillingLedger{}).Error
}

func HasExpiredBillingLedgers(cutoff time.Time) bool {
	var count int64
	protected := DB.Model(&BillingCompensation{}).Select("1").
		Where("billing_compensations.idem_key = billing_ledgers.idem_key").
		Where("status IN ?", []string{"pending", "processing", "manual"})
	return DB.Model(&BillingLedger{}).Where("created_at < ?", cutoff).
		Where("NOT EXISTS (?)", protected).Count(&count).Error == nil && count > 0
}
