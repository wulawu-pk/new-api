"""Domain A: Billing & Quota Arithmetic — Formal Invariants via Z3.

Targets:
  - service/billing_session.go, service/billing.go, service/funding_source.go
  - pkg/billingexpr/settle.go, common/quota_math.go, setting/billing_setting/tiered_billing.go
  - service/text_quota.go (kiro credit settlement & hasBillableUsage)
  - service/tiered_settle.go (BuildTieredTokenParams cache-write split)
  - relay/helper/price.go & service/text_quota.go (sub-quota rounding floor)
"""

from __future__ import annotations

import json
from z3 import (
    And,
    Bool,
    If,
    Int,
    Not,
    Or,
    Real,
    RealVal,
    Solver,
    ToReal,
    sat,
    unsat,
)


def _model_dict(m) -> dict:
    out = {}
    for d in m.decls():
        val = m[d]
        out[d.name()] = str(val)
    return out


def _half_away_from_zero(x):
    """Exact SMT encoding of Go math.Round(x) (half away from zero) -> Int."""
    k = Int(f"round_{x.hash()}")
    # For x >= 0: k - 0.5 <= x < k + 0.5  (ties 0.5 round up to k)
    # For x < 0:  k - 0.5 < x <= k + 0.5  (ties -0.5 round down to k)
    cond = If(
        x >= 0,
        And(ToReal(k) - RealVal("0.5") <= x, x < ToReal(k) + RealVal("0.5")),
        And(ToReal(k) - RealVal("0.5") < x, x <= ToReal(k) + RealVal("0.5")),
    )
    return k, cond


