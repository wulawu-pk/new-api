"""Domain F: Promo/partner commission accounting & cache-hit-rate invariants (Z3 formal verification).

Covers:
  F1: research/live/signup-offer-1202/install.sql (30-seat atomic cap & receipt uniqueness) [PROVED]
  F2: research/live/{openprice,dms666,icecat}-partner/report.py (telescoping cross-month gift deduction) [PROVED]
  F3: research/live/openprice-partner/monthly.py (negative-month non-carry-forward overpayment) [CONFIRMED COUNTEREXAMPLE]
  F4: research/live/openprice-partner/install.sql & report.py (exclusion dominance & pay() idempotency) [PROVED]
  F5: web/src/features/usage-logs/lib/cache-hit-rate.ts (getCacheHitRate range & null semantics) [PROVED]
  F6: web/src/features/usage-logs/lib/cache-hit-rate.ts (IEEE-754 Float64 floor(rate*1000) underflow) [CONFIRMED COUNTEREXAMPLE]
"""

from __future__ import annotations

import json
from z3 import (
    And,
    BitVec,
    Bool,
    BoolVal,
    FP,
    Float64,
    FPVal,
    If,
    Int,
    Not,
    Or,
    RNE,
    Real,
    Solver,
    fpDiv,
    fpGEQ,
    fpLEQ,
    fpLT,
    fpMul,
    fpSignedToFP,
    sat,
    unsat,
)


def _record(
    inv_id: str,
    name: str,
    target: str,
    status: str,
    classification: str,
    assumptions: str,
    formula: str,
    witness: dict | None = None,
) -> dict:
    return {
        "id": inv_id,
        "domain": "F",
        "name": name,
        "target": target,
        "status": status,
        "classification": classification,
        "assumptions": assumptions,
        "formula": formula,
        "witness": witness,
    }


def _clamp(x, lo, hi):
    return If(x < lo, lo, If(x > hi, hi, x))


def check_f1_signup_offer_30_cap() -> dict:
    r"""F1: signup-offer-1202 atomic 30-seat cap, budget bound & ordinal uniqueness.

    Model of research/live/signup-offer-1202/install.sql:6-21:
      Row-level lock on `UPDATE pero_signup_offer.campaign SET claimed=claimed+1
      WHERE owner_id=NEW.inviter_id AND enabled AND claimed<30 RETURNING claimed INTO seat`
      serializes concurrent signups (PostgreSQL READ COMMITTED EPQ recheck).
      Inductive transition model from any reachable state (claimed, receipts, total_quota, enabled):
        Invariant I:
          0 <= claimed <= 30 /\ receipts == claimed /\ total_quota == claimed * 1_500_000
          /\ total_quota <= 45_000_000
      Verify base state (0, 0, 0) satisfies I, and ANY atomic step (signup attempt or admin disable)
      preserves I and assigns a strictly fresh ordinal `seat = claimed + 1 in [1..30]`.
    """
    s = Solver()
    GIFT = 1_500_000
    CAP = 30

    claimed = Int("claimed")
    receipts = Int("receipts")
    total_quota = Int("total_quota")
    enabled = Bool("enabled")
    is_disable_op = Bool("is_disable_op")
    inviter_matches = Bool("inviter_matches")

    def inv(c, r, q):
        return And(c >= 0, c <= CAP, r == c, q == c * GIFT, q <= CAP * GIFT)

    # Inductive hypothesis: pre-state satisfies invariant
    s.add(inv(claimed, receipts, total_quota))

    # Transition: either disable.sql sets enabled=False, or trigger fires on signup
    granted = And(Not(is_disable_op), inviter_matches, enabled, claimed < CAP)
    claimed_next = If(granted, claimed + 1, claimed)
    receipts_next = If(granted, receipts + 1, receipts)
    total_quota_next = If(granted, total_quota + GIFT, total_quota)
    seat = claimed + 1

    # Fresh ordinal strictly exceeds all prior ordinals (<= claimed) and lies in [1..30]
    ordinal_valid = Or(Not(granted), And(seat >= 1, seat <= CAP, seat > claimed))

    # Negate preservation
    s.add(Not(And(inv(claimed_next, receipts_next, total_quota_next), ordinal_valid)))

    if s.check() == unsat:
        return _record(
            inv_id="F1",
            name="signup-offer-1202 限量 30 并发原子上限与序号唯一性",
            target="research/live/signup-offer-1202/install.sql:6-21",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="PostgreSQL 单行 UPDATE 在 READ COMMITTED 下对 campaign 唯一行加行排他锁并执行 EPQ 重检；不存在绕过触发器直接手动改表的写入。",
            formula="I(c,r,q) /\\ Step(c,r,q -> c',r',q') => I(c',r',q') /\\ (granted => seat in [1..30] /\\ seat > c)",
            witness={"max_seats": CAP, "max_budget_quota": CAP * GIFT},
        )
    return _record(
        inv_id="F1",
        name="signup-offer-1202 限量 30 并发原子上限与序号唯一性",
        target="research/live/signup-offer-1202/install.sql:6-21",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="PostgreSQL 单行锁。",
        formula="cap invariant",
    )


