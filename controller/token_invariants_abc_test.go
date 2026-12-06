package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvariantC4_PatchTokenQuotaCAS_ABA reproduces Z3 counterexample C4:
// PatchToken / UpdateTokenColumns CAS checks only (remain_quota, unlimited_quota) with no
// used_quota or monotonic version column (model/token.go:423-425).
// If between the editor's read (remain=100, used=0) and PATCH commit, a relay request spends 1
// (remain=99, used=1) and a concurrent replenishment adds +1 (remain=100, used=1), the stale
// PATCH (`expected_remain_quota=100, remain_quota=0`) STILL succeeds (HTTP 200) instead of
// returning token_conflict, silently clobbering the intervening quota history!
func TestInvariantC4_PatchTokenQuotaCAS_ABA(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupTokenControllerTestDB(t)
	token := seedToken(t, db, 1, "aba-token", "abatokenkey12345")
	require.NoError(t, db.Model(token).Updates(map[string]any{
		"remain_quota":    100,
		"used_quota":      0,
		"unlimited_quota": false,
	}).Error)

	// Step 1: Editor opens form seeing remain_quota=100, unlimited_quota=false.
	expectedRemain := 100
	expectedUnlimited := false
	newRemain := 0

	// Step 2: Concurrent spend of 1 (remain 100->99, used 0->1), followed by concurrent +1 replenishment (remain 99->100, used=1).
	require.NoError(t, db.Model(token).Updates(map[string]any{
		"remain_quota": 99,
		"used_quota":   1,
	}).Error)
	require.NoError(t, db.Model(token).Update("remain_quota", 100).Error)

	// Step 3: Stale PATCH executes against ABA state (remain=100, used=1).
	body, err := json.Marshal(map[string]any{
		"remain_quota":             newRemain,
		"expected_remain_quota":    expectedRemain,
		"expected_unlimited_quota": expectedUnlimited,
	})
	require.NoError(t, err)

	router := gin.New()
	router.PATCH("/api/token/:id", func(c *gin.Context) {
		c.Set("id", 1)
		PatchToken(c)
	})
	req := httptest.NewRequest(http.MethodPatch, fmt.Sprintf("/api/token/%d", token.Id), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	var resp tokenAPIResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))

	var stored model.Token
	require.NoError(t, db.First(&stored, token.Id).Error)

	// Confirmed defect: stale PATCH succeeded across ABA transition (used_quota changed 0->1 while remain_quota 100->99->100).
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, resp.Success, "expected stale PATCH CAS to succeed on ABA state reproducing C4")
	assert.Equal(t, 0, stored.RemainQuota)
	assert.Equal(t, 1, stored.UsedQuota)
	t.Logf("[C4 CONFIRMED] After ABA (remain 100->99->100, used 0->1), stale PATCH(expected=100, new=0) returned success=%v; stored remain=%d used=%d",
		resp.Success, stored.RemainQuota, stored.UsedQuota)
}

