package billingexpr

import (
	"testing"
)

const (
	benchTieredExpr      = `len <= 200000 ? tier("standard", p * 3 + c * 15 + cr * 0.3 + cc * 3.75 + cc1h * 6 + img * 3 + img_o * 30 + ai * 10 + ao * 40) : tier("long_context", p * 6 + c * 22.5 + cr * 0.6 + cc * 7.5 + cc1h * 12 + img * 6 + img_o * 60 + ai * 20 + ao * 80)`
	benchRequestRuleExpr = `(len <= 200000 ? tier("standard", p * 3 + c * 15 + cr * 0.3 + cc * 3.75) : tier("long_context", p * 6 + c * 22.5 + cr * 0.6 + cc * 7.5)) * (param("service_tier") == "fast" ? 2 : 1) * (has(header("anthropic-beta"), "fast-mode-2026-02-01") ? 1.5 : 1)`
	benchKiroExpr        = `u("provider") == "kiro" ? tier("credit", u("credits") * 0.13513513513513511 * 1000000) : tier("token", p * 2 + c * 10 + cr * 0.1 + cc * 2.5 + cc1h * 4)`
)

func BenchmarkRunExprByHash_Tiered(b *testing.B) {
	hash := ExprHashString(benchTieredExpr)
	_, _ = CompileFromCacheByHash(benchTieredExpr, hash)
	params := TokenParams{P: 150000, C: 10000, Len: 188000, CR: 30000, CC: 5000, Img: 2000, AI: 1000, AO: 500}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = RunExprByHash(benchTieredExpr, hash, params)
	}
}

func BenchmarkRunExprByHash_WithRequestRules(b *testing.B) {
	hash := ExprHashString(benchRequestRuleExpr)
	_, _ = CompileFromCacheByHash(benchRequestRuleExpr, hash)
	params := TokenParams{P: 150000, C: 10000, Len: 188000, CR: 30000, CC: 5000}
	req := RequestInput{
		Headers: map[string]string{"Anthropic-Beta": "prompt-caching-2024-07-31,fast-mode-2026-02-01"},
		Body:    []byte(`{"model":"claude-opus-4-6","service_tier":"fast","max_tokens":4096}`),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = RunExprByHashWithRequest(benchRequestRuleExpr, hash, params, req)
	}
}

func BenchmarkComputeTierPrices_TokenTier(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ComputeTierPrices(benchTieredExpr, "standard", false, 1.5)
	}
}

func BenchmarkComputeTierPrices_CreditTier(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ComputeTierPrices(benchKiroExpr, "credit", false, 1.85)
	}
}

func BenchmarkUsesOnlyProviderUsage(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = UsesOnlyProviderUsage(benchKiroExpr)
	}
}
