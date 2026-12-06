"""Domain E: Streaming stop-sequence state machine invariants (Z3 formal verification).

Covers relay/channel/openai/chat_stop.go (+ caller relay-openai.go:128-159,
entry guard relay/common/relay_info.go:85-119):
  E1: Hold-window `maxStopLen - 1` + UTF-8 rune-start backoff safety (PROVED)
  E2: Multi-choice isolation under shared `f.hit` boolean (CONFIRMED COUNTEREXAMPLE)
  E3: Cross-choice buffer contamination via array index `key.Int()` vs `choice.index` (CONFIRMED COUNTEREXAMPLE)
  E4: Final-chunk content loss in `InjectTail` (`sjson.Set` overwrites `delta.content`) (CONFIRMED COUNTEREXAMPLE)
  E5: Empty stop string `""` in `chatStopFilter` vs `ParseStopSequences` guard (MODEL ARTIFACT)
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
        "domain": "E",
        "name": name,
        "target": target,
        "status": status,
        "classification": classification,
        "assumptions": assumptions,
        "formula": formula,
        "witness": witness,
    }


def check_e1_hold_window_and_utf8_safety() -> dict:
    """E1: Single-choice streaming hold-window correctness with UTF-8 rune-start backoff.

    Model of chatStopFilter.feed (relay/channel/openai/chat_stop.go:34-43, 48-81):
      - All stop sequences are non-empty: 1 <= L <= M = maxStopLen.
      - hold = M - 1.
      - Stream has a stop occurrence spanning [p, p + L) in the total byte stream.
      - Inductive step at any prefix length e (0 <= e):
          Assume invariant holds before this chunk: emitted_prev <= p (when e_prev < p + L).
          Pending buffer covers [emitted_prev, e), so pending_len = e - emitted_prev.
          Case 1 (stop not yet complete, e < p + L):
            - If pending_len <= hold: keep = 0 => emitted_next = emitted_prev.
            - Else: raw_keep = pending_len - hold; UTF-8 backoff subtracts b in [0, 3]
              clamped to >= 0: keep = max(0, raw_keep - b), so emitted_next = emitted_prev + keep.
            We prove:
              (a) emitted_next <= p (no byte of stop word [p, p+L) is ever emitted prematurely), AND
              (b) e - emitted_next >= min(pending_len, hold) (buffer keeps >= hold bytes whenever possible).
          Case 2 (stop completes at chunk end, e >= p + L, given emitted_prev <= p):
            - Pending covers [emitted_prev, e) ⊇ [p, p + L), so strings.Index finds cut <= p - emitted_prev,
              and total emitted prefix is strictly <= p (never emits any byte of the stop word).
    """
    s = Solver()
    M = Int("max_stop_len")
    L = Int("stop_len")
    p = Int("stop_start")
    emitted_prev = Int("emitted_prev")
    e = Int("stream_pos_e")
    backoff = Int("utf8_backoff")

    # Domain constraints (non-empty stop sequences, valid UTF-8 backoff 0..3 bytes)
    s.add(M >= 1, L >= 1, L <= M)
    s.add(p >= 0)
    s.add(emitted_prev >= 0, emitted_prev <= p)
    s.add(e >= emitted_prev)
    s.add(backoff >= 0, backoff <= 3)

    hold = M - 1
    pending_len = e - emitted_prev

    raw_keep = pending_len - hold
    backed_keep = If(raw_keep - backoff > 0, raw_keep - backoff, 0)
    keep = If(pending_len <= hold, 0, backed_keep)
    emitted_next = emitted_prev + keep

    # Property A (when stop not yet complete: e < p + L):
    #   emitted_next <= p  (never emit into the stop word)
    #   AND emitted_next >= emitted_prev (monotonic)
    #   AND (pending_len > hold => e - emitted_next >= hold)
    not_complete = e < p + L
    prop_a = And(
        emitted_next <= p,
        emitted_next >= emitted_prev,
        Or(pending_len <= hold, e - emitted_next >= hold),
    )

    # Property B (when stop completes: e >= p + L):
    #   [p, p + L) is wholly contained in [emitted_prev, e)
    complete = e >= p + L
    prop_b = And(emitted_prev <= p, p + L <= e)

    # Negate: try to find any violation of (not_complete => prop_a) /\ (complete => prop_b)
    s.add(Or(And(not_complete, Not(prop_a)), And(complete, Not(prop_b))))

    if s.check() == unsat:
        return _record(
            inv_id="E1",
            name="单 Choice 流式缓冲窗口 (maxStopLen-1) 与 UTF-8 回退安全性",
            target="relay/channel/openai/chat_stop.go:34-43,48-81",
            status="PROVED (UNSAT)",
            classification="Proved",
            assumptions="单 choice 流；所有停止词非空（len >= 1，由 ParseStopSequences 保证）；输入 chunk 均为合法 UTF-8（回退至 RuneStart 最多 3 字节且不越过 0）。",
            formula="forall M>=L>=1, p>=0, emitted_prev<=p, b in [0..3]: (e < p+L => emitted_next <= p /\\ buf_len >= hold) /\\ (e >= p+L => [p,p+L) ⊆ [emitted_prev, e))",
        )
    return _record(
        inv_id="E1",
        name="单 Choice 流式缓冲窗口 (maxStopLen-1) 与 UTF-8 回退安全性",
        target="relay/channel/openai/chat_stop.go:34-43,48-81",
        status="COUNTEREXAMPLE (SAT)",
        classification="Confirmed Counterexample",
        assumptions="单 choice 流，非空停止词。",
        formula="hold window safety",
    )


def check_e2_multi_choice_shared_hit_flag() -> dict:
    """E2: Multi-choice isolation under shared `f.hit` boolean.

    Model of chatStopFilter (relay/channel/openai/chat_stop.go:24,65,99-109,135):
      Two independent choices (choice 0 and choice 1) in a multi-choice stream (n=2):
        - choice 0 hits stop sequence (hit_0 = True)
        - choice 1 never contains any stop sequence (hit_1 = False) and has content len_1 > 0
      In current code:
        - `f.hit` is a single boolean; when choice 0 hits, `f.hit` becomes True (line 65).
        - Choice 1 then takes the `if f.hit` branch (line 99), deleting its delta content,
          and `InjectTail` returns early at line 135 (`if f.hit { return data }`).
      Invariant: if choice 1 never matches a stop sequence, choice 1's delivered byte
      count must equal its full upstream content length `len_1`.
    """
    s = Solver()
    hit_0 = Bool("hit_0")
    hit_1 = Bool("hit_1")
    len_1_before = Int("len_1_before_c0_hit")
    len_1_after = Int("len_1_after_c0_hit")
    hold = Int("hold")

    s.add(hit_0 == True, hit_1 == False)
    s.add(hold >= 1, len_1_before >= 0, len_1_after >= 1)

    # Because f.hit is shared, after choice 0 hits:
    #   - choice 1's subsequent len_1_after bytes are deleted (line 101)
    #   - choice 1's held tail (min(len_1_before, hold)) is never flushed by InjectTail (line 135)
    f_hit = hit_0
    held_1 = If(len_1_before <= hold, len_1_before, hold)
    delivered_1 = If(f_hit, len_1_before - held_1, len_1_before + len_1_after)
    expected_1 = len_1_before + len_1_after

    # Negate invariant: delivered_1 == expected_1
    s.add(delivered_1 != expected_1)

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="E2",
            name="多 Choice 并发流停止状态隔离性（共享 f.hit 污染）",
            target="relay/channel/openai/chat_stop.go:24,65,99-109,135",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="请求 n>=2（流式 SSE 含多个 choice）；choice 0 命中停止词，choice 1 不含停止词。",
            formula="forall c1: not hit(c1) => delivered_bytes(c1) == upstream_bytes(c1)",
            witness={
                "hold": m[hold].as_long(),
                "len_1_before_c0_hit": m[len_1_before].as_long(),
                "len_1_after_c0_hit": m[len_1_after].as_long(),
                "delivered_1": m.evaluate(delivered_1).as_long(),
                "expected_1": m.evaluate(expected_1).as_long(),
            },
        )
    return _record(
        inv_id="E2",
        name="多 Choice 并发流停止状态隔离性（共享 f.hit 污染）",
        target="relay/channel/openai/chat_stop.go:24,65,99-109,135",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="多 choice 流。",
        formula="per-choice hit isolation",
    )


def check_e3_choice_index_vs_array_pos_aliasing() -> dict:
    """E3: Cross-choice buffer aliasing when SSE delivers single-element `choices` arrays.

    Model of chatStopFilter.FilterChunk (relay/channel/openai/chat_stop.go:95-113):
      In OpenAI streaming with n>1, chunks typically carry one choice per SSE frame:
        Frame 1: {"choices":[{"index":0, "delta":{"content":"Hi E"}}]} -> array pos = 0, choice.index = 0
        Frame 2: {"choices":[{"index":1, "delta":{"content":"ND!"}}]} -> array pos = 0, choice.index = 1
      Line 113 calls `f.feed(int(key.Int()), content.String())` using the JSON array position
      `key.Int()` (= 0) instead of `choice.Get("index").Int()` (= 0 vs 1).
      Invariant: distinct logical `choice.index` values must map to distinct buffer slots.
    """
    s = Solver()
    choice_idx_1 = Int("frame1_choice_index")
    choice_idx_2 = Int("frame2_choice_index")
    arr_pos_1 = Int("frame1_array_pos")
    arr_pos_2 = Int("frame2_array_pos")

    # Standard OpenAI single-choice-per-SSE-frame streaming with n >= 2
    s.add(choice_idx_1 >= 0, choice_idx_2 >= 0, choice_idx_1 != choice_idx_2)
    s.add(arr_pos_1 == 0, arr_pos_2 == 0)

    # Current implementation keys f.bufs by array position `key.Int()`
    buf_slot_1 = arr_pos_1
    buf_slot_2 = arr_pos_2

    # Invariant: choice_idx_1 != choice_idx_2 => buf_slot_1 != buf_slot_2
    s.add(buf_slot_1 == buf_slot_2)

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="E3",
            name="流式多 Choice 缓冲槽键控正确性（数组下标 key.Int() 误替代 choice.index）",
            target="relay/channel/openai/chat_stop.go:95-96,113",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="OpenAI SSE 流中每帧 choices 数组仅含 1 个元素（array pos = 0），但逻辑 choice.index 分别为 0 和 1。",
            formula="forall f1, f2: f1.choice_index != f2.choice_index => buf_slot(f1) != buf_slot(f2)",
            witness={
                "frame1_choice_index": m[choice_idx_1].as_long(),
                "frame2_choice_index": m[choice_idx_2].as_long(),
                "aliased_buf_slot": m[arr_pos_1].as_long(),
                "phantom_stop_example": 'stop="END"; frame1(index=0)="abcE" + frame2(index=1)="NDxyz" -> cross-choice false hit!',
            },
        )
    return _record(
        inv_id="E3",
        name="流式多 Choice 缓冲槽键控正确性（数组下标 key.Int() 误替代 choice.index）",
        target="relay/channel/openai/chat_stop.go:95-96,113",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="SSE 多 choice 流。",
        formula="distinct choice.index => distinct buf slot",
    )


def check_e4_inject_tail_overwrites_last_chunk_content() -> dict:
    """E4: Final-chunk content preservation across `FilterChunk` + `InjectTail`.

    Model of relay-openai.go:130-158 + chat_stop.go:134-160:
      `relay-openai.go` delays sending each SSE frame by 1 step via `lastStreamData`:
        - Every frame passes through `data = stopFilter.FilterChunk(data)`.
        - Only previous `lastStreamData` is flushed to the client during the loop.
        - After the loop ends, `lastStreamData = stopFilter.InjectTail(lastStreamData)` runs
          and THEN `lastStreamData` is sent to the client.
      Suppose no stop sequence occurs in the stream, and the final frame carries content
      of length `c_last > 0`, with `prev_buf` bytes held from earlier chunks (0 <= prev_buf <= hold):
        - `FilterChunk` on the final frame has `pending = prev_buf + c_last`.
        - If `pending > hold`: it emits `emit_last = pending - hold > 0` into `lastStreamData`'s
          `choices.0.delta.content`, and keeps `tail = hold` in `f.bufs[0]`.
        - Then `InjectTail(lastStreamData)` runs `sjson.Set(out, "choices.0.delta.content", tail)`
          (line 154) — OVERWRITING `emit_last` with `tail`!
      Total bytes delivered to client = `prev_emitted + tail` instead of `prev_emitted + emit_last + tail`.
    """
    s = Solver()
    hold = Int("hold")
    prev_emitted = Int("prev_emitted")
    prev_buf = Int("prev_buf")
    c_last = Int("c_last")

    s.add(hold >= 1)  # e.g., stop = "END" => hold = 2
    s.add(prev_emitted >= 0)
    s.add(prev_buf >= 0, prev_buf <= hold)
    s.add(c_last >= 1)

    total_upstream = prev_emitted + prev_buf + c_last
    pending = prev_buf + c_last

    # FilterChunk on final frame (assuming ASCII / no UTF-8 backoff for simplicity)
    emit_last = If(pending <= hold, 0, pending - hold)
    tail_held = If(pending <= hold, pending, hold)

    # InjectTail at chat_stop.go:154: sjson.Set(out, "choices.0.delta.content", tail)
    # Overwrites lastStreamData's delta.content (emit_last) when tail_held > 0!
    final_frame_delivered = If(tail_held > 0, tail_held, emit_last)
    total_delivered = prev_emitted + final_frame_delivered

    # Invariant (when no stop word occurred): total_delivered == total_upstream
    s.add(total_delivered != total_upstream)

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="E4",
            name="InjectTail 尾缓冲回填无损性（末帧 delta.content 被覆写丢字）",
            target="relay/channel/openai/chat_stop.go:134-160, relay/channel/openai/relay-openai.go:130-158",
            status="COUNTEREXAMPLE (SAT)",
            classification="Confirmed Counterexample",
            assumptions="单 choice 流，无停止词命中，maxStopLen >= 2（hold >= 1），末帧 SSE 同时携带 delta.content（常见于单帧响应或无独立空 finish 帧的兼容上游）。",
            formula="not hit => delivered_bytes(FilterChunk* ; InjectTail) == total_upstream_bytes",
            witness={
                "hold": m[hold].as_long(),
                "prev_emitted": m[prev_emitted].as_long(),
                "prev_buf": m[prev_buf].as_long(),
                "c_last": m[c_last].as_long(),
                "lost_bytes": m.evaluate(total_upstream - total_delivered).as_long(),
                "example": 'stop="END" (hold=2), single frame content="hello" -> FilterChunk sets content="hel", InjectTail overwrites with "lo" -> "hel" LOST!',
            },
        )
    return _record(
        inv_id="E4",
        name="InjectTail 尾缓冲回填无损性（末帧 delta.content 被覆写丢字）",
        target="relay/channel/openai/chat_stop.go:134-160, relay/channel/openai/relay-openai.go:130-158",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="单 choice 流，无停止词命中。",
        formula="total_delivered == total_upstream",
    )


def check_e5_empty_stop_sequence_guard() -> dict:
    """E5: Empty stop string `""` safety in `chatStopFilter` / `trimChatStopContent`.

    Model of chat_stop.go:57-66 & 163-174 (without ingress filter):
      If `stops` contains an empty string (len == 0), `strings.Index(pending, "")` returns 0,
      causing `cut = 0` and wiping 100% of every response.
    External guard check:
      In production (`relay/compatible_handler.go:33`), `info.ClientStopSequences` is populated
      exclusively via `relaycommon.ParseStopSequences` (`relay/common/relay_info.go:85-119`),
      which explicitly filters out `s == ""`.
    Therefore, this SAT counterexample is classified as a Model Artifact (guarded at ingress).
    """
    s = Solver()
    stop_len = Int("stop_len")
    content_len = Int("content_len")

    s.add(stop_len >= 0, content_len >= 1)
    # strings.Index(content, "") == 0 for any content
    cut_pos = If(stop_len == 0, 0, -1)
    emitted_len = If(cut_pos >= 0, cut_pos, content_len)

    # Invariant: a vacuous/empty stop must not wipe non-empty content
    s.add(emitted_len == 0)

    if s.check() == sat:
        m = s.model()
        return _record(
            inv_id="E5",
            name="空停止词防御（组件内未校验 vs 入口 ParseStopSequences 拦截）",
            target="relay/channel/openai/chat_stop.go:57-66,163-174 (guard: relay/common/relay_info.go:85-119)",
            status="COUNTEREXAMPLE (SAT)",
            classification="Model Artifact",
            assumptions="直接向 newChatStopFilter/trimChatStopContent 传入含空串 \"\" 的 stops 会导致全文清空；但生产入口 relay/compatible_handler.go:33 统一经 relaycommon.ParseStopSequences 过滤空串（relay/common/relay_info.go:90,97,108），外层已拦截。",
            formula="forall stops, content_len > 0: empty_stop_in(stops) => emitted_len == content_len",
            witness={
                "stop_len": m[stop_len].as_long(),
                "content_len": m[content_len].as_long(),
                "emitted_len": m.evaluate(emitted_len).as_long(),
                "external_guard": "relay/compatible_handler.go:33 -> relay/common/relay_info.go:85-119",
            },
        )
    return _record(
        inv_id="E5",
        name="空停止词防御（组件内未校验 vs 入口 ParseStopSequences 拦截）",
        target="relay/channel/openai/chat_stop.go:57-66,163-174",
        status="PROVED (UNSAT)",
        classification="Proved",
        assumptions="ParseStopSequences 已过滤空串。",
        formula="emitted_len == content_len",
    )


def run() -> list[dict]:
    return [
        check_e1_hold_window_and_utf8_safety(),
        check_e2_multi_choice_shared_hit_flag(),
        check_e3_choice_index_vs_array_pos_aliasing(),
        check_e4_inject_tail_overwrites_last_chunk_content(),
        check_e5_empty_stop_sequence_guard(),
    ]


if __name__ == "__main__":
    print(json.dumps(run(), ensure_ascii=False, indent=2))
