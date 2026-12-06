package service

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestInvariantA2_SmokeTestedExprCanSettleNegativeQuota reproduces Z3 counterexample A2:
// SmokeTestExpr only probes 7 fixed vectors (all having p >= c), so an expression
// like `tier("default", p * 2 - c * 0.5)` passes SmokeTestExpr, yet settles to a
// NEGATIVE ActualQuotaAfterGroup when c > 4*p, causing SettleBilling to credit free quota.
func TestInvariantA2_SmokeTestedExprCanSettleNegativeQuota(t *testing.T) {
	exprStr := `tier("default", p * 2 - c * 0.5)`
	require.NoError(t, billing_setting.SmokeTestExpr(exprStr), "expression unexpectedly rejected by SmokeTestExpr")

	snap := makeSnapshot(exprStr, 1.0, 2499, 0)
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{
		P:   2499,
		C:   10000,
		Len: 2499,
	}, billingexpr.RequestInput{})
	require.NoError(t, err)

	// Confirmed defect: actual settled quota is negative (-1) despite non-negative tokens & groupRatio=1.0.
	assert.Less(t, res.ActualQuotaAfterGroup, 0, "expected negative settled quota reproducing A2")
	t.Logf("[A2 CONFIRMED] SmokeTestExpr passed for %q, runtime (p=2499,c=10000) settled to ActualQuotaAfterGroup=%d", exprStr, res.ActualQuotaAfterGroup)
}

// TestInvariantA3_KiroZeroTokenCreditDivergesFromHasBillableUsage reproduces Z3 counterexample A3:
// When a kiro upstream reports provider_usage credits > 0 while prompt+completion tokens == 0,
// TryTieredSettle settles a positive quota (> 0) that PostTextConsumeQuota passes to SettleBilling,
// YET summary.hasBillableUsage() remains false (skipping UpdateUserUsedQuotaAndRequestCount and
// UpdateChannelUsedQuota, and logging "nothing was charged").
func TestInvariantA3_KiroZeroTokenCreditDivergesFromHasBillableUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	kiroExpr := `u("provider") == "kiro" ? tier("credit", u("credits") * 250000) : tier("token", p * 2 + c * 10)`
	require.NoError(t, billing_setting.SmokeTestExpr(kiroExpr))

	relayInfo := makeRelayInfo(kiroExpr, 1.0, 0, 0)
	relayInfo.PriceData = types.PriceData{
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1.0},
	}
	relayInfo.ProviderUsage = map[string]any{
		"provider": "kiro",
		"credits":  0.05,
	}

	usage := &dto.Usage{PromptTokens: 0, CompletionTokens: 0, TotalTokens: 0}
	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	usedVars := billingexpr.UsedVarsByHash(relayInfo.TieredBillingSnapshot.ExprString, relayInfo.TieredBillingSnapshot.ExprHash)
	tieredTokens := BuildTieredTokenParams(usage, summary.IsClaudeUsageSemantic, usedVars)
	ok, tieredQuota, tieredRes := TryTieredSettle(relayInfo, tieredTokens)
	require.True(t, ok)
	summary.Quota = composeTieredTextQuota(relayInfo, summary, tieredQuota, tieredRes)
	summary.FixedPriceBilling = isFixedPriceSettlement(relayInfo, tieredRes)

	// Confirmed defect: SettleBilling receives summary.Quota > 0, while hasBillableUsage() is false!
	assert.Greater(t, summary.Quota, 0, "expected positive kiro credit settlement quota")
	assert.False(t, summary.hasBillableUsage(), "expected hasBillableUsage() == false reproducing A3 accounting drift")
	t.Logf("[A3 CONFIRMED] kiro credits=0.05 with TotalTokens=0 => summary.Quota=%d (charged by SettleBilling), but hasBillableUsage()=%v (skips used_quota & logs 'nothing was charged')", summary.Quota, summary.hasBillableUsage())
}

