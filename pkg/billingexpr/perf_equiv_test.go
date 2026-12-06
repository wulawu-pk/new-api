package billingexpr

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFastEvalStrictlyMatchesExprVM(t *testing.T) {
	img2 := 2
	cases := []struct {
		name   string
		expr   string
		params TokenParams
		req    RequestInput
	}{
		{
			name:   "tiered_standard",
			expr:   benchTieredExpr,
			params: TokenParams{P: 150000, C: 10000, Len: 188000, CR: 30000, CC: 5000, CC1h: 2000, Img: 1000, ImgO: 500, AI: 300, AO: 200},
		},
		{
			name:   "tiered_long_context",
			expr:   benchTieredExpr,
			params: TokenParams{P: 250000, C: 10000, Len: 250000, CR: 50000},
		},
		{
			name:   "request_rules_both_matched",
			expr:   benchRequestRuleExpr,
			params: TokenParams{P: 1000, C: 500, Len: 1500, CR: 200, CC: 100},
			req: RequestInput{
				Headers: map[string]string{"Anthropic-Beta": "prompt-caching,fast-mode-2026-02-01"},
				Body:    []byte(`{"model":"claude","service_tier":"fast"}`),
			},
		},
		{
			name:   "request_rules_unmatched_missing_param",
			expr:   benchRequestRuleExpr,
			params: TokenParams{P: 1000, C: 500, Len: 1500},
			req: RequestInput{
				Headers: map[string]string{"X-Other": "1"},
				Body:    []byte(`{"model":"claude"}`),
			},
		},
		{
			name:   "provider_usage_kiro_credit",
			expr:   benchKiroExpr,
			params: TokenParams{P: 100, C: 50},
			req:    RequestInput{Usage: map[string]any{"provider": "kiro", "credits": 0.0442}},
		},
		{
			name:   "provider_usage_fallback_token",
			expr:   benchKiroExpr,
			params: TokenParams{P: 100, C: 50, CR: 20, CC: 10, CC1h: 5},
			req:    RequestInput{Usage: map[string]any{}},
		},
		{
			name:   "fixed_pricing_with_image_count",
			expr:   `tier("hd", fixed(0.08)) * image_count`,
			params: TokenParams{},
			req:    RequestInput{ImageCount: &img2},
		},
		{
			name:   "math_helpers_and_unary",
			expr:   `tier("m", max(p * 2, 100) + min(c, 50) + abs(-12.5) + ceil(1.2) + floor(1.8))`,
			params: TokenParams{P: 40, C: 80},
		},
		{
			name:   "nested_param_and_escaped_param",
			expr:   `(param("nested.flag") == true ? 2 : 1) * (param("escaped") == "a\nb" ? 3 : 1) * tier("t", p * 1)`,
			params: TokenParams{P: 100},
			req:    RequestInput{Body: []byte(`{"nested":{"flag":true},"escaped":"a\nb"}`)},
		},
		{
			name:   "runtime_nil_error_matches_vm",
			expr:   `u("missing") * 2`,
			params: TokenParams{},
			req:    RequestInput{Usage: map[string]any{}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry, err := compileEntryFromCache(tc.expr)
			require.NoError(t, err)

			fastVal, fastTrace, fastErr := runEntry(entry, tc.params, tc.req)
			slowVal, slowTrace, slowErr := runProgram(entry.prog, entry.requestRules, entry.usedVars, tc.params, tc.req)

			if slowErr != nil {
				require.Error(t, fastErr)
				assert.Equal(t, slowErr.Error(), fastErr.Error())
				return
			}
			require.NoError(t, fastErr)
			assert.InDelta(t, slowVal, fastVal, 1e-12)
			assert.Equal(t, slowTrace, fastTrace)
			assert.False(t, math.IsNaN(fastVal))
		})
	}
}

func TestTierPricesAndProviderUsageCacheConsistency(t *testing.T) {
	InvalidateCache()
	p1, err := ComputeTierPrices(benchTieredExpr, "standard", false, 1.5)
	require.NoError(t, err)
	p2, err := ComputeTierPrices(benchTieredExpr, "standard", false, 2.0)
	require.NoError(t, err)
	assert.Equal(t, 4.5, p1.PerMillion["p"])
	assert.Equal(t, 6.0, p2.PerMillion["p"])

	assert.True(t, UsesOnlyProviderUsage(benchKiroExpr))
	assert.True(t, UsesOnlyProviderUsage(benchKiroExpr))
	assert.False(t, UsesOnlyProviderUsage(benchTieredExpr))
	InvalidateCache()
	assert.True(t, UsesOnlyProviderUsage(benchKiroExpr))
}