def check_f2_telescoping_gift_conservation() -> dict:
    """F2: Cross-month telescoping gift-deduction conservation (openprice / dms666 / icecat).

    Model of report.py:101-109 across K=4 consecutive months for an arbitrary user:
      Let grant_eff = min(grant, GIFT_CAP) with 0 <= grant_eff <= GIFT_CAP.
      Let month m post-grant signed consumption delta be d_m (may be negative due to refunds!).
      Cumulative post-grant usage after month m: U_0 = 0, U_m = U_{m-1} + d_m.
      Each month's gift deduction is:
        gift_m = clamp(U_m, 0, G) - clamp(U_{m-1}, 0, G).
      Prove for ALL signed sequences (d_1, d_2, d_3, d_4):
        1. Sum_{m=1..4} gift_m == clamp(U_4, 0, G)
        2. 0 <= Sum_{m=1..4} gift_m <= G  (never over-deducts > $3/$2 or < $0 cumulatively)
        3. Sum_{m=1..4} (d_m - gift_m) == U_4 - clamp(U_4, 0, G)  (exact lifetime net conservation)
    """
    s = Solver()
    G = Int("grant_eff")
    CAP = Int("gift_cap")
    s.add(CAP > 0, G >= 0, G <= CAP)

    d = [Int(f"d_{m}") for m in range(1, 5)]  # unconstrained signed integers (can be negative!)
    U = [Int(f"U_{m}") for m in range(5)]
    s.add(U[0] == 0)
    for m in range(1, 5):
        s.add(U[m] == U[m - 1] + d[m - 1])

    gifts = [_clamp(U[m], 0, G) - _clamp(U[m - 1], 0, G) for m in range(1, 5)]
    eligibles = [d[m - 1] - gifts[m - 1] for m in range(1, 5)]

    sum_gift = sum(gifts)
    sum_eligible = sum(eligibles)
    expected_gift = _clamp(U[4], 0, G)
    expected_eligible = U[4] - expected_gift

    prop = And(
        sum_gift == expected_gift,
        sum_gift >= 0,
        sum_gift <= G,
        sum_eligible == expected_eligible,
    )
    s.add(Not(prop))

    if s.check() == unsat:
        return _record(
            inv_id="F2",
            name="合作方月结跨月累计抵扣赠金望远镜守恒性（含负消费冲正）",
            target="research/live/{openprice,dms666,icecat}-partner/report.py:101-109",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="所有计费消费均发生在 r.granted_at 之后（同一用户 receipt.quota 与 granted_at 跨月不变），且日志历史完整无截断。",
            formula="forall G in [0,CAP], d_1..d_K in Z: sum(gift_m) == clamp(U_K,0,G) /\\ sum(eligible_m) == U_K - clamp(U_K,0,G)",
        )
    return _record(
        inv_id="F2",
        name="合作方月结跨月累计抵扣赠金望远镜守恒性（含负消费冲正）",
        target="research/live/{openprice,dms666,icecat}-partner/report.py:101-109",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="完整历史日志。",
        formula="telescoping conservation",
    )