def check_a1_preconsume_settle_conservation() -> dict:
    """A1: BillingSession pre-consume + extra reserve + settle/refund balance conservation.

    Model assumptions:
      - Single request lifecycle on WalletFunding (no DB/network partial failure between steps).
      - Initial wallet balance B0, token balance T0.
      - PreConsume deducts effective_pre (0 if trusted else pre >= 0).
      - Optional Reserve(target) adds delta_r = max(0, target - effective_pre) if not trusted or require_avail.
      - Settle(actual) adjusts by (actual - pre_total); Refund() restores pre_total.
    Invariant:
      - After Settle(actual): B0 - B_final == actual AND T0 - T_final == actual.
      - After Refund():       B_refund == B0 AND T_refund == T0.
    """
    s = Solver()
    b0, t0 = Int("B0"), Int("T0")
    pre, target, actual = Int("pre"), Int("target"), Int("actual")
    trusted, require_avail = Bool("trusted"), Bool("require_avail")

    s.add(pre >= 0, target >= 0, actual >= 0)

    eff_pre = If(trusted, 0, pre)
    b1 = b0 - eff_pre
    t1 = t0 - eff_pre

    # Reserve step (service/billing_session.go:167-200)
    do_reserve = And(Or(Not(trusted), require_avail), target > eff_pre)
    delta_r = If(do_reserve, target - eff_pre, 0)
    pre_total = eff_pre + delta_r
    b2 = b1 - delta_r
    t2 = t1 - delta_r

    # Settle path (service/billing_session.go:47-85)
    delta_s = actual - pre_total
    b_settled = b2 - delta_s
    t_settled = t2 - delta_s

    # Refund path (service/billing_session.go:88-129)
    b_refunded = b2 + pre_total
    t_refunded = t2 + pre_total

    inv = And(
        b0 - b_settled == actual,
        t0 - t_settled == actual,
        b_refunded == b0,
        t_refunded == t0,
    )
    s.add(Not(inv))
    res = s.check()
    return {
        "id": "A1",
        "domain": "A",
        "name": "BillingSession pre-consume/reserve/settle/refund balance conservation",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "service/billing_session.go:47-200",
            "service/funding_source.go:42-75",
        ],
        "assumptions": "Single-request happy path without DB mid-flight failure; non-negative pre/target/actual.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_a2_tiered_settlement_non_negativity() -> dict:
    """A2: Tiered expression settlement non-negativity after SmokeTestExpr.

    Model assumptions:
      - Admin saves a linear tiered_expr: cost = w_p * p + w_c * c + w_cr * cr + w_cc * cc
        (in $/1M tokens), passing SmokeTestExpr's 7 fixed vectors in
        setting/billing_setting/tiered_billing.go:210-218.
      - ComputeTieredQuotaWithRequest converts cost/1e6 * 500000 * group_ratio and
        rounds via common.QuotaRoundChecked (bounded to [MinInt32, MaxInt32], NO clamp at 0).
      - SettleBilling passes actualQuota straight to BillingSession.Settle without >= 0 check.
    Invariant:
      - For any non-negative runtime tokens (p, c, cr, cc) and group_ratio > 0,
        ActualQuotaAfterGroup >= 0 (user cannot be credited free balance).
    """
    s = Solver()
    w_p, w_c, w_cr, w_cc = Real("w_p"), Real("w_c"), Real("w_cr"), Real("w_cc")
    # Reasonable bounded coefficients
    for w in (w_p, w_c, w_cr, w_cc):
        s.add(w >= -100, w <= 100)

    # Exact 7 smoke-test vectors from setting/billing_setting/tiered_billing.go:210-218
    # (P, C, CR, CC) — note CC is 0 in ALL 7 smoke vectors!
    smoke_vectors = [
        (0, 0, 0, 0),
        (1000, 1000, 0, 0),
        (100000, 100000, 0, 0),
        (1000000, 1000000, 0, 0),
        (300, 100, 100, 0),
        (800, 50, 0, 0),
        (0, 0, 0, 0),  # vector 7 only sets Len & ImgCR
    ]
    for p_v, c_v, cr_v, cc_v in smoke_vectors:
        s.add(w_p * p_v + w_c * c_v + w_cr * cr_v + w_cc * cc_v >= 0)

    # Also test without needing negative w_cc: even with w_cc == 0 (only p, c, cr used)
    # Smoke vectors always have p >= c and p >= 3*cr, so e.g. w_p=2, w_c=-1 passes smoke test!
    p, c, cr, cc = Int("p"), Int("c"), Int("cr"), Int("cc")
    group_ratio = Real("group_ratio")
    s.add(p >= 0, c >= 0, cr >= 0, cc >= 0)
    s.add(p <= 10000, c <= 10000, cr <= 10000, cc <= 10000)
    s.add(group_ratio == RealVal("1.0"))
    # Keep coefficients simple integers for clean PoC
    s.add(w_p == RealVal("2.0"), w_cc == RealVal("0.0"), w_cr == RealVal("0.0"))

    raw_cost = w_p * ToReal(p) + w_c * ToReal(c) + w_cr * ToReal(cr) + w_cc * ToReal(cc)
    # QuotaPerUnit = 500000, so raw_cost / 1e6 * 500000 = raw_cost / 2
    quota_float = raw_cost * RealVal("0.5") * group_ratio
    actual_quota, round_cond = _half_away_from_zero(quota_float)
    s.add(round_cond)

    # Negate invariant: actual_quota < 0 (free wallet credit on settlement!)
    s.add(actual_quota < 0)
    res = s.check()
    return {
        "id": "A2",
        "domain": "A",
        "name": "Tiered expression settlement non-negativity after SmokeTestExpr",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "setting/billing_setting/tiered_billing.go:210-238",
            "pkg/billingexpr/settle.go:28-39",
            "common/quota_math.go:86-100",
            "service/billing.go:65-90",
        ],
        "assumptions": "Expression passes SmokeTestExpr (7 vectors); runtime tokens >= 0; QuotaRoundChecked clamps only to [MinInt32, MaxInt32].",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_a3_kiro_zero_token_accounting_parity() -> dict:
    """A3: PostTextConsumeQuota billable-usage flag vs SettleBilling charge parity (kiro credits).

    Model assumptions:
      - Models service/text_quota.go:76-81 (hasBillableUsage) and 428-468 (PostTextConsumeQuota).
      - Kiro upstream reports provider_usage={provider:"kiro", credits > 0} with
        PromptTokens == 0, CompletionTokens == 0 (TotalTokens == 0), no Claude cache tokens,
        no tool surcharge, and tiered expression uses tier("credit", u("credits") * 250000)
        (BillingUnitToken, NOT fixed()).
    Invariant:
      - Whenever SettleBilling charges summary.Quota > 0, hasBillableUsage() MUST be true
        so UpdateUserUsedQuotaAndRequestCount & UpdateChannelUsedQuota run and logs agree.
    """
    s = Solver()
    prompt_tokens, completion_tokens = Int("prompt_tokens"), Int("completion_tokens")
    total_tokens = prompt_tokens + completion_tokens
    is_claude = Bool("is_claude")
    cache_tokens, cache_create = Int("cache_tokens"), Int("cache_create")
    tool_surcharge = Real("tool_surcharge")
    fixed_price = Bool("fixed_price")
    is_kiro = Bool("is_kiro")
    credits = Real("credits")
    group_ratio = Real("group_ratio")

    s.add(prompt_tokens >= 0, completion_tokens >= 0)
    s.add(cache_tokens >= 0, cache_create >= 0)
    s.add(tool_surcharge >= 0)
    s.add(credits >= 0, credits <= 10000)  # maxProviderCredits = 10000
    s.add(group_ratio == RealVal("1.0"))
    # Kiro credit expression uses tier("credit", ...) => BillingUnitToken => fixed_price == False
    s.add(Not(fixed_price))

    # hasBillableUsage() in service/text_quota.go:76-81
    has_billable = Or(
        fixed_price,
        total_tokens > 0,
        And(is_claude, Or(cache_tokens > 0, cache_create > 0)),
        tool_surcharge > 0,
    )

    # Kiro expression: u("provider") == "kiro" ? credits * 250000 : p * 2 + c * 10
    raw_cost = If(
        is_kiro,
        credits * RealVal("250000"),
        ToReal(prompt_tokens) * 2 + ToReal(completion_tokens) * 10,
    )
    quota_float = raw_cost * RealVal("0.5") * group_ratio
    settled_quota, round_cond = _half_away_from_zero(quota_float)
    s.add(round_cond)

    # Invariant: settled_quota > 0 => has_billable
    # Counterexample: SettleBilling charges > 0, yet has_billable is False (skips used_quota updates & logs "nothing was charged")
    s.add(And(settled_quota > 0, Not(has_billable)))
    res = s.check()
    return {
        "id": "A3",
        "domain": "A",
        "name": "Kiro/tiered settlement charge vs hasBillableUsage() accounting parity",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "service/text_quota.go:76-81",
            "service/text_quota.go:428-468",
            "relay/channel/claude/relay-claude.go:109-135",
        ],
        "assumptions": "Kiro tiered_expr uses u('credits')*250000 (not fixed()); provider_usage reports credits in (0, 10000].",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_a4_claude_cache_write_split_consistency() -> dict:
    """A4: BuildTieredTokenParams vs calculateTextQuotaSummary Claude 5m/1h cache-write split parity.

    Model assumptions:
      - RelayFormat == RelayFormatClaude, so usageSemanticFromUsage returns "anthropic"
        and summary.IsClaudeUsageSemantic == true (service/text_quota.go:246, 390-398).
      - usage.UsageSemantic may be "" (untagged) or "anthropic".
      - BuildTieredTokenParams (service/tiered_settle.go:41) guards NormalizeCacheCreationSplit
        with `usage.UsageSemantic == "anthropic"` instead of `isClaudeUsageSemantic`.
      - Expression uses `cc` and `cc1h` separately (priced at 3.75 and 6.0 $/1M tokens).
    Invariant:
      - Billed 1h cache-write tokens (`cc1h`) and total cache-write tokens (`cc + cc1h`) in
        BuildTieredTokenParams equal those in calculateTextQuotaSummary whenever
        isClaudeUsageSemantic == true.
    """
    s = Solver()
    is_claude_semantic = Bool("is_claude_semantic")
    usage_semantic_tagged = Bool("usage_semantic_tagged")  # usage.UsageSemantic == "anthropic"
    cache_total = Int("cache_total")  # PromptTokensDetails.CacheCreationTokensTotal()
    split_5m = Int("split_5m")  # ClaudeCacheCreation5mTokens
    split_1h = Int("split_1h")  # ClaudeCacheCreation1hTokens

    s.add(is_claude_semantic == True)
    s.add(cache_total >= 0, split_5m >= 0, split_1h >= 0)
    # Valid Anthropic split: total == split_5m + split_1h (or total == 0 when only split fields populated)
    s.add(Or(cache_total == split_5m + split_1h, cache_total == 0))
    s.add(split_5m <= 100000, split_1h <= 100000)

    # Reference: calculateTextQuotaSummary (service/text_quota.go:328-331)
    rem = If(cache_total - split_5m - split_1h > 0, cache_total - split_5m - split_1h, 0)
    ref_cc5m = rem + split_5m
    ref_cc1h = split_1h

    # Actual: BuildTieredTokenParams (service/tiered_settle.go:37-51)
    # NormalizeCacheCreationSplit only runs if usage_semantic_tagged!
    norm_5m = If(cache_total > split_5m + split_1h, cache_total - split_1h, split_5m)
    actual_cc = If(usage_semantic_tagged, norm_5m, cache_total)
    actual_cc1h = If(usage_semantic_tagged, split_1h, 0)

    # Invariant: actual matches reference
    s.add(Not(And(actual_cc == ref_cc5m, actual_cc1h == ref_cc1h)))
    res = s.check()
    return {
        "id": "A4",
        "domain": "A",
        "name": "Claude 5m/1h cache-write split consistency in BuildTieredTokenParams",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "service/tiered_settle.go:37-51",
            "service/text_quota.go:244-246",
            "service/text_quota.go:328-332",
            "service/text_quota.go:390-398",
        ],
        "assumptions": "RelayFormatClaude sets isClaudeUsageSemantic=true; usage.UsageSemantic may be empty string.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_a5_tiered_paid_micro_request_zero_charge() -> dict:
    """A5: Paid model minimum-1-quota floor parity between ratio mode and tiered_expr mode.

    Model assumptions:
      - Legacy ratio mode (service/text_quota.go:381-385) enforces:
        if hasBillableUsage() && ratio > 0 && quota == 0 => quota = 1.
      - Tiered mode (service/text_quota.go:428-438) overwrites summary.Quota AFTER
        calculateTextQuotaSummary with common.QuotaRoundChecked(cost / 1e6 * 500000 * groupRatio),
        without any minimum-1-quota floor.
      - Example real model price: $0.10/1M input, $0.40/1M output (e.g., gemini-2.0-flash / gpt-4o-mini).
    Invariant:
      - Any positive billable usage (p + c > 0) on a strictly positive price & group_ratio
        yields settled quota >= 1 (cannot execute unlimited micro-requests for 0 quota).
    """
    s = Solver()
    p, c = Int("p"), Int("c")
    price_p = RealVal("0.10")   # $/1M input
    price_c = RealVal("0.40")   # $/1M output
    group_ratio = RealVal("1.0")

    s.add(p >= 0, c >= 0, p + c > 0)
    s.add(p <= 1000, c <= 1000)

    raw_cost = ToReal(p) * price_p + ToReal(c) * price_c
    # QuotaPerUnit = 500000 => raw_cost / 1e6 * 500000 = raw_cost * 0.5
    quota_float = raw_cost * RealVal("0.5") * group_ratio
    tiered_quota, round_cond = _half_away_from_zero(quota_float)
    s.add(round_cond)

    # Invariant: tiered_quota >= 1
    s.add(tiered_quota < 1)
    res = s.check()
    return {
        "id": "A5",
        "domain": "A",
        "name": "Paid tiered_expr micro-request minimum-1-quota floor parity",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "service/text_quota.go:381-385",
            "service/text_quota.go:428-438",
            "pkg/billingexpr/settle.go:37-38",
        ],
        "assumptions": "Paid model ($0.10/1M input, $0.40/1M output), groupRatio=1.0, QuotaPerUnit=500000, p+c>0.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def run() -> list[dict]:
    return [
        check_a1_preconsume_settle_conservation(),
        check_a2_tiered_settlement_non_negativity(),
        check_a3_kiro_zero_token_accounting_parity(),
        check_a4_claude_cache_write_split_consistency(),
        check_a5_tiered_paid_micro_request_zero_charge(),
    ]


if __name__ == "__main__":
    results = run()
    for r in results:
        print(f"[{r['id']}] {r['status']} — {r['name']}")
        if r["counterexample"] is not None:
            print(f"     Model: {json.dumps(r['counterexample'], ensure_ascii=False)}")
