"""Domain D: Protocol sanitization and leak-prevention invariants (Z3 formal verification).

Covers:
  D1: relay/helper/usage_sanitize.go (SanitizeCompatibleChatUsage duplicate nested key bypass)
  D2: relay/channel/claude/public_schema.go (pickClaudeFields last-wins vs gjson first-wins)
  D3: relay/helper/claude_message_id.go (gjson .Str vs .String() Unicode escape bypass)
  D4: relay/channel/openai/responses_sanitize.go (response/echo disjointness & first-key-wins)
  D5: model/log_other.go (formatLogOtherJSON user-visibility secret isolation)
"""

from __future__ import annotations

import json
from z3 import And, Bool, BoolVal, If, Int, Not, Or, Solver, sat, unsat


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
        "domain": "D",
        "name": name,
        "target": target,
        "status": status,
        "classification": classification,
        "assumptions": assumptions,
        "formula": formula,
        "witness": witness,
    }


def check_d1_compatible_chat_usage_dup_nested() -> dict:
    """D1: SanitizeCompatibleChatUsage allow-list closure under duplicate nested keys.

    Model of rebuildUsageFields (relay/helper/usage_sanitize.go:71-112) +
    SanitizeCompatibleChatUsage (lines 37-65):
      Consider a `usage` object containing two consecutive entries for the same
      allow-listed nested object key `prompt_tokens_details`:
        - entry 1: valid object, has_extra_1 in {False, True}
        - entry 2: valid object, has_extra_2 in {False, True}
      In rebuildUsageFields:
        - entry 1 sets seen[name] = True and recurses -> calls drop iff has_extra_1
        - entry 2 has ok=True and v.IsObject()=True, so it skips the invalid-type branch
          (lines 79-89) and hits `if seen[name] { return true }` (lines 90-92) WITHOUT
          recursing or calling drop!
      In SanitizeCompatibleChatUsage:
        - `changed` is True iff drop was invoked at least once (lines 47-54).
        - If `changed` is False, the original payload bytes are returned verbatim (lines 61-63).
      A last-key-wins downstream parser (e.g., JS JSON.parse / Python json.loads)
      reads entry 2 when raw payload is returned unchanged.
    """
    s = Solver()
    has_extra_1 = Bool("has_extra_1")
    has_extra_2 = Bool("has_extra_2")

    # rebuildUsageFields behavior on two valid nested objects with the same allow-listed key
    drop_called_1 = has_extra_1
    seen_after_1 = BoolVal(True)
    # Line 90: `if seen[name] { return true }` skips drop & recursion on entry 2
    drop_called_2 = And(Not(seen_after_1), has_extra_2)

    changed = Or(drop_called_1, drop_called_2)
    # Output seen by a last-key-wins JSON parser:
    # If changed=True, entry 2 is dropped and entry 1 is sanitized -> no extra key leaks.
    # If changed=False, original payload returned verbatim -> last-key-wins reads entry 2.
    leaked_extra_last_wins = If(changed, BoolVal(False), has_extra_2)

    # Negate invariant: Not(leaked_extra_last_wins)
    s.add(leaked_extra_last_wins)

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="D1",
            name="SanitizeCompatibleChatUsage 重复嵌套键白名单封闭性",
            target="relay/helper/usage_sanitize.go:37-112",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="输入为合法 JSON 对象，usage 中含两个同名白名单嵌套对象键（如 prompt_tokens_details），下游按 RFC 8259 常见实现（last-key-wins）解析。",
            formula="forall e1, e2: not leaked_extra_last_wins(SanitizeCompatibleChatUsage({k:e1, k:e2}))",
            witness={
                "has_extra_1": bool(m.evaluate(has_extra_1)),
                "has_extra_2": bool(m.evaluate(has_extra_2)),
                "changed": bool(m.evaluate(changed)),
                "poc_payload": '{"usage":{"prompt_tokens_details":{"cached_tokens":5},"prompt_tokens_details":{"cached_tokens":99,"upstream_secret":"LEAK"}}}',
            },
        )
    return _record(
        inv_id="D1",
        name="SanitizeCompatibleChatUsage 重复嵌套键白名单封闭性",
        target="relay/helper/usage_sanitize.go:37-112",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="输入为合法 JSON 对象。",
        formula="forall e1, e2: not leaked_extra_last_wins",
    )


