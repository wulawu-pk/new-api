# 形式化不变量验证与反例实证报告（域 D / 域 E / 域 F）

- **目标仓库**：`peroai`（隔离工作区 `wt-exp-invariants`，分支 `exp/formal-invariants`）
- **验证工具**：Z3 5.5.0（含线性整数/实数算术与原生 IEEE-754 `Float64` SMT 理论）+ Go 1.27 `go test` + Python 3 + Vitest 5.0
- **总览统计**：共提炼与验证 **17 条**隐式不变量
  - **PROVED (UNSAT)**：8 条（`D4, D5, E1, F1, F2, F4, F5, F6`）
  - **Confirmed Counterexample（已实证真实代码缺陷）**：7 条（`D1, D2, D6, E2, E3, E4, F3`）
  - **Model Artifact（外层或底层库已安全拦截）**：2 条（`D3, E5`）

---

## 一、不变量总表

| ID | 域 | 不变量名称 | 目标源码位置 | Z3 结果 | 分类判定 | 复现 / 验证测试 |
|---|---|---|---|---|---|---|
| D1 | D | `SanitizeCompatibleChatUsage` 重复嵌套键白名单封闭性 | `relay/helper/usage_sanitize.go:37-112` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/helper/sanitize_invariants_def_test.go::TestDomainD1_...` |
| D2 | D | Claude 判别联合投影 First/Last-Key-Wins 一致性 | `relay/channel/claude/public_schema.go:230-239,344-356` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/channel/claude/public_schema_invariants_def_test.go::TestDomainD2_...` |
| D3 | D | `NormalizeClaudeMessageID` Unicode 转义语义不变性 | `relay/helper/claude_message_id.go:23-35,48` | COUNTEREXAMPLE (SAT) | Model Artifact（`gjson` 解析期已解码 `.Str`） | `relay/helper/sanitize_invariants_def_test.go::TestDomainD3_...` |
| D4 | D | Responses Schema 位掩码容量、Echo 互斥性与 First-Key-Wins 一致性 | `relay/channel/openai/responses_sanitize.go:24-33,207-230,310-363` | **PROVED (UNSAT)** | Proved | `formal/domain_d_sanitize.py` |
| D5 | D | `LogOther` 用户可见视图敏感字段隔离性 | `model/log_other.go:263-342` | **PROVED (UNSAT)** | Proved | `formal/domain_d_sanitize.py` |
| D6 | D | `ClaudeUsageForClient` 重复 `type` 键路径路由绕过 | `relay/helper/usage_sanitize.go:286-293`, `relay/helper/claude_message_id.go:14-53` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/helper/sanitize_invariants_def_test.go::TestDomainD6_...` |
| E1 | E | 单 Choice 流式缓冲窗口 (`maxStopLen-1`) 与 UTF-8 回退安全性 | `relay/channel/openai/chat_stop.go:34-43,48-81` | **PROVED (UNSAT)** | Proved | `formal/domain_e_stop.py` |
| E2 | E | 多 Choice 并发流停止状态隔离性（共享 `f.hit` 污染） | `relay/channel/openai/chat_stop.go:24,65,99-109,135` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/channel/openai/chat_stop_invariants_def_test.go::TestDomainE2_...` |
| E3 | E | 流式多 Choice 缓冲槽键控正确性（`key.Int()` 误替代 `choice.index`） | `relay/channel/openai/chat_stop.go:95-96,113` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/channel/openai/chat_stop_invariants_def_test.go::TestDomainE3_...` |
| E4 | E | `InjectTail` 尾缓冲回填无损性（末帧 `delta.content` 覆写丢字） | `relay/channel/openai/chat_stop.go:134-160`, `relay-openai.go:130-158` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `relay/channel/openai/chat_stop_invariants_def_test.go::TestDomainE4_...` |
| E5 | E | 空停止词 `""` 防御（组件未校验 vs 入口 `ParseStopSequences` 拦截） | `relay/channel/openai/chat_stop.go:57-66,163-174`（拦截：`relay/common/relay_info.go:85-119`） | COUNTEREXAMPLE (SAT) | Model Artifact（入口已过滤 `""`） | `relay/channel/openai/chat_stop_invariants_def_test.go::TestDomainE5_...` |
| F1 | F | `signup-offer-1202` 限量 30 并发原子上限与序号唯一性 | `research/live/signup-offer-1202/install.sql:6-21` | **PROVED (UNSAT)** | Proved | `formal/domain_f_promo.py` |
| F2 | F | 合作方月结跨月累计抵扣赠金望远镜守恒性（含负消费冲正） | `research/live/{openprice,dms666,icecat}-partner/report.py:101-109` | **PROVED (UNSAT)** | Proved | `formal/domain_f_promo.py`, `formal/repro/repro_promo.py` |
| F3 | F | `openprice` 月结返佣跨月守恒性（负净消费无结转超额打款） | `research/live/openprice-partner/monthly.py:53-55,85-105` | COUNTEREXAMPLE (SAT) | **Confirmed Counterexample** | `formal/repro/repro_promo.py` |
| F4 | F | 合作方排除名单支配性与 `pay()` 月度主键重入幂等性 | `research/live/openprice-partner/install.sql:35-41,57-75`, `report.py:32-38` | **PROVED (UNSAT)** | Proved | `formal/domain_f_promo.py` |
| F5 | F | `getCacheHitRate` 实数域值域 `[0,1]` 与 Anthropic 未命中严格 `<1` | `web/src/features/usage-logs/lib/cache-hit-rate.ts:39-70` | **PROVED (UNSAT)** | Proved | `web/src/features/usage-logs/lib/__tests__/cache-hit-rate.invariants.test.ts` |
| F6 | F | `formatCacheHitRate` IEEE-754 `Float64` 无 0.1% 下溢且严格不误报 100% | `web/src/features/usage-logs/lib/cache-hit-rate.ts:69,76-79` | **PROVED (UNSAT)** | Proved | `formal/domain_f_promo.py`, `cache-hit-rate.invariants.test.ts` |

---

## 二、域 D：协议净化与防泄露边界（`formal/domain_d_sanitize.py`）

### D1（Confirmed Counterexample）— `SanitizeCompatibleChatUsage` 重复嵌套键白名单绕过
- **源码**：`relay/helper/usage_sanitize.go:37-65, 71-112`
- **数学公式**：`∀ e1, e2: ¬leaked_extra_last_wins(SanitizeCompatibleChatUsage({usage: {k: e1, k: e2}}))`
- **缺陷根因**：`SanitizeCompatibleChatUsage` 仅在 `drop` 回调被触发（`changed == true`）时才拼接替换后的 JSON；而 `rebuildUsageFields` 在第 90 行遇到第二个同名白名单嵌套键时直接执行 `if seen[name] { return true }`，既不递归也不调用 `drop`。若首个对象合法而第二个重复对象含内部敏感字段，`changed` 保持 `false`，原样透传整个 payload，导致 Go `encoding/json` / JS `JSON.parse` / Python `json.loads` 等 last-key-wins 解析器直接读出敏感字段。
- **最小反例 PoC**：
  ```json
  {"usage":{"prompt_tokens_details":{"cached_tokens":5},"prompt_tokens_details":{"cached_tokens":99,"upstream_secret":"LEAK"}}}
  ```
- **实测输出**：`TestDomainD1_SanitizeCompatibleChatUsage_DuplicateNestedKeyBypass` 通过，`dropped=[]`，`json.Unmarshal` 读出 `upstream_secret="LEAK"`。
- **修复方向**：在 `rebuildUsageFields` 第 90 行 `if seen[name]` 分支中调用 `drop(prefix + name)`（或对比 `len(clean) != len(v.Raw)` / 标记 `changed = true`），强制触发重写并丢弃重复键。

### D2（Confirmed Counterexample）— Claude 判别联合投影 First/Last-Key-Wins 不一致
- **源码**：`relay/channel/claude/public_schema.go:230-239, 319-320, 344-356`
- **数学公式**：`kept(block) ⇒ (emitted_type ∈ AllowedVariants ∧ emitted_type == validated_type)`
- **缺陷根因**：`projectClaudeBlock`（第 344 行）和 `projectClaudeStructured`（第 319 行）使用 `gjson.GetBytes(..., "type")`（**first-key-wins**）决定允许的变体与白名单字段，随后 `pickClaudeFields`（第 230-238 行）在检测到重复键后进入慢路径，对每个成员依次调用 `sjson.SetRawBytes(out, key, v.Raw)`（**last-key-wins** 覆盖写入）。
- **最小反例 PoC**：
  1. 非法块类型绕过：`{"type":"message","content":[{"type":"text","text":"hi","type":"private_unknown"}]}` → 输出 `{"type":"message","content":[{"type":"private_unknown","text":"hi"}]}`。
  2. 跨变体字段走私：`{"caller":{"type":"code_execution_20250825","tool_id":"internal_tool","type":"direct"}}` → 输出 `{"type":"direct","tool_id":"internal_tool"}`（`direct` 变体禁止 `tool_id`）。
- **修复方向**：在 `pickClaudeFields` 慢路径中维护 `seen` 集合并执行 first-key-wins 去重（遇到重复键跳过而非覆盖），与 `gjson.Get` 语义统一。

### D6（Confirmed Counterexample）— `ClaudeUsageForClient` 重复顶层 `type` 键路由绕过
- **源码**：`relay/helper/usage_sanitize.go:286-293`, `relay/helper/claude_message_id.go:14-53`
- **数学公式**：`client_sees_message_start(out) ⇒ sanitized(out.message.usage) ∧ normalized(out.message.id)`
- **缺陷根因**：`ClaudeUsageForClient` 与 `NormalizeClaudeMessageID` 均通过 `gjson.GetBytes(payload, "type")`（first-key-wins）选择净化路径（`"message_start"` 净化 `message.usage` 与 `message.id`，否则只净化顶层 `usage`），且两者都不去重顶层 `type` 键。当顶层存在两个 `type` 键（前为 `"other"`，后为 `"message_start"`）时，last-key-wins 客户端将事件识别为 `message_start` 并读取未经净化的 `message.usage` 与未经归一化的 `message.id`。
- **最小反例 PoC**：
  ```json
  {"type":"other","type":"message_start","message":{"id":"resp_upstream_9","usage":{"input_tokens":1,"upstream_secret":"LEAK"}}}
  ```
- **实测输出**：`TestDomainD6_ClaudeUsageForClient_DuplicateTypeRoutingBypass` 通过，输出保持原样，`json.Unmarshal` 解析得 `type="message_start"`, `message.id="resp_upstream_9"`, `message.usage.upstream_secret="LEAK"`。

### D3（Model Artifact）、D4 & D5（PROVED）
- **D3（Model Artifact）**：`relay/helper/claude_message_id.go:23-35,48` 使用 `k.Str` / `id.Str`。初始 Z3 模型假设 `.Str` 不解码 `\uXXXX`；经 Go 实测（`TestDomainD3_NormalizeClaudeMessageID_UnicodeEscapeModelArtifact`），`tidwall/gjson` 在解析时已将 `\u0069d` 与 `\u0072esp_secret_123` 解码至 `.Str`，两者均正确归一化为 `msg_secret_123`。
- **D4（PROVED）**：`responses_sanitize.go` 所有 schema 字段数上限为 30（≤ 64，无 `uint64` 位移溢出）；`response` 与 `echoSchema` 键集合交集为空（`|∩| = 0`），拼接 `echo.members` 不会引入重复顶层键；`item` 校验与写出均遵循 first-key-wins。
- **D5（PROVED）**：`model/log_other.go:263-342` 在用户视图下对非法 JSON 返回 `"{}"`，对合法 JSON 删除全部 13 个敏感与历史定价顶层键（假设下游与 Go `encoding/json` 均为精确大小写匹配）。

---

## 三、域 E：流式停止词状态机（`formal/domain_e_stop.py`）

### E1（PROVED）— 单 Choice 缓冲窗口 `hold = maxStopLen - 1` 与 UTF-8 回退安全性
- **源码**：`relay/channel/openai/chat_stop.go:34-43, 48-81`
- **数学公式**：`∀ M ≥ L ≥ 1, p ≥ 0, emitted_prev ≤ p, b ∈ [0, 3]: (e < p+L ⇒ emitted_next ≤ p ∧ buf_len ≥ M-1) ∧ (e ≥ p+L ⇒ [p, p+L) ⊆ [emitted_prev, e))`
- **假设**：单 choice 流、所有停止词非空（`len ≥ 1`）、输入 chunk 为合法 UTF-8（回退 `RuneStart` 最多 3 字节）。
- **结论**：Z3 证明 UNSAT。在停止词完整到达前绝不会提前吐出停止词首字节，且完整到达时整个停止词必落入 `pending` 被 `strings.Index` 捕获。

### E2（Confirmed Counterexample）— 多 Choice 共享 `f.hit` 标志位污染
- **源码**：`relay/channel/openai/chat_stop.go:24, 65, 99-109, 135`
- **数学公式**：`∀ c1: ¬hit(c1) ⇒ delivered_bytes(c1) == upstream_bytes(c1)`
- **缺陷根因**：`chatStopFilter.hit` 是全流共享的单一 `bool` 而非 `map[int]bool`。当 choice 0 命中停止词后，choice 1 立即进入 `if f.hit` 分支删除所有后续正文，且 `InjectTail` 因第 135 行 `if f.hit { return data }` 直接跳过，导致 choice 1 缓存的尾字节也一并丢失。
- **实测输出**（`TestDomainE2_ChatStopFilter_SharedHitCorruptsOtherChoice`）：choice 0 命中 `"END"` 后，不含停止词的 choice 1 预期 `"B1B2345"`，实际收到 `""`（100% 截断）。

### E3（Confirmed Counterexample）— 数组下标 `key.Int()` 误替代 `choice.index` 导致跨 Choice 串扰
- **源码**：`relay/channel/openai/chat_stop.go:95-96, 113`
- **数学公式**：`∀ f1, f2: f1.choice_index ≠ f2.choice_index ⇒ buf_slot(f1) ≠ buf_slot(f2)`
- **缺陷根因**：OpenAI `n > 1` 流式 SSE 常以单元素 `choices` 数组分帧下发（`choices: [{"index":0,...}]`、`choices: [{"index":1,...}]`），两帧数组位置 `key.Int()` 均为 `0`。第 113 行用 `int(key.Int())` 索引 `f.bufs`，导致 choice 0 与 choice 1 共用 `f.bufs[0]`，不仅串流文本，还会在边界拼接出跨 choice 幻觉停止词。
- **实测输出**（`TestDomainE3_ChatStopFilter_ArrayPosVsChoiceIndexContamination`）：`stop=["END"]`，choice 0 发送 `"hello E"`、choice 1 发送 `"ND world"`，两者在 `f.bufs[0]` 拼成 `"END"` 触发误命中，且 choice 0 的 `" "` 被吐进 choice 1 帧！

### E4（Confirmed Counterexample）— `InjectTail` 覆写末帧 `delta.content` 导致无停止词时静默丢字
- **源码**：`relay/channel/openai/chat_stop.go:134-160`, `relay/channel/openai/relay-openai.go:130-158`
- **数学公式**：`¬hit ⇒ delivered_bytes(FilterChunk* ; InjectTail) == total_upstream_bytes`
- **缺陷根因**：`relay-openai.go` 延迟一帧发送 `lastStreamData`，并在循环结束后执行 `lastStreamData = stopFilter.InjectTail(lastStreamData)`。当末帧本身带有 `delta.content`（如单帧完整响应或无独立空 finish 帧的兼容上游）时，`FilterChunk` 先把前缀 `emit` 写入 `lastStreamData` 的 `choices.0.delta.content` 并把 `tail` 留在缓冲；随后 `InjectTail` 第 154 行直接调用 `sjson.Set(out, "choices."+pos+".delta.content", tail)` **覆盖**了 `emit` 而非拼接 `existing + tail`！
- **实测输出**（`TestDomainE4_ChatStopFilter_InjectTailOverwritesLastChunkContent`）：`stop=["END"]`（`hold=2`），上游单帧正文 `"hello"`（无停止词），客户端仅收到 `"lo"`，前缀 `"hel"` 永久丢失！
- **修复方向**：在 `InjectTail` 第 154 行读取 `choices.<pos>.delta.content` 已有字符串值，若存在则写回 `existing + tail`。

### E5（Model Artifact）— 空停止词 `""` 防御
- **源码**：`relay/channel/openai/chat_stop.go:57-66, 163-174`（外层拦截：`relay/compatible_handler.go:33` → `relay/common/relay_info.go:85-119`）
- **判定**：直接向 `trimChatStopContent` / `newChatStopFilter` 传入 `""` 会将正文清空，但生产入口 `ParseStopSequences` 已在入参处过滤所有空串（`TestDomainE5_EmptyStopGuardModelArtifact` 实测确认）。建议仍在 `newChatStopFilter` / `trimChatStopContent` 内增加纵深防御过滤。

---

## 四、域 F：推广活动、合作方返佣账务与缓存命中率边界（`formal/domain_f_promo.py`）

### F1（PROVED）— `signup-offer-1202` 限量 30 并发原子上限
- **源码**：`research/live/signup-offer-1202/install.sql:6-21`
- **公式**：`I(c,r,q) ∧ Step(c,r,q → c',r',q') ⇒ I(c',r',q') ∧ (granted ⇒ seat ∈ [1..30] ∧ seat > c)`，其中 `I ≡ 0 ≤ c ≤ 30 ∧ r = c ∧ q = 1500000·c ≤ 45000000`。
- **假设**：PostgreSQL `READ COMMITTED` 下对 `campaign` 单行执行 `UPDATE ... WHERE enabled AND claimed < 30 RETURNING claimed` 时持有行排他锁并做 EPQ 重检。Z3 归纳证明 UNSAT。

### F2（PROVED）— 跨月累计赠金抵扣望远镜守恒性
- **源码**：`research/live/{openprice,dms666,icecat}-partner/report.py:101-109`
- **公式**：`∀ G ∈ [0, CAP], d_1..d_K ∈ Z: Σ gift_m = clamp(U_K, 0, G) ∈ [0, G] ∧ Σ (d_m - gift_m) = U_K - clamp(U_K, 0, G)`。
- **结论**：即便存在负消费冲正导致 `U_m < U_{m-1}`，`through - before` 的逐月差分依然严格满足望远镜守恒（`repro_promo.py` 亦实证通过）。

### F3（Confirmed Counterexample）— `openprice/monthly.py` 负净消费月无结转导致超额返佣
- **源码**：`research/live/openprice-partner/monthly.py:53-55, 85-105`（对比 `report.py:118, 137`）
- **数学公式**：`∀ e_1, e_2, e_3: Σ_m max(0, ⌊e_m / 10⌋) ≤ max(0, ⌊(e_1 + e_2 + e_3) / 10⌋)`
- **缺陷根因**：`report.py:118` 显式允许负消费日志并输出负 `eligible_quota` / 负 `commission_usd` 用于账务调整；但 `monthly.py:53-55` 对每月独立执行 `max(0, eligible // 10)` 并在负数月写入 `payout(month, quota=0)` 后不再向后续月份结转欠款。
- **最小反例 PoC**（`formal/repro/repro_promo.py` 直接加载只读 `openprice-partner/{report,monthly}.py` 实测）：
  - 月 1：`eligible = +5,000,000`（+$10）→ `monthly.py` 打款 `500,000`（$1.00）
  - 月 2（退款冲正）：`eligible = -3,000,000`（-$6）→ `report.py` 报 `commission_usd = "-0.6"`，`monthly.py` 截断为 `0` 且不结转
  - 月 3：`eligible = +5,000,000`（+$10）→ `monthly.py` 再次打款 `500,000`（$1.00）
  - **结果**：累计已打款 `1,000,000`（$2.00）vs 生命周期应得 `700,000`（$1.40），**超额打款 `300,000`（$0.60）**。
  - **附带口径偏差**：当 `eligible = 9` 时，`report.py` 输出 `commission_usd = "0.0000018"`，而 `monthly.py` 输出 `payout_quota = 0`（且 `monthly.py:94` 使用 IEEE-754 `float` 除法而非 `Decimal`）。
- **修复方向**：按累计生命周期净消费差额结算 `max(0, ⌊Σ_{i≤m} eligible_i / 10⌋ - Σ_{i<m} paid_i)`，同时自然解决负月结转与每月向下取整累积零头损失。

### F4（PROVED）— 排除名单支配性与 `pay()` 月度主键重入幂等性
- **源码**：`research/live/openprice-partner/install.sql:35-41, 57-75`, `report.py:32-38`
- **结论**：`cohort` 中 `EXCEPT exclusion` 保证 `u ∈ exclusion ⇒ u ∉ cohort`；`pero_openprice.pay()` 依靠 `month PRIMARY KEY` + `ON CONFLICT (month) DO NOTHING` + `ROW_COUNT` 检查保证重复/并发调用同一月份时 `aff_quota` 至多入账一次。（注：`icecat-partner/install.sql` 未建立 `exclusion` 表，该部分仅适用于 `openprice` 与 `dms666`。）

### F5 & F6（PROVED）— `cache-hit-rate.ts` 实数域与 IEEE-754 `Float64` 边界证明
- **源码**：`web/src/features/usage-logs/lib/cache-hit-rate.ts:39-79`
- **F5（PROVED）**：在精确实数算术下，无缓存读写返回 `null`；非空结果恒满足 `0 ≤ rate ≤ 1`；且 `usage_semantic === 'anthropic'` 且 `prompt > 0` 时严格满足 `rate < 1`。
- **F6（PROVED，Z3 原生 `Float64` SMT 理论）**：
  - Part A：`∀ k ∈ [1..999]: fp_mul(fp_div(k, 1000), 1000) ≥ k`，证明 `Math.floor(rate * 1000) / 10` 对全部 999 个精确十分位百分比 `0.1%..99.9%` **无 0.1% 向下取整下溢**（不同于经典的 `0.29 * 100 = 28.999999999999996` 陷阱）。
  - Part B：`∀ r ∈ Float64: 0 ≤ r < 1 ⇒ fp_mul(r, 1000) < 1000`，证明任何严格小于 `1.0` 的 IEEE-754 `Float64` 值（直至最大子 1 浮点数 `1 - Number.EPSILON/2`）经 `formatCacheHitRate` 均不会误报 `"100%"`，形式化验证了源码注释承诺。Vitest（`cache-hit-rate.invariants.test.ts`）已穷举全部 999 点与 `1 - EPSILON/2` 通过。

---

## 五、交付文件清单

- Z3 形式化脚本：
  - `formal/domain_d_sanitize.py`
  - `formal/domain_e_stop.py`
  - `formal/domain_f_promo.py`
- 实证复现 / 验证测试：
  - `relay/helper/sanitize_invariants_def_test.go`（D1, D3, D6）
  - `relay/channel/claude/public_schema_invariants_def_test.go`（D2）
  - `relay/channel/openai/chat_stop_invariants_def_test.go`（E2, E3, E4, E5）
  - `formal/repro/repro_promo.py`（F2, F3）
  - `web/src/features/usage-logs/lib/__tests__/cache-hit-rate.invariants.test.ts`（F5, F6）
- 报告：
  - `formal/REPORT_DEF.md`