// TestInvariantA4_ClaudeUntaggedUsageDropsCacheWriteSplit reproduces Z3 counterexample A4:
// When RelayFormatClaude infers summary.IsClaudeUsageSemantic == true while usage.UsageSemantic == "",
// calculateTextQuotaSummary bills ClaudeCacheCreation5mTokens & ClaudeCacheCreation1hTokens,
// whereas BuildTieredTokenParams checks `usage.UsageSemantic == "anthropic"` (line 41) instead of
// `isClaudeUsageSemantic`, dropping both cc1h and (when CacheCreationTokensTotal==0) cc to 0.
func TestInvariantA4_ClaudeUntaggedUsageDropsCacheWriteSplit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat: relaytypes.RelayFormatClaude,
		PriceData: types.PriceData{
			ModelRatio:            1.5,
			CompletionRatio:       5.0,
			CacheCreationRatio:    1.25,
			CacheCreation5mRatio:  1.25,
			CacheCreation1hRatio:  2.0,
			GroupRatioInfo:        types.GroupRatioInfo{GroupRatio: 1.0},
		},
	}

	// UsageSemantic is empty (""); RelayFormatClaude implies anthropic semantic.
	usage := &dto.Usage{
		PromptTokens:                100,
		CompletionTokens:            10,
		TotalTokens:                 110,
		ClaudeCacheCreation5mTokens: 1000,
		ClaudeCacheCreation1hTokens: 2000,
	}

	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)
	require.True(t, summary.IsClaudeUsageSemantic, "RelayFormatClaude should infer IsClaudeUsageSemantic=true")

	usedVars := billingexpr.UsedVars(cacheExpr) // uses p, c, cr, cc, cc1h
	params := BuildTieredTokenParams(usage, summary.IsClaudeUsageSemantic, usedVars)

	// Confirmed defect: BuildTieredTokenParams completely drops 5m/1h split because usage.UsageSemantic != "anthropic".
	assert.Equal(t, 0.0, params.CC, "expected params.CC == 0 reproducing A4 drop")
	assert.Equal(t, 0.0, params.CC1h, "expected params.CC1h == 0 reproducing A4 drop")
	t.Logf("[A4 CONFIRMED] IsClaudeUsageSemantic=true, UsageSemantic=\"\": summary has 5m=%d/1h=%d (ratio Quota=%d), but BuildTieredTokenParams produced CC=%g, CC1h=%g, Len=%g",
		summary.CacheCreationTokens5m, summary.CacheCreationTokens1h, summary.Quota, params.CC, params.CC1h, params.Len)
}

// TestInvariantA5_TieredPaidMicroRequestRoundsToZeroQuota reproduces Z3 counterexample A5:
// Legacy ratio mode enforces a minimum 1-quota charge for positive billable usage on paid models
// (service/text_quota.go:383-385), whereas tiered_expr overwrites summary.Quota with QuotaRoundChecked
// without a floor, allowing strictly positive paid requests to settle to 0 quota.
func TestInvariantA5_TieredPaidMicroRequestRoundsToZeroQuota(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	cheapExpr := `tier("default", p * 0.1 + c * 0.4)`
	relayInfo := makeRelayInfo(cheapExpr, 1.0, 1, 0)
	relayInfo.PriceData = types.PriceData{
		ModelRatio:      0.05, // $0.10/1M input in ratio units (0.05 * $2/1M)
		CompletionRatio: 4.0,  // $0.40/1M output
		GroupRatioInfo:  types.GroupRatioInfo{GroupRatio: 1.0},
	}

	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 0, TotalTokens: 1}
	ratioSummary := calculateTextQuotaSummary(ctx, relayInfo, usage)

	usedVars := billingexpr.UsedVars(cheapExpr)
	params := BuildTieredTokenParams(usage, false, usedVars)
	ok, tieredQuota, _ := TryTieredSettle(relayInfo, params)
	require.True(t, ok)

	// Confirmed defect: ratio mode charges 1 quota; tiered_expr mode charges 0 quota for identical price & usage.
	assert.Equal(t, 1, ratioSummary.Quota, "ratio mode enforces min-1-quota floor")
	assert.Equal(t, 0, tieredQuota, "expected tiered_expr to round paid micro-request to 0 reproducing A5")
	t.Logf("[A5 CONFIRMED] p=1, c=0 at $0.10/1M input: ratio mode charges %d quota, tiered_expr settles to %d quota", ratioSummary.Quota, tieredQuota)
}
