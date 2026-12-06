package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvariantB5_TokensDisplayCreditsExactQuota(t *testing.T) {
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

	assert.Equal(t, int(reqAmount), creditedQuota)
	assert.True(t, decimal.NewFromFloat(payMoney).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Equal(decimal.NewFromInt(reqAmount)))
}

func TestInvariantB5_TokensEpayCallbackCreditsOrderSnapshot(t *testing.T) {
	f := setupCryptoEpay(t, func(http.ResponseWriter) {})
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeTokens
	operation_setting.PayMethods = []map[string]string{{"type": "alipay"}}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Set("id", 7)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/user/pay", strings.NewReader(`{"amount":999999,"payment_method":"alipay"}`))
	c.Request.Header.Set("Content-Type", "application/json")
	RequestEpay(c)
	var result struct {
		Message string
		Data    struct{ Money string }
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
	require.Equal(t, "success", result.Message)
	require.Equal(t, "2.00", result.Data.Money)
	order := onlyTopUp(t, f.db)
	require.EqualValues(t, 999999, order.CreditQuota)
	require.Equal(t, "success", callEpayNotify(t, signedEpayCallback(order.TradeNo, "alipay", result.Data.Money)))
	require.Equal(t, 999999, buyerQuota(t, f.db))
}