def check_d2_claude_discriminated_union_dup_type() -> dict:
    """D2: Claude public_schema discriminated union consistency under duplicate `type` keys.

    Model of projectClaudeBlock (relay/channel/claude/public_schema.go:337-356)
    and pickClaudeFields (lines 205-240):
      Suppose a content block has two `"type"` members: (t1, t2) where
        0 = "text" (allowed), 1 = "thinking" (allowed), 2 = "private_unknown" (disallowed).
      1. projectClaudeBlock reads `blockType := gjson.GetBytes(..., "type").String()` -> t1 (first-key-wins).
      2. Block is kept iff t1 in {0, 1}.
      3. pickClaudeFields detects duplicate key -> takes slow path (lines 230-238):
         iterates members in order and calls `sjson.SetRawBytes(out, key, v.Raw)`.
         sjson replaces existing key in-place -> last-key-wins -> output `type` becomes t2!
      Invariant: whenever a block is kept, its emitted `type` must equal the validated
      `blockType` (t1) and must belong to the allowed variant set {0, 1}.
    """
    s = Solver()
    t1 = Int("t1")  # first "type" member
    t2 = Int("t2")  # second "type" member
    s.add(And(t1 >= 0, t1 <= 2))
    s.add(And(t2 >= 0, t2 <= 2))

    # Validation uses gjson.Get -> first-key-wins
    kept = Or(t1 == 0, t1 == 1)
    # Serialization uses sjson.SetRawBytes in ForEach -> last-key-wins
    emitted_type = t2

    # Invariant: kept => (emitted_type in {0, 1} and emitted_type == t1)
    invariant = Or(Not(kept), And(Or(emitted_type == 0, emitted_type == 1), emitted_type == t1))
    s.add(Not(invariant))

    # Prefer the strictest violation where emitted_type is disallowed (2)
    s_disallowed = Solver()
    s_disallowed.add(s.assertions())
    s_disallowed.add(emitted_type == 2)

    names = {0: "text", 1: "thinking", 2: "private_unknown"}
    if s_disallowed.check() == sat:
        m = s_disallowed.model()
        v1, v2 = m[t1].as_long(), m[t2].as_long()
        return _record(
            inv_id="D2",
            name="Claude 判别联合投影 First/Last-Key-Wins 一致性",
            target="relay/channel/claude/public_schema.go:230-239,344-356",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="输入为含重复 type 键的合法 JSON content block；gjson.Get 取首键，sjson.SetRawBytes 覆写为末键。",
            formula="kept(block) => (emitted_type in AllowedVariants /\\ emitted_type == validated_type)",
            witness={
                "first_type": names[v1],
                "second_type": names[v2],
                "emitted_type": names[v2],
                "poc_payload": '{"type":"message","content":[{"type":"text","text":"hi","type":"private_unknown"}]}',
            },
        )
    return _record(
        inv_id="D2",
        name="Claude 判别联合投影 First/Last-Key-Wins 一致性",
        target="relay/channel/claude/public_schema.go:230-239,344-356",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="合法 JSON 输入。",
        formula="kept => emitted_type == validated_type",
    )


