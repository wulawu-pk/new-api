package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestExpireStaleEpayTopUps(t *testing.T) {
	truncateTables(t)
	const cutoff = 1000
	user := insertUserForPaymentGuardTest(t, 603, 7)
	var expected []TopUp
	for _, tc := range []struct {
		name, provider, status string
		created                int64
		wantExpired            bool
	}{
		{"old", PaymentProviderEpay, common.TopUpStatusPending, 1, true},
		{"just-before", PaymentProviderEpay, common.TopUpStatusPending, cutoff - 1, true},
		{"at-cutoff", PaymentProviderEpay, common.TopUpStatusPending, cutoff, false},
		{"recent", PaymentProviderEpay, common.TopUpStatusPending, cutoff + 1, false},
		{"paid", PaymentProviderEpay, common.TopUpStatusSuccess, 1, false},
		{"stripe", PaymentProviderStripe, common.TopUpStatusPending, 1, false},
		{"unknown-time", PaymentProviderEpay, common.TopUpStatusPending, 0, false},
	} {
		order := TopUp{UserId: user.Id, TradeNo: tc.name, PaymentProvider: tc.provider, Status: tc.status,
			CreateTime: tc.created, CompleteTime: 42, Money: 10, Amount: 2, CreditQuota: 123, PaymentMethod: "usdt.trc20"}
		require.NoError(t, order.Insert())
		if tc.wantExpired {
			order.Status = common.TopUpStatusExpired
		}
		expected = append(expected, order)
	}

	n, err := ExpireStaleEpayTopUps(cutoff)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	for _, order := range expected {
		require.Equal(t, &order, GetTopUpByTradeNo(order.TradeNo), order.TradeNo)
	}
	require.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))
	n, err = ExpireStaleEpayTopUps(cutoff)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestRechargeEpayLatePayment(t *testing.T) {
	truncateTables(t)
	user := insertUserForPaymentGuardTest(t, 601, 7)
	order := createEpayTestOrder(t, user.Id, "late-epay", PaymentProviderEpay, common.TopUpStatusExpired)
	order.CreditQuota = 123
	require.NoError(t, order.Update())

	_, err := RechargeEpay(order.TradeNo, order.PaymentMethod, "9.99", "127.0.0.1")
	var mismatch *PaymentAmountMismatchError
	require.ErrorAs(t, err, &mismatch)
	require.Equal(t, &order, GetTopUpByTradeNo(order.TradeNo))
	require.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))

	done, err := RechargeEpay(order.TradeNo, order.PaymentMethod, "10.00", "127.0.0.1")
	require.NoError(t, err)
	require.False(t, done)
	require.Equal(t, common.TopUpStatusSuccess, getTopUpStatusForPaymentGuardTest(t, order.TradeNo))
	require.Equal(t, 130, getUserQuotaForPaymentGuardTest(t, user.Id))

	done, err = RechargeEpay(order.TradeNo, order.PaymentMethod, "10.00", "127.0.0.1")
	require.NoError(t, err)
	require.True(t, done)
	require.Equal(t, 130, getUserQuotaForPaymentGuardTest(t, user.Id))
}

func TestManualCompleteExpiredTopUp(t *testing.T) {
	truncateTables(t)
	user := insertUserForPaymentGuardTest(t, 602, 7)
	stripe := createEpayTestOrder(t, user.Id, "expired-stripe", PaymentProviderStripe, common.TopUpStatusExpired)
	require.Error(t, ManualCompleteTopUp(stripe.TradeNo, "127.0.0.1"))
	require.Equal(t, &stripe, GetTopUpByTradeNo(stripe.TradeNo))
	require.Equal(t, 7, getUserQuotaForPaymentGuardTest(t, user.Id))

	epay := createEpayTestOrder(t, user.Id, "expired-epay", PaymentProviderEpay, common.TopUpStatusExpired)
	epay.CreditQuota = 123
	require.NoError(t, epay.Update())
	require.NoError(t, ManualCompleteTopUp(epay.TradeNo, "127.0.0.1"))
	require.Equal(t, common.TopUpStatusSuccess, getTopUpStatusForPaymentGuardTest(t, epay.TradeNo))
	require.Equal(t, 130, getUserQuotaForPaymentGuardTest(t, user.Id))
}
