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

func TestInvariantA2_NegativeCostRejectedAtValidationAndSettlement(t *testing.T) {
	exprStr := `tier("default", p * 2 - c * 0.5)`
	require.Error(t, billing_setting.SmokeTestExpr(exprStr))

	snap := makeSnapshot(exprStr, 1.0, 2499, 0)
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{
		P:   2499,
		C:   10000,
		Len: 2499,
	}, billingexpr.RequestInput{})
	require.Error(t, err)
	assert.Zero(t, res.ActualQuotaAfterGroup)
}

func TestInvariantA3_KiroCreditsAreBillableWithoutTokens(t *testing.T) {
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
	summary.applyTieredSettlement(relayInfo, tieredQuota, tieredRes)
	assert.Positive(t, summary.Quota)
	assert.True(t, summary.hasBillableUsage())
}

func TestInvariantA4_ClaudeUntaggedUsagePreservesCacheWriteSplit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	relayInfo := &relaycommon.RelayInfo{
		RelayFormat: relaytypes.RelayFormatClaude,
		PriceData: types.PriceData{
			ModelRatio:           1.5,
			CompletionRatio:      5.0,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 2.0,
			GroupRatioInfo:       types.GroupRatioInfo{GroupRatio: 1.0},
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

	assert.Equal(t, 1000.0, params.CC)
	assert.Equal(t, 2000.0, params.CC1h)
}

func TestInvariantA5_TieredPaidMicroRequestHasQuotaFloor(t *testing.T) {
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

	assert.Equal(t, 1, ratioSummary.Quota)
	assert.Equal(t, 1, tieredQuota)
	for _, free := range []*relaycommon.RelayInfo{makeRelayInfo(`tier("free", fixed(0))`, 1, 1, 0), makeRelayInfo(cheapExpr, 0, 1, 0)} {
		ok, quota, result := TryTieredSettle(free, params)
		require.True(t, ok)
		require.NotNil(t, result)
		assert.Zero(t, quota)
	}
}