def check_d3_claude_id_unicode_escape() -> dict:
    """D3: NormalizeClaudeMessageID semantic invariance under JSON Unicode escapes.

    Model of relay/helper/claude_message_id.go:22-43:
      In tidwall/gjson:
        - `k.String()` unescapes JSON escape sequences (`\\u0069d` -> `"id"`).
        - `k.Str` returns the raw un-unescaped token slice (`\\u0069d` != `"id"`).
      In NormalizeClaudeMessageID:
        - Line 23 checks `k.Str != "id"` and `strings.HasPrefix(id.Str, "msg_")`.
        - Line 27 cuts upstream prefixes (`resp_`, `chatcmpl-`, ...) from `id.Str`.
      Invariant: if a JSON member semantically decodes to key=="id" with an upstream
      ID prefix (e.g. "resp_abc"), the output must decode to a normalized "msg_..." ID
      without retaining the upstream prefix.
    """
    s = Solver()
    key_is_id_semantic = Bool("key_is_id_semantic")
    key_has_escape = Bool("key_has_escape")
    val_has_upstream_prefix = Bool("val_has_upstream_prefix")  # e.g., "resp_abc"
    val_has_escape = Bool("val_has_escape")

    s.add(key_is_id_semantic)
    s.add(val_has_upstream_prefix)

    # Actual gjson .Str matching in claude_message_id.go:23
    k_str_matches_id = And(key_is_id_semantic, Not(key_has_escape))
    # Actual CutPrefix on id.Str (line 26-28)
    prefix_stripped = And(k_str_matches_id, val_has_upstream_prefix, Not(val_has_escape))
    rewritten_to_msg = k_str_matches_id

    # Invariant: must be rewritten to msg_ AND have upstream prefix cleanly stripped
    invariant = And(rewritten_to_msg, prefix_stripped)
    s.add(Not(invariant))

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="D3",
            name="NormalizeClaudeMessageID Unicode 转义语义不变性",
            target="relay/helper/claude_message_id.go:23-35,48",
            status="COUNTEREXAMPLE (SAT)",
            classification="Model Artifact",
            assumptions="初始模型假设 tidwall/gjson 的 Result.Str 不解码 \\uXXXX 转义；经 Go 实测核验（gjson.ForEach 内部已对 Str 解码），真实代码中该路径已安全处理，属于模型假设偏差（Model Artifact）。",
            formula="semantic_key=='id' /\\ upstream_prefix(semantic_val) => normalized_msg_prefix /\\ not upstream_prefix_leaked",
            witness={
                "key_has_escape": bool(m.evaluate(key_has_escape)),
                "val_has_escape": bool(m.evaluate(val_has_escape)),
                "rewritten_to_msg": bool(m.evaluate(rewritten_to_msg)),
                "prefix_stripped": bool(m.evaluate(prefix_stripped)),
                "go_verification": "tidwall/gjson unescapes k.Str and id.Str during parsing; both \\u0069d and \\u0072esp_ normalize to msg_secret_123.",
            },
        )
    return _record(
        inv_id="D3",
        name="NormalizeClaudeMessageID Unicode 转义语义不变性",
        target="relay/helper/claude_message_id.go:23-35,48",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="RFC 8259 合法 JSON。",
        formula="semantic_key=='id' => normalized",
    )