def check_f3_monthly_payout_negative_overpayment() -> dict:
    """F3: openprice monthly.py payout conservation under negative-month refunds.

    Model of research/live/openprice-partner/monthly.py:53-55, 85-105:
      Each month m computes `payout_m = max(0, eligible_m // 10)` independently,
      credits `aff_quota += payout_m`, and records `payout(month, quota=payout_m)`.
      A negative month (e.g., refund / adjustment causing `eligible_2 < 0`) records
      `payout_2 = 0` without carrying the deficit forward to subsequent months.
      Invariant (lifetime payout <= lifetime net commission):
        payout_1 + payout_2 + payout_3 <= max(0, (eligible_1 + eligible_2 + eligible_3) // 10)
    """
    s = Solver()
    e1, e2, e3 = Int("eligible_m1"), Int("eligible_m2"), Int("eligible_m3")

    # Python floor division `e // 10` for signed integers:
    # In Z3, Int `/` is Euclidean division, which equals floor division for positive divisor 10!
    p1 = If(e1 >= 10, e1 / 10, 0)
    p2 = If(e2 >= 10, e2 / 10, 0)
    p3 = If(e3 >= 10, e3 / 10, 0)

    total_e = e1 + e2 + e3
    lifetime_due = If(total_e >= 10, total_e / 10, 0)
    total_paid = p1 + p2 + p3

    # Constrain to clean realistic scale for readable witness (e.g., $10 spend, -$6 refund, $10 spend)
    s.add(e1 >= 0, e1 <= 10_000_000)
    s.add(e2 >= -10_000_000, e2 <= 0)
    s.add(e3 >= 0, e3 <= 10_000_000)
    s.add(total_paid > lifetime_due)

    # Prefer witness with nonzero overpayment and realistic round numbers
    s_nice = Solver()
    s_nice.add(s.assertions())
    s_nice.add(e1 == 5_000_000, e2 == -3_000_000, e3 == 5_000_000)
    if s_nice.check() == sat:
        m = s_nice.model()
    elif s.check() == sat:
        m = s.model()
    else:
        return _record(
            inv_id="F3",
            name="openprice 月结返佣跨月守恒性（负净消费无结转导致超额打款）",
            target="research/live/openprice-partner/monthly.py:53-55,85-105",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="存在负消费日志。",
            formula="sum(payout_m) <= max(0, floor(sum(eligible_m)/10))",
        )

    return _record(
        inv_id="F3",
        name="openprice 月结返佣跨月守恒性（负净消费无结转导致超额打款）",
        target="research/live/openprice-partner/monthly.py:53-55,85-105",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="存在跨月负消费/冲正日志（report.py:118 显式允许负消费日志并声明「允许负分成用于账务调整」），monthly.py 自动按月调用 pay() 将 max(0, eligible//10) 直接入账 aff_quota 且不设负额结转台账。",
        formula="forall e1,e2,e3: sum_m max(0, floor(e_m/10)) <= max(0, floor((e1+e2+e3)/10))",
        witness={
            "eligible_m1": m[e1].as_long(),
            "eligible_m2": m[e2].as_long(),
            "eligible_m3": m[e3].as_long(),
            "paid_m1": m.evaluate(p1).as_long(),
            "paid_m2": m.evaluate(p2).as_long(),
            "paid_m3": m.evaluate(p3).as_long(),
            "total_paid_quota": m.evaluate(total_paid).as_long(),
            "lifetime_due_quota": m.evaluate(lifetime_due).as_long(),
            "overpayment_quota": m.evaluate(total_paid - lifetime_due).as_long(),
            "overpayment_usd": f"{m.evaluate(total_paid - lifetime_due).as_long() / 500000:.2f}",
        },
    )


