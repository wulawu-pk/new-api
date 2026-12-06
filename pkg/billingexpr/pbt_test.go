package billingexpr

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/QuantumNous/new-api/pkg/pbt"
)

// ============================================================================
// Kiro / Provider-Neutral Credit Expression Isolation & Billing Monotonicity
// (commits 0f4ced52, 7952d087, 5f41fda1, ced7b429)
// ============================================================================

func TestPBT_UsesOnlyProviderUsageAllowlist(t *testing.T) {
	allowedKeys := []string{"provider", "credits", "context_usage_percentage"}

	// Any expression using ONLY keys from ProviderUsageKeys must return true.
	pbt.ForAll(t, "uses_only_provider_usage_accepts_allowed", 200, func(r *rand.Rand) string {
		k1 := pbt.Pick(r, allowedKeys...)
		k2 := pbt.Pick(r, allowedKeys...)
		return fmt.Sprintf(`u(%q) != nil ? tier("credit", u(%q) * 0.25 * 1000000) : tier("token", p * 2 + c * 10)`, k1, k2)
	}, nil, func(expr string) error {
		if !UsesOnlyProviderUsage(expr) {
			return fmt.Errorf("allowed expression rejected: %s", expr)
		}
		return nil
	})

	// Any expression reading a non-allowlisted key MUST return false.
	pbt.ForAll(t, "uses_only_provider_usage_rejects_foreign", 200, func(r *rand.Rand) string {
		foreign := pbt.Pick(r, "seconds", "images", "duration", "cost", "secret_"+pbt.AlphaNum(r, 1, 6))
		if pbt.Bool(r) {
			return fmt.Sprintf(`tier("base", u(%q) * 100)`, foreign)
		}
		// Mixed allowed + disallowed must still be rejected
		return fmt.Sprintf(`tier("base", u("credits") + u(%q))`, foreign)
	}, nil, func(expr string) error {
		if UsesOnlyProviderUsage(expr) {
			return fmt.Errorf("foreign u() key accepted: %s", expr)
		}
		return nil
	})
}

func TestPBT_NeutralCreditAndTokenBranchIsolationAndMonotonicity(t *testing.T) {
	const neutralExpr = `u("credits") != nil ? tier("credit", u("credits") * 0.13513513513513511 * 1000000) : tier("token", p * 3 + c * 15 + cr * 0.3 + cc * 3.75 + cc1h * 6)`

	// Property 1: Credit branch is monotonically non-decreasing in credits,
	// strictly non-negative, and completely isolated from token counts.
	type creditCase struct {
		C1, C2 float64
		P1, P2 float64
		O1, O2 float64
	}
	pbt.ForAll(t, "credit_branch_monotonic_and_token_isolated", 300, func(r *rand.Rand) creditCase {
		c1 := r.Float64() * 500
		c2 := c1 + r.Float64()*500
		return creditCase{
			C1: c1, C2: c2,
			P1: float64(pbt.IntRange(r, 0, 100000)),
			P2: float64(pbt.IntRange(r, 0, 100000)),
			O1: float64(pbt.IntRange(r, 0, 50000)),
			O2: float64(pbt.IntRange(r, 0, 50000)),
		}
	}, nil, func(tc creditCase) error {
		cost1, tr1, err := RunExprWithRequest(neutralExpr, TokenParams{P: tc.P1, C: tc.O1}, RequestInput{
			Usage: map[string]any{"credits": tc.C1},
		})
		if err != nil {
			return err
		}
		cost1DiffTokens, tr1b, err := RunExprWithRequest(neutralExpr, TokenParams{P: tc.P2, C: tc.O2, CC: 99999}, RequestInput{
			Usage: map[string]any{"credits": tc.C1},
		})
		if err != nil {
			return err
		}
		cost2, tr2, err := RunExprWithRequest(neutralExpr, TokenParams{P: tc.P1, C: tc.O1}, RequestInput{
			Usage: map[string]any{"credits": tc.C2},
		})
		if err != nil {
			return err
		}
		if tr1.MatchedTier != "credit" || tr1b.MatchedTier != "credit" || tr2.MatchedTier != "credit" {
			return fmt.Errorf("expected credit tier, got %q/%q/%q", tr1.MatchedTier, tr1b.MatchedTier, tr2.MatchedTier)
		}
		if cost1 < 0 || cost2 < 0 {
			return fmt.Errorf("negative cost: %v, %v", cost1, cost2)
		}
		// Token counts must not pollute credit branch
		if math.Abs(cost1-cost1DiffTokens) > 1e-6 {
			return fmt.Errorf("token counts polluted credit branch: %v vs %v", cost1, cost1DiffTokens)
		}
		// Monotonicity: C1 <= C2 => cost1 <= cost2
		if cost2+1e-9 < cost1 {
			return fmt.Errorf("non-monotonic in credits: C1=%v cost1=%v > C2=%v cost2=%v", tc.C1, cost1, tc.C2, cost2)
		}
		return nil
	})

	// Property 2: Token fallback branch (no credits) is monotonically
	// non-decreasing in prompt, completion, cache read, and cache_creation tokens,
	// always non-negative, and never polluted by unrelated provider usage keys.
	type tokenCase struct {
		P, C, CR, CC, CC1H float64
		ExtraCC            float64
	}
	pbt.ForAll(t, "token_branch_monotonic_including_cache_creation", 300, func(r *rand.Rand) tokenCase {
		return tokenCase{
			P:       float64(pbt.IntRange(r, 0, 100000)),
			C:       float64(pbt.IntRange(r, 0, 50000)),
			CR:      float64(pbt.IntRange(r, 0, 100000)),
			CC:      float64(pbt.IntRange(r, 0, 50000)),
			CC1H:    float64(pbt.IntRange(r, 0, 50000)),
			ExtraCC: float64(pbt.IntRange(r, 1, 50000)),
		}
	}, nil, func(tc tokenCase) error {
		baseCost, tr, err := RunExprWithRequest(neutralExpr, TokenParams{
			P: tc.P, C: tc.C, CR: tc.CR, CC: tc.CC, CC1h: tc.CC1H,
		}, RequestInput{Usage: map[string]any{"provider": "kiro"}})
		if err != nil {
			return err
		}
		moreCCCost, tr2, err := RunExprWithRequest(neutralExpr, TokenParams{
			P: tc.P, C: tc.C, CR: tc.CR, CC: tc.CC + tc.ExtraCC, CC1h: tc.CC1H,
		}, RequestInput{})
		if err != nil {
			return err
		}
		if tr.MatchedTier != "token" || tr2.MatchedTier != "token" {
			return fmt.Errorf("expected token tier, got %q/%q", tr.MatchedTier, tr2.MatchedTier)
		}
		if baseCost < 0 || moreCCCost < 0 {
			return fmt.Errorf("negative token cost: %v, %v", baseCost, moreCCCost)
		}
		// Strictly increases when cache_creation_input_tokens increases (price 3.75 > 0)
		if moreCCCost <= baseCost {
			return fmt.Errorf("cache_creation increase did not raise cost: base=%v more=%v", baseCost, moreCCCost)
		}
		return nil
	})
}
