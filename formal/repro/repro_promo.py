"""Empirical reproduction for Domain F partner accounting (F2 & F3).

Loads read-only scripts from C:/Users/Administrator/ai-relay/research/live/openprice-partner/
without modifying anything under research/, and verifies:
  - F2: Telescoping gift deduction conservation across 3 months including a refund month.
  - F3: Confirmed Counterexample — monthly.py's `max(0, eligible // 10)` overpays partner
        when a refund month produces `eligible < 0` because deficits are not carried forward,
        and `report.py`'s `commission_usd` diverges from `monthly.py`'s floored `payout_usd`.
"""

from __future__ import annotations

import importlib.util
from pathlib import Path
import sys

OPENPRICE_DIR = Path(r"C:\Users\Administrator\ai-relay\research\live\openprice-partner")


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def main() -> int:
    report = _load_module("openprice_report", OPENPRICE_DIR / "report.py")
    monthly = _load_module("openprice_monthly", OPENPRICE_DIR / "monthly.py")

    grant = 1_500_000  # $3 gift cap
    # User post-grant consumption across 3 months:
    #   Month 1 (2026-12): +$13 (6,500,000 quota) -> gift used = $3 (1,500,000), eligible = +$10 (5,000,000)
    #   Month 2 (2027-01): -$6 refund (-3,000,000 quota) -> cumulative post-grant = 3,500,000 >= 1,500,000,
    #                      gift_before = 1,500,000, gift_through = 1,500,000 -> gift_period = 0,
    #                      eligible = -$6 (-3,000,000)
    #   Month 3 (2027-02): +$10 (5,000,000 quota) -> gift_period = 0, eligible = +$10 (5,000,000)
    m1_payload = {
        "partner_count": 1,
        "rows": [{
            "granted_quota": str(grant),
            "period_quota": "6500000",
            "gift_before": "0",
            "gift_through": "6500000",
            "negative_logs": 0,
            "first_log": 1796054400,
        }],
    }
    m2_payload = {
        "partner_count": 1,
        "rows": [{
            "granted_quota": str(grant),
            "period_quota": "-3000000",
            "gift_before": "6500000",
            "gift_through": "3500000",
            "negative_logs": 1,
            "first_log": 1796054400,
        }],
    }
    m3_payload = {
        "partner_count": 1,
        "rows": [{
            "granted_quota": str(grant),
            "period_quota": "5000000",
            "gift_before": "3500000",
            "gift_through": "8500000",
            "negative_logs": 0,
            "first_log": 1796054400,
        }],
    }

    s1 = report.summarize("2026-12", m1_payload, history_complete=True)
    s2 = report.summarize("2027-01", m2_payload, history_complete=True)
    s3 = report.summarize("2027-02", m3_payload, history_complete=True)

    # Verify F2: Telescoping gift deduction conservation
    total_gift_used = s1["gift_used_quota"] + s2["gift_used_quota"] + s3["gift_used_quota"]
    assert total_gift_used == grant, f"F2 failed: {total_gift_used} != {grant}"
    total_eligible = s1["eligible_quota"] + s2["eligible_quota"] + s3["eligible_quota"]
    assert total_eligible == 7_000_000, f"expected lifetime eligible 7,000,000, got {total_eligible}"
    print(f"VERIFIED F2: cumulative gift_used_quota={total_gift_used} (== $3 cap), lifetime eligible={total_eligible} ($14.00)")

    # Reproduce F3: monthly.py commission_quota per month vs lifetime due
    p1 = monthly.commission_quota(s1)
    p2 = monthly.commission_quota(s2)
    p3 = monthly.commission_quota(s3)
    total_paid = p1 + p2 + p3
    lifetime_due = total_eligible // 10

    assert p1 == 500_000   # $1.00
    assert p2 == 0         # -$0.60 clamped to $0 without carry-forward!
    assert p3 == 500_000   # $1.00
    assert total_paid == 1_000_000       # $2.00 paid
    assert lifetime_due == 700_000       # $1.40 actually owed
    assert total_paid > lifetime_due
    print(
        f"CONFIRMED F3 COUNTEREXAMPLE (negative-month overpayment): "
        f"monthly payouts=[{p1}, {p2}, {p3}] -> total_paid={total_paid} ($2.00) "
        f"vs lifetime_due={lifetime_due} ($1.40) -> overpayment={total_paid - lifetime_due} ($0.60); "
        f"report.py m2 commission_usd={s2['commission_usd']} vs monthly.py m2 payout_quota={p2}"
    )

    # Also verify floor truncation divergence between report.py commission_usd and monthly.py payout_quota
    m_small = report.summarize("2026-12", {
        "partner_count": 1,
        "rows": [{
            "granted_quota": "0",
            "period_quota": "9",
            "gift_before": "0",
            "gift_through": "9",
            "negative_logs": 0,
            "first_log": 1796054400,
        }],
    }, history_complete=True)
    p_small = monthly.commission_quota(m_small)
    assert m_small["commission_usd"] == "0.0000018" and p_small == 0
    print(
        f"CONFIRMED F3 SECONDARY (rounding divergence): eligible=9 -> "
        f"report.py commission_usd={m_small['commission_usd']} vs monthly.py payout_quota={p_small}"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
