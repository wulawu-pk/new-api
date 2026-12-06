"""Unified runner for all 6 formal invariant domains (A-F) using Z3."""

from __future__ import annotations

import json
import os
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import domain_a_billing
import domain_b_topup
import domain_c_concurrency
import domain_d_sanitize
import domain_e_stop
import domain_f_promo

MODULES = [
    ("A", "计费与额度算术", domain_a_billing),
    ("B", "加密按币充值与订单状态机", domain_b_topup),
    ("C", "Token与Channel并发控制与权限边界", domain_c_concurrency),
    ("D", "协议净化与防泄露边界", domain_d_sanitize),
    ("E", "流式停止词状态机", domain_e_stop),
    ("F", "推广活动/合作方返佣与缓存命中率边界", domain_f_promo),
]


def run_all() -> list[dict]:
    all_results: list[dict] = []
    for code, title, mod in MODULES:
        t0 = time.perf_counter()
        rows = mod.run()
        elapsed = time.perf_counter() - t0
        proved = sum(1 for r in rows if "PROVED" in r.get("status", ""))
        sat = sum(1 for r in rows if "COUNTEREXAMPLE" in r.get("status", ""))
        print(
            f"[Domain {code}] {title}: {len(rows)} invariants "
            f"(PROVED={proved}, COUNTEREXAMPLE={sat}) [{elapsed:.2f}s]"
        )
        for r in rows:
            rid = r.get("id", "?")
            status = r.get("status", "?")
            cls = r.get("classification")
            suffix = f" ({cls})" if cls else ""
            print(f"  - {rid:4s} | {status:20s}{suffix} | {r.get('name', '')}")
            all_results.append(r)
    return all_results


def main() -> int:
    results = run_all()
    total = len(results)
    proved = sum(1 for r in results if "PROVED" in r.get("status", ""))
    sat = sum(1 for r in results if "COUNTEREXAMPLE" in r.get("status", ""))
    print("-" * 72)
    print(f"SUMMARY: TOTAL={total}  PROVED(UNSAT)={proved}  COUNTEREXAMPLE(SAT)={sat}")
    if "--json" in sys.argv:
        print(json.dumps(results, ensure_ascii=False, indent=2, default=str))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
