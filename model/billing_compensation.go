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
	IdemKey        string `gorm:"index;size:191"`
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
		// Legacy rows have no original operation key. Keep each historical
		// compensation independent and give its retries a stable ledger key.
		if entry.IdemKey == "" {
			entry.IdemKey = fmt.Sprintf("legacy_compensation:%d", entry.Id)
			if err := tx.Model(&entry).Update("idem_key", entry.IdemKey).Error; err != nil {
				return err
			}
		}
		ledger := BillingLedger{IdemKey: entry.IdemKey, UserId: entry.UserId, TokenId: entry.TokenId,
			FundingSource: entry.FundingSource, SubscriptionId: entry.SubscriptionId,
			RequestId: entry.RequestId, Amount: entry.Amount, Leg: entry.Leg, Kind: entry.Kind}
		if err := applyBillingLedgerTx(tx, &ledger); err != nil {
			return err
		}
		tokenKey = ledger.TokenKey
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