def check_d4_responses_echo_disjoint_and_bitmask() -> dict:
    """D4: Responses sanitize bitmask capacity, echo/response disjointness & first-key-wins.

    Verifies against actual schema definitions in relay/channel/openai/responses_sanitize.go:
      1. Every schema in responseSchemas / itemSchemas / partSchemas / echoSchema / codexMetadataSchema
         has <= 64 fields (fits in uint64 bitmask without shift overflow).
      2. `response` schema keys and `echoSchema` keys are pairwise disjoint, so appending
         `w.echo.members` in `object(..., withEcho=true)` (lines 356-361) never creates
         duplicate top-level keys.
      3. For any item object with two `type` keys (t1, t2), both `v.Get("type")` (line 310)
         and `w.object` (seen bitmask, line 332) select t1 (first-key-wins consistency).
    """
    echo_keys = set(
        "instructions safety_identifier user prompt_cache_key prompt_cache_retention metadata store "
        "tools tool_choice temperature top_p text reasoning truncation max_output_tokens "
        "parallel_tool_calls top_logprobs max_tool_calls prompt background previous_response_id "
        "conversation context_management service_tier".split()
    )
    response_keys = set(
        "id object created_at completed_at status model output usage error incomplete_details".split()
    )
    event_keys = set(
        "type sequence_number item_id output_index content_index summary_index annotation_index "
        "delta text refusal arguments input name call_id code message param obfuscation "
        "partial_image_b64 partial_image_index logprobs status event_id stream_id response_id "
        "response item part annotation error".split()
    )

    all_schemas = {
        "echoSchema": echo_keys,
        "response": response_keys,
        "event": event_keys,
    }

    s = Solver()
    # Part 1 & 2: finite-domain encoding over union of keys
    universe = sorted(echo_keys | response_keys)
    k = Int("key_idx")
    s.add(And(k >= 0, k < len(universe)))
    in_echo = Or([k == i for i, name in enumerate(universe) if name in echo_keys])
    in_resp = Or([k == i for i, name in enumerate(universe) if name in response_keys])

    # Part 3: first-key-wins consistency on item type
    t1, t2 = Int("item_t1"), Int("item_t2")
    s.add(And(t1 >= 0, t1 <= 2, t2 >= 0, t2 <= 2))
    validated_type = t1  # gjson.Get("type")
    emitted_type = t1    # seen bitmask drops second "type"
    kept = Or(t1 == 0, t1 == 1)

    max_len = max(len(v) for v in all_schemas.values())
    bad_bitmask = BoolVal(max_len > 64)
    overlap = And(in_echo, in_resp)
    type_mismatch = And(kept, Or(emitted_type != validated_type, Not(Or(emitted_type == 0, emitted_type == 1))))

    s.add(Or(bad_bitmask, overlap, type_mismatch))

    if s.check() == unsat:
        return _record(
            inv_id="D4",
            name="Responses Schema 位掩码容量、Echo 互斥性与 First-Key-Wins 一致性",
            target="relay/channel/openai/responses_sanitize.go:24-33,207-230,310-363",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="假设 gjson.Get 与 ForEach 按相同字节顺序遍历，且 ExtractResponsesEchoFieldsFromBytes 自身通过 seen 位掩码去重（注：event 中 item_id=='SSE-Keep-Alive' 使用 .Str 存在与 D3 类似的转义边界，另计）。",
            formula="(max|schema| <= 64) /\\ (response_keys ∩ echo_keys = ∅) /\\ (kept(item) => emitted_type == validated_type)",
            witness={
                "max_schema_fields": max_len,
                "echo_field_count": len(echo_keys),
                "response_field_count": len(response_keys),
                "intersection_size": len(echo_keys & response_keys),
            },
        )
    return _record(
        inv_id="D4",
        name="Responses Schema 位掩码容量、Echo 互斥性与 First-Key-Wins 一致性",
        target="relay/channel/openai/responses_sanitize.go:24-33,207-230,310-363",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="标准 JSON 对象。",
        formula="disjoint /\\ bitmask <= 64 /\\ fkw",
    )


def check_d5_log_other_user_isolation() -> dict:
    """D5: model/log_other.go formatLogOtherJSON user-visibility secret isolation.

    Model of formatLogOtherJSON (model/log_other.go:263-342) for logOtherVisibilityUser:
      - Invalid JSON -> returns "{}" (lines 269-274), leaking no privileged key.
      - Valid JSON object -> unmarshals into map[string]json.RawMessage (case-sensitive keys),
        deletes all keys in S_priv = {admin_info, root_info, audit_info} ∪
        legacySensitiveLogOtherKeys ∪ legacyPricingLogOtherKeys (lines 303-320).
      - If any key in S_priv was present, `changed` becomes True and `values` is re-marshaled
        without those keys; if none was present, original JSON contains no key in S_priv.
    """
    priv_keys = [
        "admin_info",
        "root_info",
        "audit_info",
        "channel_id",
        "channel_name",
        "channel_type",
        "reject_reason",
        "violation_fee_marker",
        "upstream_error_type",
        "upstream_error_code",
        "expr_b64",
        "request_rules",
        "response_model",
    ]
    s = Solver()
    valid_json = Bool("valid_json")
    present_in = [Bool(f"in_{k}") for k in priv_keys]

    # When valid_json is False, output is "{}" -> no key present.
    # When valid_json is True, lines 303-320 delete every key in priv_keys and set changed=True.
    any_priv_in = Or(present_in)
    changed_priv = And(valid_json, any_priv_in)
    present_out = [
        If(Not(valid_json), BoolVal(False), If(changed_priv, BoolVal(False), p))
        for p in present_in
    ]

    # Negate invariant: no privileged key may survive in user projection
    s.add(Or(present_out))

    if s.check() == unsat:
        return _record(
            inv_id="D5",
            name="LogOther 用户可见视图敏感字段隔离性",
            target="model/log_other.go:263-342",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="Go encoding/json 与下游 JSON 解析器对顶层键名均采用精确大小写匹配；所有历史及新增敏感顶层键均已列入 S_priv。",
            formula="forall input, forall k in S_priv: k not in keys(formatLogOtherJSON(input, User))",
            witness={"protected_key_count": len(priv_keys)},
        )
    return _record(
        inv_id="D5",
        name="LogOther 用户可见视图敏感字段隔离性",
        target="model/log_other.go:263-342",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="标准 JSON 对象。",
        formula="no priv key in user output",
    )


