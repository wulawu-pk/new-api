package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvariantB3_ManualCompleteCreemOvercredits500000x reproduces Z3 counterexample B3:
// Creem top-up orders store Amount ALREADY in quota units (controller/topup_creem.go:119),
// and RechargeCreem credits topUp.Amount directly (model/topup.go:633).
// However, ManualCompleteTopUp (model/topup.go:560-566) only special-cases Stripe and
// routes Creem into topUp.epayCreditQuota(), multiplying Amount by QuotaPerUnit (500,000) AGAIN!
func TestInvariantB3_ManualCompleteCreemOvercredits500000x(t *testing.T) {
	truncateTables(t)
	oldQPU := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = oldQPU })

	userWebhook := &User{Id: 701, Username: "creem_webhook_b3", Status: common.UserStatusEnabled, Quota: 0, AffCode: "aff_b3_1"}
	require.NoError(t, DB.Create(userWebhook).Error)
	userManual := &User{Id: 702, Username: "creem_manual_b3", Status: common.UserStatusEnabled, Quota: 0, AffCode: "aff_b3_2"}
	require.NoError(t, DB.Create(userManual).Error)

	// Identical $1 Creem orders: Amount = 500,000 quota units (per controller/topup_creem.go:119)
	webhookOrder := &TopUp{
		UserId:          userWebhook.Id,
		Amount:          500_000,
		Money:           1.0,
		TradeNo:         "creem-webhook-b3",
		PaymentMethod:   PaymentMethodCreem,
		PaymentProvider: PaymentProviderCreem,
		Status:          common.TopUpStatusPending,
		CreateTime:      1000,
	}
	require.NoError(t, webhookOrder.Insert())

	manualOrder := &TopUp{
		UserId:          userManual.Id,
		Amount:          500_000,
		Money:           1.0,
		TradeNo:         "creem-manual-b3",
		PaymentMethod:   PaymentMethodCreem,
		PaymentProvider: PaymentProviderCreem,
		Status:          common.TopUpStatusPending,
		CreateTime:      1000,
	}
	require.NoError(t, manualOrder.Insert())

	require.NoError(t, RechargeCreem(webhookOrder.TradeNo, "u@example.com", "u", "127.0.0.1"))
	require.NoError(t, ManualCompleteTopUp(manualOrder.TradeNo, "127.0.0.1"))

	qWebhook := getUserQuotaForPaymentGuardTest(t, userWebhook.Id)
	qManual := getUserQuotaForPaymentGuardTest(t, userManual.Id)

	// Confirmed defect: webhook credits 500,000 ($1), ManualCompleteTopUp credits 250,000,000,000 ($500,000)!
	assert.Equal(t, 500_000, qWebhook, "RechargeCreem credits Amount directly")
	assert.Equal(t, 250_000_000_000, qManual, "expected ManualCompleteTopUp to over-credit 500,000x reproducing B3")
	t.Logf("[B3 CONFIRMED] Creem $1 order (Amount=500000): RechargeCreem credited %d, ManualCompleteTopUp credited %d (%dx over-credit!)",
		qWebhook, qManual, qManual/qWebhook)
}

// TestInvariantB4_ManualCompleteIdempotentEmitsPhantomLog reproduces Z3 counterexample B4:
// When ManualCompleteTopUp is invoked on an order already in TopUpStatusSuccess (e.g., race with
// RechargeEpay or duplicate admin click), the transaction returns nil early without setting userId
// or quotaToAdd, yet post-transaction lines 594-595 still call syncCreditUserQuotaCache(0, 0) and
// RecordTopupLog(0, ...), persisting a phantom admin top-up log row with user_id=0.
func TestInvariantB4_ManualCompleteIdempotentEmitsPhantomLog(t *testing.T) {
	truncateTables(t)
	user := insertUserForPaymentGuardTest(t, 703, 100)
	order := createEpayTestOrder(t, user.Id, "already-done-b4", PaymentProviderEpay, common.TopUpStatusSuccess)
	order.CreditQuota = 500_000
	require.NoError(t, order.Update())

	var beforeLogs int64
	require.NoError(t, LOG_DB.Model(&Log{}).Where("type = ?", LogTypeTopup).Count(&beforeLogs).Error)

	// Idempotent call on already-succeeded order
	require.NoError(t, ManualCompleteTopUp(order.TradeNo, "127.0.0.1"))

	// Balance is preserved (no double credit), BUT a phantom log for user_id=0 was inserted!
	assert.Equal(t, 100, getUserQuotaForPaymentGuardTest(t, user.Id), "wallet balance must not change")

	var phantomLogs []Log
	require.NoError(t, LOG_DB.Where("type = ? AND user_id = 0", LogTypeTopup).Find(&phantomLogs).Error)
	require.Greater(t, len(phantomLogs), int(beforeLogs), "expected phantom user_id=0 topup log reproducing B4")
	t.Logf("[B4 CONFIRMED] Idempotent ManualCompleteTopUp on Success order inserted phantom log: id=%d user_id=%d content=%q",
		phantomLogs[0].Id, phantomLogs[0].UserId, phantomLogs[0].Content)
}