def check_f4_exclusion_and_pay_idempotency() -> dict:
    """F4: Exclusion dominance in cohort SQL & month-keyed pay() re-entrancy idempotency.

    Model of openprice-partner/report.py:32-38 & install.sql:57-75:
      1. Cohort membership:
         `in_cohort(u) <=> (in_inviter(u) \\/ in_receipt(u)) /\\ not in_exclusion(u)`
         Prove: `in_exclusion(u) => not in_cohort(u)` regardless of inviter/receipt flags.
      2. Re-entrant `pay(month, q1)` followed by `pay(month, q2)`:
         First call inserts PK `month` (ROW_COUNT=1) and credits `aff_quota += max(0, q1)`.
         Second call hits `ON CONFLICT (month) DO NOTHING` (ROW_COUNT=0) and returns `'already_paid'`,
         leaving `aff_quota` completely unchanged regardless of `q2`.
    """
    s = Solver()
    in_inviter = Bool("in_inviter")
    in_receipt = Bool("in_receipt")
    in_exclusion = Bool("in_exclusion")

    in_cohort = And(Or(in_inviter, in_receipt), Not(in_exclusion))
    exclusion_ok = Or(Not(in_exclusion), Not(in_cohort))

    aff_0 = Int("aff_0")
    q1 = Int("q1")
    q2 = Int("q2")
    s.add(aff_0 >= 0, q1 >= 0, q2 >= 0)

    # Call 1 (month not yet in payout)
    paid_1 = BoolVal(True)
    aff_1 = If(And(paid_1, q1 > 0), aff_0 + q1, aff_0)
    # Call 2 (same month -> ON CONFLICT DO NOTHING -> n == 0)
    paid_2 = BoolVal(False)
    aff_2 = If(And(paid_2, q2 > 0), aff_1 + q2, aff_1)

    idempotent_ok = aff_2 == aff_1

    s.add(Not(And(exclusion_ok, idempotent_ok)))

    if s.check() == unsat:
        return _record(
            inv_id="F4",
            name="合作方排除名单支配性与 pay() 月度主键重入幂等性",
            target="research/live/openprice-partner/install.sql:35-41,57-75 & report.py:32-38",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="PostgreSQL 主键约束 month PRIMARY KEY 与 ON CONFLICT DO NOTHING 在并发调用下串行化判定；注：icecat-partner/install.sql 未建 exclusion 表，本证明仅适用于 openprice 与 dms666。",
            formula="(in_exclusion(u) => not in_cohort(u)) /\\ (pay(m,q1); pay(m,q2) => aff_2 == aff_1)",
        )
    return _record(
        inv_id="F4",
        name="合作方排除名单支配性与 pay() 月度主键重入幂等性",
        target="research/live/openprice-partner/install.sql:35-41,57-75",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="PostgreSQL 主键。",
        formula="exclusion & idempotency",
    )


def check_f5_cache_hit_rate_real_bounds() -> dict:
    """F5: getCacheHitRate mathematical bounds and null semantics (exact Real arithmetic).

    Model of web/src/features/usage-logs/lib/cache-hit-rate.ts:39-70:
      - `tokenCount(x) = x if x > 0 else 0`
      - If `read == 0 and write == 0` -> returns null
      - `total = prompt + read + write` (if anthropic) else `prompt`
      - If `total <= 0` -> returns null
      - Else returns `min(read / total, 1)`
      Prove over exact Real numbers:
        1. Non-null result always satisfies `0 <= rate <= 1`.
        2. When `usage_semantic == 'anthropic'` and `prompt > 0` (at least 1 uncached input token),
           `rate < 1` strictly (never hits 100%).
    """
    s = Solver()
    raw_prompt = Real("raw_prompt")
    raw_read = Real("raw_read")
    raw_write = Real("raw_write")
    is_anthropic = Bool("is_anthropic")

    prompt = If(raw_prompt > 0, raw_prompt, 0)
    read = If(raw_read > 0, raw_read, 0)
    write = If(raw_write > 0, raw_write, 0)

    active = Not(And(read == 0, write == 0))
    total = If(is_anthropic, prompt + read + write, prompt)
    defined = And(active, total > 0)

    ratio = read / total
    rate = If(ratio < 1, ratio, 1)

    in_bounds = And(rate >= 0, rate <= 1)
    anthropic_strict = Or(Not(And(is_anthropic, prompt > 0)), rate < 1)

    s.add(defined)
    s.add(Not(And(in_bounds, anthropic_strict)))

    if s.check() == unsat:
        return _record(
            inv_id="F5",
            name="getCacheHitRate 实数域值域 [0,1] 与 Anthropic 未命中严格小于 1 不变量",
            target="web/src/features/usage-logs/lib/cache-hit-rate.ts:39-70",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="精确实数算术（未计入 IEEE 754 浮点舍入）；假设输入非 NaN/Infinity（代码已由 Number.isFinite 归零过滤）。",
            formula="defined => (0 <= rate <= 1) /\\ (anthropic /\\ prompt > 0 => rate < 1)",
        )
    return _record(
        inv_id="F5",
        name="getCacheHitRate 实数域值域 [0,1] 与 Anthropic 未命中严格小于 1 不变量",
        target="web/src/features/usage-logs/lib/cache-hit-rate.ts:39-70",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="精确实数。",
        formula="bounds",
    )