// TestInvariantC5_BillingSubscriptionLeaksUserQuotaWhenSwitchOff reproduces Z3 counterexample C5:
// Even when a token has AllowUserQuotaQuery=false (so GET /api/usage/token/ hides user_quota),
// GET /v1/dashboard/billing/subscription and GET /v1/dashboard/billing/usage (controller/billing.go:11-108)
// never check token.AllowUserQuotaQuery; whenever DisplayTokenStatEnabled=false, the token discloses
// the account owner's user-level quota and used_quota!
func TestInvariantC5_BillingSubscriptionLeaksUserQuotaWhenSwitchOff(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldDisplayTokenStat := common.DisplayTokenStatEnabled
	oldQPU := common.QuotaPerUnit
	oldDisplayType := operation_setting.GetGeneralSetting().QuotaDisplayType
	common.DisplayTokenStatEnabled = false
	common.QuotaPerUnit = 500_000
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		common.DisplayTokenStatEnabled = oldDisplayTokenStat
		common.QuotaPerUnit = oldQPU
		operation_setting.GetGeneralSetting().QuotaDisplayType = oldDisplayType
	})

	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())

	// Owner has $100 remain (50,000,000) + $20 used (10,000,000) = $120 total user quota.
	// Token itself has only $1 remain (500,000) and AllowUserQuotaQuery = FALSE!
	user := &model.User{
		Username:    "owner-c5",
		Password:    "placeholder",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		Quota:       50_000_000,
		UsedQuota:   10_000_000,
		AuthVersion: 1,
		AffCode:     "owner-c5",
	}
	require.NoError(t, db.Create(user).Error)
	tokenKey := "privkeyc51234567"
	token := seedToken(t, db, user.Id, "restricted-key", tokenKey)
	require.NoError(t, db.Model(token).Updates(map[string]any{
		"remain_quota":           500_000,
		"used_quota":             0,
		"allow_user_quota_query": false,
	}).Error)

	// 1. /api/usage/token/ properly hides user_quota when AllowUserQuotaQuery=false
	router := gin.New()
	router.GET("/api/usage/token/", middleware.TokenAuthReadOnly(), GetTokenUsage)
	router.GET("/v1/dashboard/billing/subscription", func(c *gin.Context) {
		// Simulates router/dashboard.go:16-19 TokenAuth() context population for this token
		c.Set("id", user.Id)
		c.Set("token_id", token.Id)
		GetSubscription(c)
	})
	router.GET("/v1/dashboard/billing/usage", func(c *gin.Context) {
		c.Set("id", user.Id)
		c.Set("token_id", token.Id)
		GetUsage(c)
	})

	reqUsage := httptest.NewRequest(http.MethodGet, "/api/usage/token/", nil)
	reqUsage.Header.Set("Authorization", "Bearer sk-"+tokenKey)
	recUsage := httptest.NewRecorder()
	router.ServeHTTP(recUsage, reqUsage)
	require.Equal(t, http.StatusOK, recUsage.Code)
	assert.NotContains(t, recUsage.Body.String(), "user_quota", "/api/usage/token/ respects AllowUserQuotaQuery=false")

	// 2. /v1/dashboard/billing/subscription leaks owner's $120 account quota!
	reqSub := httptest.NewRequest(http.MethodGet, "/v1/dashboard/billing/subscription", nil)
	recSub := httptest.NewRecorder()
	router.ServeHTTP(recSub, reqSub)
	require.Equal(t, http.StatusOK, recSub.Code)

	var subResp OpenAISubscriptionResponse
	require.NoError(t, json.Unmarshal(recSub.Body.Bytes(), &subResp))

	// 3. /v1/dashboard/billing/usage leaks owner's $20 (2000 cents) account used_quota!
	reqBillUsage := httptest.NewRequest(http.MethodGet, "/v1/dashboard/billing/usage", nil)
	recBillUsage := httptest.NewRecorder()
	router.ServeHTTP(recBillUsage, reqBillUsage)
	require.Equal(t, http.StatusOK, recBillUsage.Code)

	var usageResp OpenAIUsageResponse
	require.NoError(t, json.Unmarshal(recBillUsage.Body.Bytes(), &usageResp))

	// Confirmed defect: owner's $120 total & $20 used leaked despite token.AllowUserQuotaQuery == false!
	assert.InDelta(t, 120.0, subResp.HardLimitUSD, 1e-6, "expected owner's $120 account total to leak reproducing C5")
	assert.InDelta(t, 2000.0, usageResp.TotalUsage, 1e-6, "expected owner's $20 account usage (2000 cents) to leak reproducing C5")
	t.Logf("[C5 CONFIRMED] Token AllowUserQuotaQuery=false (token=$1): /api/usage/token/ hid user_quota, while /v1/dashboard/billing/subscription leaked hard_limit_usd=%.2f and /v1/dashboard/billing/usage leaked total_usage=%.2f cents",
		subResp.HardLimitUSD, usageResp.TotalUsage)
}
