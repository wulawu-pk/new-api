package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net/http/httptest"
)

type settleTestFunding struct {
	settles int
}

type refundRetryTestFunding struct {
	refunds int
}

func (f *refundRetryTestFunding) Source() string       { return BillingSourceWallet }
func (f *refundRetryTestFunding) PreConsume(int) error { return nil }
func (f *refundRetryTestFunding) Settle(int) error     { return nil }
func (f *refundRetryTestFunding) Refund() error {
	f.refunds++
	if f.refunds == 1 {
		return errors.New("injected funding refund failure")
	}
	return nil
}

func (f *settleTestFunding) Source() string       { return BillingSourceWallet }
func (f *settleTestFunding) PreConsume(int) error { return nil }
func (f *settleTestFunding) Settle(int) error     { f.settles++; return nil }
func (f *settleTestFunding) Refund() error        { return nil }

func TestRefundRetriesOnlyFailedFundingLeg(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.BillingLedger{}))
	token := model.Token{UserId: 777778, Key: "refund-retry-test-key", RemainQuota: 90, UsedQuota: 10}
	require.NoError(t, model.DB.Create(&token).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(&token).Error) })

	funding := &refundRetryTestFunding{}
	session := &BillingSession{
		relayInfo:        &relaycommon.RelayInfo{UserId: token.UserId, TokenId: token.Id, TokenKey: token.Key},
		funding:          funding,
		preConsumedQuota: 10,
		tokenConsumed:    10,
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	session.Refund(ctx)
	require.Eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return !session.refundInProgress
	}, 2*time.Second, time.Millisecond)
	require.True(t, session.NeedsRefund())

	session.Refund(ctx)
	require.Eventually(t, func() bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return !session.refundInProgress
	}, 2*time.Second, time.Millisecond)
	require.False(t, session.NeedsRefund())
	require.Equal(t, 2, funding.refunds)

	var saved model.Token
	require.NoError(t, model.DB.First(&saved, token.Id).Error)
	require.Equal(t, 100, saved.RemainQuota)
	require.Equal(t, 0, saved.UsedQuota)
}

func TestSettleRetriesFailedTokenLegWithoutRepeatingFunding(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.BillingLedger{}))
	token := model.Token{UserId: 777777, Key: "settle-retry-test-key", RemainQuota: 100, UsedQuota: 0}
	require.NoError(t, model.DB.Create(&token).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Unscoped().Delete(&token).Error) })

	wasBatchEnabled := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = false
	t.Cleanup(func() { common.BatchUpdateEnabled = wasBatchEnabled })

	failed := false
	callbackName := "test:settle-token-update-failure"
	require.NoError(t, model.DB.Callback().Update().Before("gorm:update").Register(callbackName, func(db *gorm.DB) {
		if !failed && db.Statement.Table == "tokens" {
			failed = true
			db.AddError(errors.New("injected token update failure"))
		}
	}))
	t.Cleanup(func() { _ = model.DB.Callback().Update().Remove(callbackName) })

	funding := &settleTestFunding{}
	session := &BillingSession{
		relayInfo:        &relaycommon.RelayInfo{UserId: token.UserId, TokenId: token.Id, TokenKey: token.Key},
		funding:          funding,
		preConsumedQuota: 10,
	}
	require.Error(t, session.Settle(20))
	require.NoError(t, session.Settle(20))
	require.Equal(t, 1, funding.settles)

	var saved model.Token
	require.NoError(t, model.DB.First(&saved, token.Id).Error)
	require.Equal(t, 90, saved.RemainQuota)
	require.Equal(t, 10, saved.UsedQuota)
}