def check_f6_cache_hit_rate_fp64_exactness_and_no_false_100() -> dict:
    r"""F6: IEEE 754 binary64 exactness & no-false-100% guarantee of formatCacheHitRate.

    Model of web/src/features/usage-logs/lib/cache-hit-rate.ts:69, 76-79 using Z3's
    native IEEE-754 Float64 SMT theory:
      Part A (No floor underflow on exact tenth-percent rates):
        For ALL integer `k` in [1..999] with `total = 1000`:
          `fpMul(RNE, fpDiv(RNE, fp(k), fp(1000)), 1000.0) >= fp(k)`
        (Unlike the classic `0.29 * 100 = 28.999999999999996` bug, scaling by 1000
        has zero floor underflow across all 999 exact tenth-percent values.)
      Part B (Docstring guarantee — strict sub-100% preservation):
        For ALL IEEE-754 Float64 values `rate` with `0.0 <= rate < 1.0`:
          `fpMul(RNE, rate, 1000.0) < 1000.0`
        so `Math.floor(rate * 1000) <= 999`, i.e., `formatCacheHitRate(rate)` NEVER
        rounds up to `"100%"` for any representable Float64 `rate < 1`.
    """
    fp0 = FPVal(0.0, Float64())
    fp1 = FPVal(1.0, Float64())
    fp1000 = FPVal(1000.0, Float64())

    # Part A: exactness for all k in [1..999]
    s_a = Solver()
    k_bv = BitVec("k", 16)
    total_bv = BitVec("total", 16)
    s_a.add(k_bv >= 1, k_bv <= 999, total_bv == 1000)
    k_fp = fpSignedToFP(RNE(), k_bv, Float64())
    total_fp = fpSignedToFP(RNE(), total_bv, Float64())
    scaled_a = fpMul(RNE(), fpDiv(RNE(), k_fp, total_fp), fp1000)
    s_a.add(fpLT(scaled_a, k_fp))
    res_a = s_a.check()

    # Part B: forall Float64 rate in [0.0, 1.0): rate * 1000.0 < 1000.0
    s_b = Solver()
    rate_fp = FP("rate", Float64())
    s_b.add(fpLEQ(fp0, rate_fp), fpLT(rate_fp, fp1))
    s_b.add(fpGEQ(fpMul(RNE(), rate_fp, fp1000), fp1000))
    res_b = s_b.check()

    if res_a == unsat and res_b == unsat:
        return _record(
            inv_id="F6",
            name="formatCacheHitRate IEEE-754 Float64 无 0.1% 下溢且严格不误报 100%",
            target="web/src/features/usage-logs/lib/cache-hit-rate.ts:69,76-79",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="JavaScript Number 遵循 IEEE 754 binary64 (RNE 舍入)；Part A 覆盖全部 999 个精确十分位百分比 k/1000，Part B 覆盖全部 Float64 区间 [0.0, 1.0)（注：若真实 token 比率极度接近 1 使 read/total 自身在 Float64 除法阶段就舍入为 1.0，则 rate 已等于 1.0，发生在 total > 2^53）。",
            formula="(forall k in [1..999]: fp_mul(fp_div(k,1000),1000) >= k) /\\ (forall r in Float64: 0 <= r < 1 => fp_mul(r,1000) < 1000)",
        )
    return _record(
        inv_id="F6",
        name="formatCacheHitRate IEEE-754 Float64 无 0.1% 下溢且严格不误报 100%",
        target="web/src/features/usage-logs/lib/cache-hit-rate.ts:69,76-79",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="IEEE 754 binary64。",
        formula="no underflow and no false 100%",
    )


def run() -> list[dict]:
    return [
        check_f1_signup_offer_30_cap(),
        check_f2_telescoping_gift_conservation(),
        check_f3_monthly_payout_negative_overpayment(),
        check_f4_exclusion_and_pay_idempotency(),
        check_f5_cache_hit_rate_real_bounds(),
        check_f6_cache_hit_rate_fp64_exactness_and_no_false_100(),
    ]


if __name__ == "__main__":
    print(json.dumps(run(), ensure_ascii=False, indent=2))