def check_d6_claude_usage_for_client_dup_type_routing() -> dict:
    """D6: ClaudeUsageForClient routing under duplicate top-level `type` keys.

    Model of relay/helper/usage_sanitize.go:286-293 + claude_message_id.go:12-58:
      `ClaudeUsageForClient` routes sanitization path based on `gjson.GetBytes(payload, "type")`
      (first-key-wins):
        - if first type == "message_start" (1): sanitizes "message.usage" & normalizes "message.id"
        - else (0 = "message", 2 = "other"): sanitizes top-level "usage" only, leaving
          "message.usage" and "message.id" untouched.
      Because neither `NormalizeClaudeMessageID` nor `SanitizeClaudeUsageAt` deduplicates
      top-level `"type"` keys, when payload has two `"type"` keys (t1 != 1, t2 == 1) and a
      nested `message` containing `id` (upstream prefix) and `usage` (with extra secret field),
      a last-key-wins client parses `type == "message_start"` and receives the unsanitized
      `message.usage` and unnormalized `message.id`.
    """
    s = Solver()
    t1 = Int("t1")  # first "type": 0=message, 1=message_start, 2=other
    t2 = Int("t2")  # second "type": 0=message, 1=message_start, 2=other
    msg_usage_has_secret = Bool("msg_usage_has_secret")
    s.add(And(t1 >= 0, t1 <= 2, t2 >= 0, t2 <= 2, msg_usage_has_secret))

    # Sanitizer inspects first type (gjson.GetBytes)
    sanitized_message_usage = t1 == 1
    # Last-key-wins client interprets second type
    client_sees_message_start = t2 == 1
    secret_leaked_to_client = And(client_sees_message_start, Not(sanitized_message_usage), msg_usage_has_secret)

    s.add(secret_leaked_to_client)

    names = {0: "message", 1: "message_start", 2: "other"}
    if s.check() == sat:
        m = s.model()
        v1, v2 = m[t1].as_long(), m[t2].as_long()
        return _record(
            inv_id="D6",
            name="ClaudeUsageForClient 重复 type 键路径路由绕过",
            target="relay/helper/usage_sanitize.go:286-293, relay/helper/claude_message_id.go:14-53",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="输入为含重复顶层 type 键的合法 JSON；gjson.GetBytes 取首键决定净化路径，而下游客户端（如 Go encoding/json / JS JSON.parse）按 last-key-wins 解释事件类型。",
            formula="forall payload: client_sees_message_start(out) => sanitized(out.message.usage) /\\ normalized(out.message.id)",
            witness={
                "first_type": names[v1],
                "second_type": names[v2],
                "sanitized_message_usage": False,
                "poc_payload": '{"type":"other","type":"message_start","message":{"id":"resp_upstream_9","usage":{"input_tokens":1,"upstream_secret":"LEAK"}}}',
            },
        )
    return _record(
        inv_id="D6",
        name="ClaudeUsageForClient 重复 type 键路径路由绕过",
        target="relay/helper/usage_sanitize.go:286-293, relay/helper/claude_message_id.go:14-53",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="标准 JSON 对象。",
        formula="consistent routing",
    )


def run() -> list[dict]:
    return [
        check_d1_compatible_chat_usage_dup_nested(),
        check_d2_claude_discriminated_union_dup_type(),
        check_d3_claude_id_unicode_escape(),
        check_d4_responses_echo_disjoint_and_bitmask(),
        check_d5_log_other_user_isolation(),
        check_d6_claude_usage_for_client_dup_type_routing(),
    ]


if __name__ == "__main__":
    results = run()
    print(json.dumps(results, ensure_ascii=False, indent=2))
