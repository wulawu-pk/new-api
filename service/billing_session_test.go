package service

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type settleTestFunding struct {
	settles int
}

func (f *settleTestFunding) Source() string       { return BillingSourceWallet }
func (f *settleTestFunding) PreConsume(int) error { return nil }
func (f *settleTestFunding) Settle(int) error     { f.settles++; return nil }
func (f *settleTestFunding) Refund() error        { return nil }

func TestSettleRetriesFailedTokenLegWithoutRepeatingFunding(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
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
