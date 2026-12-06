"""Domain C: Token & Channel Concurrency Control & Permission Boundaries — Formal Invariants via Z3.

Targets:
  - controller/token.go (requireTokenGroup, AddToken, UpdateToken, PatchToken, GetTokenUsage)
  - service/group.go (GetUserUsableGroups, IsUserSelectableGroup)
  - model/token.go (UpdateTokenColumns, TokenColumnExpectation)
  - model/channel.go (UpdateChannelStatus, UpdateChannelStatusManual, tryUpdateChannelStatus, saveStatusState)
  - controller/channel-test.go & service/channel.go (ShouldEnableChannel, EnableChannel)
  - controller/billing.go & router/dashboard.go (GetSubscription, GetUsage vs AllowUserQuotaQuery)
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
    Solver,
    sat,
    unsat,
)


def _model_dict(m) -> dict:
    return {d.name(): str(m[d]) for d in m.decls()}


def check_c1_no_default_group_invariant() -> dict:
    """C1: No-default-group token creation/update invariant.

    Model assumptions:
      - Models controller/token.go:148-168 (requireTokenGroup) and service/group.go:14-56.
      - Groups encoded as Int: 0="", 1="auto", 2="default", 3="vip", 4="fast".
      - Precondition: "default" has NO entry in GroupRatio (`has_ratio[2] == False`),
        matching peroai's no-default-group production configuration.
      - User's own group `user_group` may be "default" (DB default for legacy users).
      - `GetUserUsableGroups` only auto-adds `user_group` if `ContainsGroupRatio(user_group)` (line 39).
      - `IsUserSelectableGroup(u, g)` requires `g not in ("", "auto") && g in usable && has_ratio[g]`.
    Invariant:
      - No call passing `requireTokenGroup` can ever assign `token.Group == ""` or `token.Group == "default"`,
        and any non-auto accepted group must satisfy `has_ratio[g] == True`.
    """
    s = Solver()
    EMPTY, AUTO, DEFAULT, VIP, FAST = 0, 1, 2, 3, 4

    user_group = Int("user_group")
    req_group = Int("req_group")
    s.add(user_group >= DEFAULT, user_group <= FAST)
    s.add(req_group >= EMPTY, req_group <= FAST)

    # Configured GroupRatio and base UserUsableGroups maps
    has_ratio = [Bool(f"has_ratio_{g}") for g in range(5)]
    in_base_usable = [Bool(f"in_base_usable_{g}") for g in range(5)]

    # Production invariant precondition: "default" is NOT in GroupRatio; "" and "auto" never have ratios
    s.add(has_ratio[EMPTY] == False)
    s.add(has_ratio[AUTO] == False)
    s.add(has_ratio[DEFAULT] == False)

    def _idx(arr, idx):
        expr = arr[0]
        for i in range(1, len(arr)):
            expr = If(idx == i, arr[i], expr)
        return expr

    # GetUserUsableGroups(user_group) contains g iff in_base_usable[g] OR (g == user_group && has_ratio[user_group])
    in_usable = Or(_idx(in_base_usable, req_group), And(req_group == user_group, _idx(has_ratio, user_group)))
    # IsUserSelectableGroup(user_group, req_group)
    is_selectable = And(req_group != EMPTY, req_group != AUTO, in_usable, _idx(has_ratio, req_group))
    # requireTokenGroup(c, req_group) (controller/token.go:148-168)
    accepted = And(req_group != EMPTY, Or(req_group == AUTO, is_selectable))

    # Invariant: accepted => req_group != EMPTY && req_group != DEFAULT && (req_group == AUTO || has_ratio[req_group])
    inv = Or(
        Not(accepted),
        And(req_group != EMPTY, req_group != DEFAULT, Or(req_group == AUTO, _idx(has_ratio, req_group))),
    )
    s.add(Not(inv))
    res = s.check()
    return {
        "id": "C1",
        "domain": "C",
        "name": "No-default-group token creation/update invariant (requireTokenGroup)",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "controller/token.go:148-168",
            "service/group.go:14-56",
        ],
        "assumptions": "GroupRatio omits 'default'; covers AddToken, UpdateToken (non-statusOnly), and PatchToken(Group!=nil).",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_c2_patch_token_cross_field_non_interference() -> dict:
    """C2: PatchToken non-quota edit never overwrites concurrent token spend.

    Model assumptions:
      - Initial DB row: (name_0, quota_0, allow_query_0).
      - Editor reads row at t=0, prepares PATCH with ONLY `name = name_new`
        (`RemainQuota == nil`, `UnlimitedQuota == nil`, `AllowUserQuotaQuery == nil`).
      - Before PATCH executes SQL UPDATE, a concurrent relay request deducts `spend > 0`
        so DB row becomes `(name_0, quota_0 - spend, allow_query_0)` AND another editor
        flips `allow_query` to `allow_query_1`.
      - PatchToken (controller/token.go:832-876) only puts changed requested columns (`name`)
        into `columns` and executes `UPDATE tokens SET name = ? WHERE id = ? AND user_id = ?`.
    Invariant:
      - After PATCH completes, `db_quota_final == quota_0 - spend` AND `db_allow_query_final == allow_query_1`.
    """
    s = Solver()
    name_0, name_new = Int("name_0"), Int("name_new")
    quota_0, spend = Int("quota_0"), Int("spend")
    allow_0, allow_1 = Bool("allow_0"), Bool("allow_1")

    s.add(quota_0 >= 0, spend > 0)

    # Concurrent mutations landed between read and UPDATE
    db_quota_mid = quota_0 - spend
    db_allow_mid = allow_1

    # PatchToken computes columns dict only for fields where previous != token
    # Since RemainQuota, UnlimitedQuota, AllowUserQuotaQuery are nil in PATCH, they are NOT in columns
    col_name_written = name_0 != name_new
    col_quota_written = False
    col_allow_written = False

    db_name_final = If(col_name_written, name_new, name_0)
    db_quota_final = If(col_quota_written, quota_0, db_quota_mid)
    db_allow_final = If(col_allow_written, allow_0, db_allow_mid)

    inv = And(
        db_quota_final == quota_0 - spend,
        db_allow_final == allow_1,
        db_name_final == name_new,
    )
    s.add(Not(inv))
    res = s.check()
    return {
        "id": "C2",
        "domain": "C",
        "name": "PatchToken non-quota edit preserves concurrent spend and untouched fields",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "controller/token.go:751-878",
            "model/token.go:410-460",
        ],
        "assumptions": "PATCH body sets only Name (other pointer fields nil); UpdateTokenColumns updates only keys in columns map.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_c3_channel_manual_disable_vs_auto_recovery() -> dict:
    """C3: Manually disabled channel must never be overwritten by automatic failure or auto-recovery.

    Model assumptions:
      - Channel status values: 1=Enabled, 2=ManuallyDisabled, 3=AutoDisabled.
      - Models controller/channel-test.go:963-964 + service/channel.go:50-51, 89-99
        + model/channel.go:808-885 (tryUpdateChannelStatus & saveStatusState).
      - Interleaving:
        * t=0: Channel is AutoDisabled (3). Health-check worker loads snapshot `snap_status = 3`
               and runs upstream test.
        * t=1: Admin calls `UpdateChannelStatusManual(id, "", ManuallyDisabled, "manual")` -> DB becomes 2.
        * t=2: Health-check succeeds (`err == nil`). `ShouldEnableChannel(nil, snap_status)` sees
               `snap_status == 3` -> true! Calls `service.EnableChannel` -> `UpdateChannelStatus(id, "", 1, "")`.
        * Inside `tryUpdateChannelStatus(id, "", target=1, ...)`:
            - Guard at line 830 checks `target == AutoDisabled && db_status == ManuallyDisabled` ONLY.
            - Reads fresh `previous_status = db_status` (2) and updates `WHERE status = previous_status` -> 1!
    Invariant:
      - Once an admin sets DB status to `ManuallyDisabled` (2), no automatic status operation
        (neither `DisableChannel` with target=3 nor `EnableChannel` with target=1) may change DB status.
    """
    s = Solver()
    ENABLED, MANUAL_DISABLED, AUTO_DISABLED = 1, 2, 3

    snap_status = Int("snap_status")      # status read by health-check before test
    db_after_admin = Int("db_after_admin")
    auto_target = Int("auto_target")      # 1 (EnableChannel) or 3 (DisableChannel)

    s.add(snap_status == AUTO_DISABLED)
    s.add(db_after_admin == MANUAL_DISABLED)
    s.add(Or(auto_target == ENABLED, auto_target == AUTO_DISABLED))

    # ShouldEnableChannel (service/channel.go:89-100) checks stale snap_status
    auto_calls_update = If(auto_target == ENABLED, snap_status == AUTO_DISABLED, True)

    # tryUpdateChannelStatus (model/channel.go:825-875)
    # Line 830 guard ONLY blocks auto_target == AUTO_DISABLED when db == MANUAL_DISABLED!
    blocked_by_guard = And(auto_target == AUTO_DISABLED, db_after_admin == MANUAL_DISABLED)
    already_same = db_after_admin == auto_target

    # Line 842 reads previousStatus := channel.Status (= db_after_admin) from DB,
    # then line 863 CAS `WHERE id=? AND status=previousStatus` SUCCEEDS because no write intervened between 825 and 863!
    write_succeeds = And(auto_calls_update, Not(blocked_by_guard), Not(already_same))
    db_final = If(write_succeeds, auto_target, db_after_admin)

    # Invariant: manual disable must survive automatic update
    s.add(db_final != MANUAL_DISABLED)
    res = s.check()
    return {
        "id": "C3",
        "domain": "C",
        "name": "Manually disabled channel preserved under automatic failure & auto-recovery",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "model/channel.go:808-885",
            "service/channel.go:50-58",
            "service/channel.go:89-100",
            "controller/channel-test.go:963-966",
        ],
        "assumptions": "AutomaticEnableChannelEnabled=true; admin manually disables channel while auto-test of AutoDisabled channel is in flight.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_c4_token_quota_cas_aba_vulnerability() -> dict:
    """C4: Token quota CAS rejects stale edits after intervening spend + replenishment (ABA).

    Model assumptions:
      - Models controller/token.go:855-878 (PatchToken) and model/token.go:423-425 (UpdateTokenColumns).
      - Token state = (remain_quota, used_quota, unlimited_quota).
      - t=0: Editor opens form seeing (remain_0, used_0, unlimited=False), wants to set remain_new != remain_0.
      - t=1: Relay request spends `spend > 0` -> (remain_0 - spend, used_0 + spend).
      - t=2: Concurrent refund or second editor adds `replenish > 0` -> (remain_0 - spend + replenish, used_0 + spend).
      - t=3: Editor's PATCH executes CAS: `WHERE remain_quota = remain_0 AND unlimited_quota = False`
             (NO check on `used_quota` or monotonic version column).
    Invariant:
      - If any intervening spend (`spend > 0`) AND concurrent quota mutation (`replenish > 0`)
        occurred between editor read and PATCH commit, the CAS MUST reject (cas_ok == False).
    """
    s = Solver()
    remain_0, remain_new = Int("remain_0"), Int("remain_new")
    used_0 = Int("used_0")
    spend, replenish = Int("spend"), Int("replenish")

    s.add(remain_0 >= 100, remain_0 <= 10000)
    s.add(remain_new >= 0, remain_new <= 10000, remain_new != remain_0)
    s.add(used_0 >= 0)
    s.add(spend > 0, spend <= remain_0)
    s.add(replenish > 0, replenish <= 10000)

    # State after t=1 spend and t=2 concurrent replenishment
    remain_mid = remain_0 - spend + replenish
    used_mid = used_0 + spend

    # Actual SQL CAS in model/token.go:423-425 checks ONLY remain_quota & unlimited_quota
    cas_ok = remain_mid == remain_0

    # Invariant: since used_mid != used_0 (intervening spend + concurrent adjustment happened), CAS must reject
    s.add(And(used_mid != used_0, cas_ok))
    res = s.check()
    return {
        "id": "C4",
        "domain": "C",
        "name": "Token quota CAS rejects stale edit after ABA (spend + concurrent replenishment)",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "controller/token.go:617-633",
            "controller/token.go:855-878",
            "model/token.go:423-425",
        ],
        "assumptions": "TokenQuotaExpectation matches only (remain_quota, unlimited_quota) with no used_quota/version check.",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def check_c5_balance_query_switch_enforcement() -> dict:
    """C5: Token AllowUserQuotaQuery=false prevents account-level balance disclosure on all token endpoints.

    Model assumptions:
      - Token-authenticated endpoints returning quota info:
        * ep=0: GET /api/usage/token/ (controller/token.go:353-368) -> checks token.AllowUserQuotaQuery.
        * ep=1: GET /v1/dashboard/billing/subscription (controller/billing.go:11-69) -> checks ONLY
                common.DisplayTokenStatEnabled; when false, returns GetUserQuota + GetUserUsedQuota!
        * ep=2: GET /v1/dashboard/billing/usage (controller/billing.go:71-108) -> checks ONLY
                common.DisplayTokenStatEnabled; when false, returns GetUserUsedQuota!
    Invariant:
      - Whenever `allow_user_quota_query == False`, NO token-authenticated endpoint discloses
        the account owner's user-level quota (`discloses_user_quota == False`).
    """
    s = Solver()
    ep = Int("endpoint")  # 0=usage/token, 1=billing/subscription, 2=billing/usage
    allow_user_quota_query = Bool("allow_user_quota_query")
    display_token_stat_enabled = Bool("display_token_stat_enabled")

    s.add(ep >= 0, ep <= 2)
    s.add(allow_user_quota_query == False)

    discloses_user_quota = If(
        ep == 0,
        allow_user_quota_query,                 # controller/token.go:353 enforces switch
        Not(display_token_stat_enabled),        # controller/billing.go:17, 75 ignores AllowUserQuotaQuery!
    )

    s.add(discloses_user_quota == True)
    res = s.check()
    return {
        "id": "C5",
        "domain": "C",
        "name": "Token AllowUserQuotaQuery=false blocks user balance leak across all token endpoints",
        "status": "PROVED (UNSAT)" if res == unsat else "COUNTEREXAMPLE (SAT)",
        "sources": [
            "controller/token.go:352-368",
            "controller/billing.go:11-108",
            "router/dashboard.go:16-21",
        ],
        "assumptions": "Token authenticates with AllowUserQuotaQuery=false; DisplayTokenStatEnabled is a configurable admin option (default true).",
        "counterexample": None if res == unsat else _model_dict(s.model()),
    }


def run() -> list[dict]:
    return [
        check_c1_no_default_group_invariant(),
        check_c2_patch_token_cross_field_non_interference(),
        check_c3_channel_manual_disable_vs_auto_recovery(),
        check_c4_token_quota_cas_aba_vulnerability(),
        check_c5_balance_query_switch_enforcement(),
    ]


if __name__ == "__main__":
    results = run()
    for r in results:
        print(f"[{r['id']}] {r['status']} — {r['name']}")
        if r["counterexample"] is not None:
            print(f"     Model: {json.dumps(r['counterexample'], ensure_ascii=False)}")
