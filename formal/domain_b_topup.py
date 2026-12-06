"""Domain B: Crypto Coin-Priced Top-Up & Order State Machine — Formal Invariants via Z3.

Targets:
  - controller/topup_crypto_usd.go (quoteCryptoUsdTopup, requestCryptoUsdEpay)
  - model/topup.go (RechargeEpay, ManualCompleteTopUp, ExpireStaleEpayTopUps, RechargeCreem)
  - service/topup_expire.go (expireStaleEpayTopUps)
  - controller/topup.go (getPayMoney, RequestEpay in QuotaDisplayTypeTokens)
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
    return {d.name(): str(m[d]) for d in m.decls()}


def _floor_int(x, name: str):
    """Exact SMT encoding of floor(x) -> Int k such that k <= x < k + 1."""
    k = Int(name)
    return k, And(ToReal(k) <= x, x < ToReal(k) + 1)


def check_b1_crypto_topup_split_arbitrage() -> dict:
    """B1: Coin-priced crypto top-up order-splitting anti-arbitrage & rounding bound.

    Model assumptions:
      - quoteCryptoUsdTopup (controller/topup_crypto_usd.go:218-222):
        credit(n) = floor(n * rate / (price * group_ratio) * QuotaPerUnit)
      - Same live rate (rate in [3.0, 15.0]), price > 0, group_ratio > 0, QuotaPerUnit = 500000.
      - n1 >= 1, n2 >= 1 whole coins.
    Invariant:
      - Splitting an order of (n1 + n2) coins into two orders n1 and n2 NEVER yields
        strictly more quota: credit(n1) + credit(n2) <= credit(n1 + n2).
      - Per-order rounding loss is strictly in [0, 1) quota unit.
    """
    s = Solver()
    n1, n2 = Int("n1"), Int("n2")
    rate = Real("rate")
    denom = Real("price_x_group_ratio")  # price * group_ratio > 0
    qpu = RealVal("500000")

    s.add(n1 >= 1, n2 >= 1)
    s.add(rate >= RealVal("3.0"), rate <= RealVal("15.0"))
    s.add(denom > 0)

    exact1 = ToReal(n1) * rate * qpu / denom
    exact2 = ToReal(n2) * rate * qpu / denom
    exact_sum = ToReal(n1 + n2) * rate * qpu / denom

    c1, cond1 = _floor_int(exact1, "credit_n1")
    c2, cond2 = _floor_int(exact2, "credit_n2")
    cs, conds = _floor_int(exact_sum, "credit_sum")
    s.add(cond1, cond2, conds)

    inv = And(
        c1 + c2 <= cs,
        exact1 - ToReal(c1) >= 0,
        exact1 - ToReal(c1) < 1,
        exact_sum - ToReal(cs) >= 0,
        exact_sum - ToReal(cs) < 1,
    )
    s.add(Not(inv))
    res = s.check()
    return {
        "id": "B1",
        "domain": "B",
        "name": "Crypto coin-priced top-up split anti-arbitrage & <1 quota floor dust",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": ["controller/topup_crypto_usd.go:203-228"],
        "assumptions": "Fixed rate in [3,15], price*group_ratio > 0, QuotaPerUnit=500000, exact decimal arithmetic.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_b2_epay_state_machine_at_most_once() -> dict:
    """B2: Epay order state machine at-most-once credit & absorbing Success under BMC.

    Model assumptions:
      - Bounded model check over K=5 arbitrary atomic transitions serialized by row-level
        `SELECT ... FOR UPDATE` (model/topup.go:227, 263, 542) and conditional UPDATE
        `WHERE status = 'pending'` (model/topup.go:210).
      - States: 0=Pending, 1=Expired, 2=Success, 3=Failed.
      - Actions at each step:
        0 = RechargeEpay (Pending|Expired -> Success, credits+=1; Success -> no-op; Failed -> err)
        1 = ManualCompleteTopUp (Pending|Expired -> Success, credits+=1; Success -> no-op; Failed -> err)
        2 = ExpireStaleEpayTopUps (Pending -> Expired; others -> unchanged)
        3 = UpdatePendingTopUpStatus(Failed) (Pending -> Failed; others -> err)
    Invariant:
      - For all interleavings of length <= 5:
        (1) total credits <= 1 (no double-spend);
        (2) status == Success => credits == 1 and stays Success forever;
        (3) status == Failed => credits == 0 and stays Failed forever.
    """
    K = 5
    PENDING, EXPIRED, SUCCESS, FAILED = 0, 1, 2, 3
    s = Solver()

    st = [Int(f"st_{t}") for t in range(K + 1)]
    cr = [Int(f"cr_{t}") for t in range(K + 1)]
    act = [Int(f"act_{t}") for t in range(K)]

    s.add(st[0] == PENDING, cr[0] == 0)

    for t in range(K):
        a = act[t]
        s.add(a >= 0, a <= 3)
        cur_s, cur_c = st[t], cr[t]
        nxt_s, nxt_c = st[t + 1], cr[t + 1]

        # Action 0 (RechargeEpay) or Action 1 (ManualCompleteTopUp on epay)
        do_credit = And(Or(a == 0, a == 1), Or(cur_s == PENDING, cur_s == EXPIRED))
        # Action 2 (ExpireStaleEpayTopUps)
        do_expire = And(a == 2, cur_s == PENDING)
        # Action 3 (UpdatePendingTopUpStatus -> Failed)
        do_fail = And(a == 3, cur_s == PENDING)

        s.add(
            nxt_s == If(do_credit, SUCCESS, If(do_expire, EXPIRED, If(do_fail, FAILED, cur_s))),
            nxt_c == If(do_credit, cur_c + 1, cur_c),
        )

    invs = []
    for t in range(K + 1):
        invs.append(cr[t] <= 1)
        invs.append(If(st[t] == SUCCESS, cr[t] == 1, cr[t] == 0))
    for t in range(K):
        invs.append(Or(st[t] != SUCCESS, st[t + 1] == SUCCESS))
        invs.append(Or(st[t] != FAILED, st[t + 1] == FAILED))

    s.add(Not(And(*invs)))
    res = s.check()
    return {
        "id": "B2",
        "domain": "B",
        "name": "Epay state machine at-most-once credit & absorbing terminal states (K=5 BMC)",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "model/topup.go:208-240",
            "model/topup.go:250-308",
            "model/topup.go:524-597",
            "service/topup_expire.go:31-42",
        ],
        "assumptions": "DB row-level FOR UPDATE serializes RechargeEpay/ManualComplete/UpdatePending; ExpireStale filters status='pending'; K=5 steps.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_b3_manual_complete_provider_quota_parity() -> dict:
    """B3: ManualCompleteTopUp vs provider Recharge* quota-calculation parity.

    Model assumptions:
      - Providers: 0=epay_fiat, 1=epay_crypto, 2=stripe, 3=creem, 4=waffo.
      - Each provider creates a Pending TopUp with (amount, money, credit_quota) matching
        controller/topup*.go and credits via its Recharge* function in model/topup.go:
          * epay_fiat:   amount=dollars, credit_quota=0 -> RechargeEpay credits amount * 500000
          * epay_crypto: credit_quota=Q>0               -> RechargeEpay credits Q
          * stripe:      money=dollars                  -> Recharge credits money * 500000
          * creem:       amount=quota (NOT dollars!), credit_quota=0 -> RechargeCreem credits amount
          * waffo:       amount=dollars, credit_quota=0 -> RechargeWaffo credits amount * 500000
      - ManualCompleteTopUp (model/topup.go:560-566) ONLY branches on PaymentProviderStripe;
        all other providers call topUp.epayCreditQuota() (CreditQuota if >0 else Amount * 500000).
    Invariant:
      - For every provider and valid order, manual_credit == webhook_credit.
    """
    s = Solver()
    EPAY_FIAT, EPAY_CRYPTO, STRIPE, CREEM, WAFFO = 0, 1, 2, 3, 4
    QPU = 500_000

    provider = Int("provider")
    amount = Int("amount")
    money = Int("money")
    credit_quota = Int("credit_quota")

    s.add(provider >= 0, provider <= 4)
    # Realistic order shapes per provider
    s.add(
        If(
            provider == EPAY_FIAT,
            And(amount >= 1, amount <= 1000, money == amount, credit_quota == 0),
            If(
                provider == EPAY_CRYPTO,
                And(amount >= 1, amount <= 1000, money >= 1, credit_quota >= 1, credit_quota <= 10_000_000),
                If(
                    provider == STRIPE,
                    And(amount >= 1, amount <= 1000, money >= 1, money <= 1000, credit_quota == 0),
                    If(
                        provider == CREEM,
                        # controller/topup_creem.go:119 sets Amount = selectedProduct.Quota (e.g. 500000 for $1)
                        And(amount >= QPU, amount <= 10 * QPU, money >= 1, money <= 10, credit_quota == 0),
                        # WAFFO
                        And(amount >= 1, amount <= 1000, money == amount, credit_quota == 0),
                    ),
                ),
            ),
        )
    )

    # Provider webhook credit (model/topup.go:64-71, 344-346, 633, 701-703)
    webhook_credit = If(
        provider == STRIPE,
        money * QPU,
        If(
            provider == CREEM,
            amount,
            If(credit_quota > 0, credit_quota, amount * QPU),
        ),
    )

    # ManualCompleteTopUp credit (model/topup.go:560-566)
    manual_credit = If(
        provider == STRIPE,
        money * QPU,
        If(credit_quota > 0, credit_quota, amount * QPU),
    )

    # Negate parity invariant
    s.add(manual_credit != webhook_credit)
    res = s.check()
    return {
        "id": "B3",
        "domain": "B",
        "name": "ManualCompleteTopUp vs provider Recharge* quota-calculation parity",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "model/topup.go:560-566",
            "model/topup.go:632-636",
            "controller/topup_creem.go:117-126",
        ],
        "assumptions": "Models all 5 TopUp providers with exact field semantics from controller/topup*.go and model/topup.go.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_b4_manual_complete_idempotent_no_phantom_log() -> dict:
    """B4: ManualCompleteTopUp idempotent retry produces zero phantom logs / cache writes.

    Model assumptions:
      - Models model/topup.go:534-596: local vars (userId, quotaToAdd) start at 0;
        if topUp.Status == TopUpStatusSuccess, tx returns nil early (line 548) without
        setting an alreadyDone guard; post-tx lines 594-595 unconditionally call
        syncCreditUserQuotaCache(userId, quotaToAdd) and RecordTopupLog(userId, ...).
    Invariant:
      - Whenever an order is already Success before ManualCompleteTopUp runs,
        post-tx RecordTopupLog is NOT called (log_emitted == False).
    """
    s = Solver()
    PENDING, SUCCESS = 0, 1
    initial_status = Int("initial_status")
    order_user_id = Int("order_user_id")
    order_quota = Int("order_quota")

    s.add(Or(initial_status == PENDING, initial_status == SUCCESS))
    s.add(order_user_id >= 1, order_quota >= 1)

    tx_err = Bool("tx_err")
    s.add(tx_err == False)  # valid existing order

    # Values populated inside tx (lines 547-586)
    logged_user_id = If(initial_status == SUCCESS, 0, order_user_id)
    logged_quota = If(initial_status == SUCCESS, 0, order_quota)
    # Post-tx code (lines 589-596) only checks `if err != nil { return err }`, NO `alreadyDone` check!
    log_emitted = Not(tx_err)

    # Invariant: if initial_status == SUCCESS, no log should be emitted (and never for user_id=0)
    inv = Or(
        initial_status != SUCCESS,
        And(Not(log_emitted), logged_user_id != 0),
    )
    s.add(Not(inv))
    res = s.check()
    return {
        "id": "B4",
        "domain": "B",
        "name": "ManualCompleteTopUp idempotent call emits zero phantom logs",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": ["model/topup.go:534-596"],
        "assumptions": "Order exists and is already TopUpStatusSuccess; DB tx succeeds with early return nil.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_b5_tokens_display_epay_payment_credit_parity() -> dict:
    """B5: QuotaDisplayTypeTokens Epay payment amount vs credited quota proportionality.

    Model assumptions:
      - QuotaDisplayType == TOKENS, Price == 1.0, groupRatio == 1.0, discount == 1.0, QuotaPerUnit == 500000.
      - getPayMoney (controller/topup.go:158-186) charges exact `req_amount / 500000 * Price`
        (rounded to 2 decimal places when sent to epay gateway via FormatFloat(..., 'f', 2, 64)).
      - RequestEpay (controller/topup.go:357-361) truncates `stored_amount = floor(req_amount / 500000)`.
      - RechargeEpay credits `stored_amount * 500000`.
    Invariant:
      - Credited quota equals paid value in quota units (within 1 cent = 5000 quota rounding tolerance):
        |paid_money * 500000 - credited_quota| <= 5000.
    """
    s = Solver()
    QPU = 500_000
    req_amount = Int("req_amount")
    s.add(req_amount >= QPU, req_amount <= 10 * QPU)

    # Stored amount = floor(req_amount / QPU) (line 360: IntPart())
    stored_amount, cond_trunc = _floor_int(ToReal(req_amount) / RealVal(str(QPU)), "stored_amount")
    s.add(cond_trunc)

    # Exact payMoney (line 164, 183) with Price=1, groupRatio=1, discount=1
    pay_money = ToReal(req_amount) / RealVal(str(QPU))
    paid_quota_equiv = pay_money * RealVal(str(QPU))  # == req_amount
    credited_quota = ToReal(stored_amount * QPU)

    diff = paid_quota_equiv - credited_quota
    # Allow up to $0.01 (5000 quota) rounding tolerance
    s.add(diff > RealVal("5000"))
    res = s.check()
    return {
        "id": "B5",
        "domain": "B",
        "name": "QuotaDisplayTypeTokens Epay payment-vs-credit proportionality",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "controller/topup.go:158-186",
            "controller/topup.go:202-211",
            "controller/topup.go:356-365",
        ],
        "assumptions": "QuotaDisplayType=TOKENS, Price=1.0, groupRatio=1.0, discount=1.0, req_amount >= QuotaPerUnit.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def run() -> list[dict]:
    return [
        check_b1_crypto_topup_split_arbitrage(),
        check_b2_epay_state_machine_at_most_once(),
        check_b3_manual_complete_provider_quota_parity(),
        check_b4_manual_complete_idempotent_no_phantom_log(),
        check_b5_tokens_display_epay_payment_credit_parity(),
    ]


if __name__ == "__main__":
    results = run()
    for r in results:
        print(f"[{r['id']}] {r['status']} — {r['name']}")
        if r["counterexample"] is not None:
            print(f"     Model: {json.dumps(r['counterexample'], ensure_ascii=False)}")
