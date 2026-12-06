package controller

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvariantB5_TokensDisplayEpayOverchargesTruncatedFraction reproduces Z3 counterexample B5:
// Under QuotaDisplayTypeTokens, getPayMoney computes exact fractional req.Amount / QuotaPerUnit * Price,
// whereas getTopUpQuota and RequestEpay (controller/topup.go:206, 360) truncate via .IntPart().
// Thus req.Amount = 999,999 charges payMoney for ~2.00 units ($2.00), while storing Amount = 1
// and crediting only 500,000 quota ($1.00).
func TestInvariantB5_TokensDisplayEpayOverchargesTruncatedFraction(t *testing.T) {
	oldDisplay := operation_setting.GetGeneralSetting().QuotaDisplayType
	oldPrice := operation_setting.Price
	oldQPU := common.QuotaPerUnit
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	operation_setting.Price = 1.0
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() {
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplay
		operation_setting.Price = oldPrice
		common.QuotaPerUnit = oldQPU
	})

	const reqAmount int64 = 999_999 // Z3 witness from domain_b_topup.py B5
	payMoney := getPayMoney(reqAmount, "default")
	creditedQuota, err := getTopUpQuota(reqAmount)
	require.NoError(t, err)

	// RequestEpay line 357-360 computes the exact same stored topUp.Amount:
	storedAmount := decimal.NewFromInt(reqAmount).Div(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()

	// Confirmed defect: user pays ~2.00 (worth ~999,999 quota) but receives only 500,000 quota (50% loss!)
	assert.InDelta(t, 1.999998, payMoney, 1e-6, "getPayMoney charges fractional amount")
	assert.Equal(t, int64(1), storedAmount, "RequestEpay truncates stored Amount via IntPart()")
	assert.Equal(t, 500_000, creditedQuota, "getTopUpQuota / epayCreditQuota credits only 500,000 quota")
	t.Logf("[B5 CONFIRMED] QuotaDisplayTypeTokens reqAmount=%d: payMoney=%.6f (gateway rounds to %.2f), storedAmount=%d, creditedQuota=%d (user loses %d quota!)",
		reqAmount, payMoney, payMoney, storedAmount, creditedQuota, int(reqAmount)-creditedQuota)
}
