# peroai 隐式不变量挖掘、Z3 形式化证明与真实代码反例实证报告

- **目标仓库**：`peroai`（分支 `exp/formal-invariants`，基线 `06d4ca1d` = `origin/peroai` + `origin/ui-v3`，未上线、未推送）
- **验证工具链**：Z3 5.5.0 SMT 求解器（线性整数/实数算术 + 有界模型检测 BMC + 原生 IEEE-754 `Float64` 理论）+ Go 1.27 `go test` + Python 3 + Vitest 5.0
- **一键复现命令**：
  ```bash
  # 1. 运行全部 6 个域 32 条 Z3 形式化验证
  python formal/run_all.py
  # 2. 运行全部 Go 实证复现测试
  go test -v -count=1 -run "TestInvariant[ABC]|TestDomain[DE]" ./service ./model ./controller ./relay/helper ./relay/channel/claude ./relay/channel/openai
  # 3. 运行合作方返佣 Python 实证复现
  python formal/repro/repro_promo.py
  # 4. 运行前端缓存命中率边界 Vitest 实证
  cd web && bun run test -- src/features/usage-logs/lib/__tests__/cache-hit-rate.invariants.test.ts
  ```

## 全局统计总览

| 域 | 子系统范围 | 不变量数 | PROVED (UNSAT) | Confirmed Counterexample（真实代码缺陷） | Model Artifact（外层已拦截） |
|---|---|---:|---:|---:|---:|
| **A** | 计费与额度算术 | 5 | 1 (A1) | **4** (A2, A3, A4, A5) | 0 |
| **B** | 加密按币充值与订单状态机 | 5 | 2 (B1, B2) | **3** (B3, B4, B5) | 0 |
| **C** | Token 与 Channel 并发控制与权限边界 | 5 | 2 (C1, C2) | **3** (C3, C4, C5) | 0 |
| **D** | 协议净化与防泄露边界 | 6 | 2 (D4, D5) | **3** (D1, D2, D6) | 1 (D3) |
| **E** | 流式停止词状态机 | 5 | 1 (E1) | **3** (E2, E3, E4) | 1 (E5) |
| **F** | 推广活动、合作方返佣与缓存命中率边界 | 6 | 5 (F1, F2, F4, F5, F6) | **1** (F3) | 0 |
| **合计** | **6 大核心子系统** | **32** | **13** | **17** | **2** |

---

## 高危真实反例精选（优先关注）

1. **[E4] `chat_stop.go` 流式 `InjectTail` 覆写末帧 `delta.content` 导致静默丢字**：现网已上线的 rc47.35 中，即使根本未命中停止词，末帧已有内容会被尾缓冲直接覆盖（例：单帧 `"hello"` + `stop:["END"]` 实收 `"lo"`，永久丢掉 `"hel"`）。
2. **[B3] `ManualCompleteTopUp` 对 Creem 订单按 500,000 倍超额入账**：Creem 的 `Amount` 已是 quota 单位，管理员手动补单时未按渠道分流，再乘 `QuotaPerUnit` 放大 50 万倍。
3. **[C3] 自动健康检查恢复静默重新启用被管理员手动禁用的渠道**：`tryUpdateChannelStatus` 仅阻断 `AutoDisabled` 覆写 `ManuallyDisabled`，未阻断 `Enabled`。
4. **[C5] `AllowUserQuotaQuery=false` 在旧版 OpenAI 兼容接口被绕过**：`/v1/dashboard/billing/subscription` 与 `/usage` 未检查 Token 级余额查询开关。
5. **[D1 / D2 / D6] JSON 重复键绕过协议净化白名单**：`SanitizeCompatibleChatUsage`、`ProjectClaudeMessage` 与 `ClaudeUsageForClient` 在 first-key-wins 与 last-key-wins 之间存在分歧，可走私非白名单上游私有字段。
6. **[A2 / A3 / A4] 计费表达式与记账分裂**：`SmokeTestExpr` 可放行能结算负额度的表达式；Kiro 零 token 正 credit 扣费后被 `hasBillableUsage()` 跳过记账；Claude 未显式标 `UsageSemantic` 时 tiered 结算丢失 5m/1h 缓存写入。
7. **[F3] `openprice/monthly.py` 负净消费月无结转导致跨月超额返佣**。

---


# 形式化隐式不变量验证报告 — 域 A / 域 B / 域 C

- **目标代码库**：`peroai`（分支 `exp/formal-invariants`）
- **求解器环境**：Z3 5.5.0（`formal-venv`）+ Go 1.27 实证复现测试
- **覆盖范围**：
  - **域 A**：计费与额度算术（`formal/domain_a_billing.py`，5 条不变量）
  - **域 B**：加密按币充值与订单状态机（`formal/domain_b_topup.py`，5 条不变量）
  - **域 C**：Token 与 Channel 并发控制与权限边界（`formal/domain_c_concurrency.py`，5 条不变量）
- **总计**：**15 条不变量** — **5 条 `PROVED (UNSAT)`**，**10 条 `COUNTEREXAMPLE (SAT)`**，其中 **10/10 均经真实 Go 代码单元测试实证确认为 `Confirmed Counterexample`（真实代码缺陷）**，0 条 Model Artifact。

---

## 1. 总表

| ID | 域 | 不变量名称 | Z3 结果 | 真实代码判定 | 核心源码位置 | 实证测试 |
|---|---|---|---|---|---|---|
| A1 | A | BillingSession 预扣/补扣/结算/退款余额守恒 | `PROVED (UNSAT)` | 已证成立（模型假设内） | `service/billing_session.go:47-200`, `service/funding_source.go:42-75` | — |
| A2 | A | SmokeTestExpr 放行的 tiered_expr 结算非负性 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `setting/billing_setting/tiered_billing.go:210-238`, `pkg/billingexpr/settle.go:28-39`, `common/quota_math.go:86-100` | `service.TestInvariantA2_SmokeTestedExprCanSettleNegativeQuota` |
| A3 | A | Kiro 按 credit 结算扣费与 `hasBillableUsage()` 记账一致性 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `service/text_quota.go:76-81, 428-468`, `relay/channel/claude/relay-claude.go:109-135` | `service.TestInvariantA3_KiroZeroTokenCreditDivergesFromHasBillableUsage` |
| A4 | A | Claude 5m/1h 缓存写入拆分在 `BuildTieredTokenParams` 与 ratio 模式的一致性 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `service/tiered_settle.go:37-51`, `service/text_quota.go:244-246, 328-332, 390-398` | `service.TestInvariantA4_ClaudeUntaggedUsageDropsCacheWriteSplit` |
| A5 | A | 付费模型微小请求最低 1 quota 扣费下限一致性（ratio vs tiered_expr） | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `service/text_quota.go:381-385, 428-438`, `pkg/billingexpr/settle.go:37-38` | `service.TestInvariantA5_TieredPaidMicroRequestRoundsToZeroQuota` |
| B1 | B | 加密按币充值拆单反套利性与 `<1 quota` 截断误差界 | `PROVED (UNSAT)` | 已证成立（模型假设内） | `controller/topup_crypto_usd.go:203-228` | — |
| B2 | B | Epay 订单状态机至多入账一次与终态吸收性（K=5 BMC） | `PROVED (UNSAT)` | 已证成立（模型假设内） | `model/topup.go:208-240, 250-308, 524-597`, `service/topup_expire.go:31-42` | — |
| B3 | B | `ManualCompleteTopUp` 与各支付渠道回调 `Recharge*` 入账额度一致性 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `model/topup.go:560-566, 632-636`, `controller/topup_creem.go:117-126` | `model.TestInvariantB3_ManualCompleteCreemOvercredits500000x` |
| B4 | B | `ManualCompleteTopUp` 对已成功订单幂等重试无幽灵日志副作用 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `model/topup.go:534-596` | `model.TestInvariantB4_ManualCompleteIdempotentEmitsPhantomLog` |
| B5 | B | `QuotaDisplayTypeTokens` 模式下 Epay 实付金额与入账额度成正比 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `controller/topup.go:158-186, 202-211, 356-365` | `controller.TestInvariantB5_TokensDisplayEpayOverchargesTruncatedFraction` |
| C1 | C | 无 `default` 分组不变量（`requireTokenGroup` 禁止创建/修改为 `""` 或无倍率 `default`） | `PROVED (UNSAT)` | 已证成立（模型假设内） | `controller/token.go:148-168`, `service/group.go:14-56` | — |
| C2 | C | `PatchToken` 修改非额度字段不覆盖并发扣费与未触碰字段 | `PROVED (UNSAT)` | 已证成立（模型假设内） | `controller/token.go:751-878`, `model/token.go:410-460` | — |
| C3 | C | 手动禁用渠道在自动失败与自动恢复（健康检查）并发下不被改写 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `model/channel.go:808-885`, `service/channel.go:50-58, 89-100`, `controller/channel-test.go:963-966` | `model.TestInvariantC3_AutoRecoveryReEnablesManuallyDisabledChannel` |
| C4 | C | Token 额度 CAS 在 ABA（扣费 + 并发补额）下拒绝过期编辑 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `controller/token.go:617-633, 855-878`, `model/token.go:423-425` | `controller.TestInvariantC4_PatchTokenQuotaCAS_ABA` |
| C5 | C | `AllowUserQuotaQuery=false` 在所有 Token 鉴权余额接口均不泄露用户账户余额 | `COUNTEREXAMPLE (SAT)` | **Confirmed Counterexample** | `controller/token.go:352-368`, `controller/billing.go:11-108`, `router/dashboard.go:16-21` | `controller.TestInvariantC5_BillingSubscriptionLeaksUserQuotaWhenSwitchOff` |

---

## 2. 域 A：计费与额度算术（`formal/domain_a_billing.py`）

### A1 — `PROVED (UNSAT)`：BillingSession 预扣/补扣/结算/退款余额守恒
- **形式化公式**：设初始余额 $(B_0, T_0)$，预扣 $p \ge 0$、补扣目标 $g \ge 0$、实耗 $a \ge 0$。有效预扣 $p_{\text{eff}} = \text{ite}(\text{trusted}, 0, p)$，补扣差额 $\Delta_r = \text{ite}((\neg \text{trusted} \lor \text{reqAvail}) \land g > p_{\text{eff}}, g - p_{\text{eff}}, 0)$，总预扣 $P = p_{\text{eff}} + \Delta_r$。结算后 $B_s = B_0 - P - (a - P)$，退款后 $B_r = B_0 - P + P$。证明 $\forall B_0, T_0, p, g, a \ge 0: (B_0 - B_s = a) \land (T_0 - T_s = a) \land (B_r = B_0) \land (T_r = T_0)$。
- **模型假设**：单次请求在 `WalletFunding` 上无中途 DB/网络部分失败；不含订阅多步回滚异常。

### A2 — `COUNTEREXAMPLE (SAT)`（Confirmed）：SmokeTestExpr 放行的表达式可结算为负额度（倒送余额）
- **形式化公式**：存在线性表达式 $\text{cost} = w_p p + w_c c + w_{cr} cr + w_{cc} cc$ 满足 `SmokeTestExpr` 的全部 7 组测试向量均 $\ge 0$，但在合法运行时输入 $(p, c, cr, cc \ge 0)$ 下 $\text{QuotaRound}(\text{cost}/10^6 \cdot 500000 \cdot r) < 0$。
- **Z3 反例**：`w_p = 2, w_c = -1/2, w_cr = 0, w_cc = 0, p = 2499, c = 10000, group_ratio = 1` → `ActualQuotaAfterGroup = -1`。
- **根因**：`setting/billing_setting/tiered_billing.go:210-218` 的 7 个 smoke 向量全部满足 $p \ge c$ 且 $cc = 0$；同时 `pkg/billingexpr/settle.go:38` 调用 `common.QuotaRoundChecked` 仅钳位到 `[MinInt32, MaxInt32]`（`common/quota_math.go:93`），`SettleBilling`（`service/billing.go:65-90`）也未校验 `actualQuota >= 0`，导致负结算值反向给用户钱包加钱。
- **Go 复现输出**（`service/billing_invariants_abc_test.go`）：
  `[A2 CONFIRMED] SmokeTestExpr passed for "tier(\"default\", p * 2 - c * 0.5)", runtime (p=2499,c=10000) settled to ActualQuotaAfterGroup=-1`

### A3 — `COUNTEREXAMPLE (SAT)`（Confirmed）：Kiro 零 token 正 credit 结算与 `hasBillableUsage()` 记账分裂
- **形式化公式**：要求 $\text{settled\_quota} > 0 \implies \text{hasBillableUsage}() = \text{true}$。
- **Z3 反例**：`is_kiro = True, prompt_tokens = 0, completion_tokens = 0, credits = 3/500000, fixed_price = False` → `settled_quota = 1`，但 `hasBillableUsage() = False`。
- **根因**：`PostTextConsumeQuota`（`service/text_quota.go:428-468`）先通过 `TryTieredSettle` 将 kiro 的 `u("credits") * 250000` 写入 `summary.Quota` 并始终执行 `SettleBilling(ctx, relayInfo, summary.Quota)` 实际扣减钱包；但 `hasBillableUsage()`（`service/text_quota.go:76-81`）只检查 `FixedPriceBilling || TotalTokens > 0 || (IsClaudeUsageSemantic && cache>0) || !ToolCallSurchargeQuota.IsZero()`，未检查 `ProviderUsage` 或 `summary.Quota > 0`。当上游返回 `credits > 0` 且 `TotalTokens == 0` 时，系统实际扣了费，却跳过 `UpdateUserUsedQuotaAndRequestCount` 与 `UpdateChannelUsedQuota`，并在日志写入 `"nothing was charged"`。
- **Go 复现输出**：
  `[A3 CONFIRMED] kiro credits=0.05 with TotalTokens=0 => summary.Quota=6250 (charged by SettleBilling), but hasBillableUsage()=false (skips used_quota & logs 'nothing was charged')`

### A4 — `COUNTEREXAMPLE (SAT)`（Confirmed）：Claude 未显式标记 `UsageSemantic` 时 `BuildTieredTokenParams` 丢弃 5m/1h 缓存写入计费
- **形式化公式**：当 `isClaudeUsageSemantic == true`（由 `RelayFormatClaude` 推导）时，要求 `BuildTieredTokenParams` 产出的 `(CC, CC1h)` 与 `calculateTextQuotaSummary` 一致。
- **Z3 反例**：`is_claude_semantic = True, usage_semantic_tagged = False, cache_total = 0, split_5m = 1, split_1h = 1` → ratio 路径计费 `(1, 1)`，tiered 路径归零 `(0, 0)`。
- **根因**：`service/text_quota.go:244-246, 390-398` 在 `usage.UsageSemantic == ""` 且 `RelayFormat == RelayFormatClaude` 时推断 `summary.IsClaudeUsageSemantic = true` 并传入 `BuildTieredTokenParams(billingUsage, summary.IsClaudeUsageSemantic, ...)`；但 `service/tiered_settle.go:41` 错误地以 `if usage.UsageSemantic == "anthropic"` 而非参数 `isClaudeUsageSemantic` 作为守卫，导致未显式填 `UsageSemantic` 的 Claude 路径跳过 `NormalizeCacheCreationSplit`，丢弃全部 `cc1h`（且当 `CacheCreationTokensTotal == 0` 时连 `cc` 与 `Len` 也一并漏计）。
- **Go 复现输出**：
  `[A4 CONFIRMED] IsClaudeUsageSemantic=true, UsageSemantic="": summary has 5m=1000/1h=2000 (ratio Quota=8100), but BuildTieredTokenParams produced CC=0, CC1h=0, Len=100`

### A5 — `COUNTEREXAMPLE (SAT)`（Confirmed）：付费 `tiered_expr` 模型微小请求四舍五入至 0 额度（缺失 1-quota 保底）
- **形式化公式**：对严格正价格（如 `$0.10/1M` 输入、`$0.40/1M` 输出，`groupRatio = 1.0`）与 $p + c > 0$，要求结算额度 $\ge 1$（与 ratio 模式 `service/text_quota.go:383-385` 保持一致）。
- **Z3 反例**：`p = 1, c = 0` → `quota_float = 0.05` → `QuotaRound(0.05) = 0`。
- **根因**：`calculateTextQuotaSummary` 在 `service/text_quota.go:383-385` 为 ratio 模式实施了 `!ratio.IsZero() && summary.Quota == 0 => summary.Quota = 1` 保底；但 `PostTextConsumeQuota`（`service/text_quota.go:433`）直接用 `tieredQuota` 覆盖 `summary.Quota` 且未施加非零最低 1-quota 保底，使低价模型短请求（如 $p \le 9$ tokens @ $0.10/1M）可反复免费白嫖。
- **Go 复现输出**：
  `[A5 CONFIRMED] p=1, c=0 at $0.10/1M input: ratio mode charges 1 quota, tiered_expr settles to 0 quota`

---

## 3. 域 B：加密按币充值与订单状态机（`formal/domain_b_topup.py`）

### B1 — `PROVED (UNSAT)`：加密按币充值拆单反套利与 `<1 quota` 误差界
- **形式化公式**：设 $f(n) = \lfloor n \cdot r \cdot 500000 / (P \cdot g) \rfloor$，其中 $n_1, n_2 \ge 1, r \in [3, 15], P \cdot g > 0$。证明 $f(n_1) + f(n_2) \le f(n_1 + n_2)$ 且 $0 \le \text{exact}(n) - f(n) < 1$。
- **模型假设**：同一汇率快照下（忽略 30 分钟 stale cache 期间的外部汇率波动）、精确十进制运算（`shopspring/decimal`）。

### B2 — `PROVED (UNSAT)`：Epay 订单状态机至多入账一次与终态吸收性（K=5 BMC）
- **形式化公式**：对 `Pending(0), Expired(1), Success(2), Failed(3)` 四个状态及 `{RechargeEpay, ManualCompleteTopUp, ExpireStaleEpayTopUps, UpdatePendingTopUpStatus(Failed)}` 四类动作的任意长度 $\le 5$ 交错序列，证明始终满足 $\text{credits}_t \le 1$、$st_t = \text{Success} \iff \text{credits}_t = 1$、且 `Success` 与 `Failed` 均为吸收终态（且 `Expired` 仍可由延迟回调或管理员补单转入 `Success` 而不丢单）。
- **模型假设**：`lockForUpdate(tx)` 提供行级串行化，`ExpireStaleEpayTopUps` 的条件更新 `WHERE status = 'pending'` 具备原子性。

### B3 — `COUNTEREXAMPLE (SAT)`（Confirmed）：`ManualCompleteTopUp` 补单 Creem 订单导致 500,000 倍超额入账
- **形式化公式**：对全部 5 类订单（epay_fiat、epay_crypto、stripe、creem、waffo），要求 `manual_credit == webhook_credit`。
- **Z3 反例**：`provider = 3 (creem), amount = 500000, money = 1, credit_quota = 0` → `webhook_credit = 500000`，`manual_credit = 250000000000`。
- **根因**：`controller/topup_creem.go:119` 创建 Creem 订单时 `Amount` 直接存储 quota 单位（如 $1 = 500,000），`RechargeCreem`（`model/topup.go:633`）直接按 `topUp.Amount` 入账；但 `ManualCompleteTopUp`（`model/topup.go:560-566`）仅对 `PaymentProviderStripe` 做了分支，其余渠道（含 Creem）全部落入 `topUp.epayCreditQuota()`，将 `Amount` 再次乘以 `QuotaPerUnit`（500,000），导致 500,000 倍超发（或大额直接触发 `MaxWalletQuota` 溢出报错而无法补单）。
- **Go 复现输出**（`model/topup_invariants_abc_test.go`）：
  `[B3 CONFIRMED] Creem $1 order (Amount=500000): RechargeCreem credited 500000, ManualCompleteTopUp credited 250000000000 (500000x over-credit!)`

### B4 — `COUNTEREXAMPLE (SAT)`（Confirmed）：`ManualCompleteTopUp` 幂等重试写入 `user_id=0` 幽灵充值日志
- **形式化公式**：当 `initial_status == TopUpStatusSuccess` 时，要求事务外不再触发 `RecordTopupLog` 或 `syncCreditUserQuotaCache`。
- **Z3 反例**：`initial_status = 1 (Success), order_user_id = 1, order_quota = 1, tx_err = False` → `log_emitted = True` 且 `logged_user_id = 0, logged_quota = 0`。
- **根因**：`model/topup.go:547-549` 在事务内发现 `topUp.Status == TopUpStatusSuccess` 时直接 `return nil`，未像 `RechargeEpay`（`model/topup.go:270, 300`）那样设置 `alreadyDone` 标志；事务外第 594–595 行仅判断 `err != nil`，因而对零值 `userId=0, quotaToAdd=0` 无条件调用 `syncCreditUserQuotaCache(0, 0, ...)` 与 `RecordTopupLog(0, ...)`。
- **Go 复现输出**：
  `[B4 CONFIRMED] Idempotent ManualCompleteTopUp on Success order inserted phantom log: id=3 user_id=0 content="Administrator completed the order, amount added: ＄0.000000, payment amount: 0.000000"`

### B5 — `COUNTEREXAMPLE (SAT)`（Confirmed）：`QuotaDisplayTypeTokens` 模式下 Epay 实付按小数收费、入账按整美元截断
- **形式化公式**：在 `QuotaDisplayTypeTokens`（`Price=1, groupRatio=1, discount=1, QuotaPerUnit=500000`）下，要求 $|\text{payMoney}\cdot 500000 - \text{creditedQuota}| \le 5000$（允许 1 美分四舍五入）。
- **Z3 反例**：`req_amount = 999999, stored_amount = 1` → 用户按 `1.999998`（网关取整 `2.00`）付款，实际仅入账 `500,000` quota（损失 `499,999` quota）。
- **根因**：`getPayMoney`（`controller/topup.go:162-165, 183`）保留了 `req.Amount / QuotaPerUnit` 的精确小数并提交给支付网关；而 `getTopUpQuota`（`controller/topup.go:206`）与 `RequestEpay`（`controller/topup.go:360`）均通过 `.IntPart()` 向下截断为整单位美元存入 `topUp.Amount`，导致非整数倍 `QuotaPerUnit` 的请求被多收最高接近 $1 的差额。
- **Go 复现输出**（`controller/topup_invariants_abc_test.go`）：
  `[B5 CONFIRMED] QuotaDisplayTypeTokens reqAmount=999999: payMoney=1.999998 (gateway rounds to 2.00), storedAmount=1, creditedQuota=500000 (user loses 499999 quota!)`

---

## 4. 域 C：Token 与 Channel 并发控制与权限边界（`formal/domain_c_concurrency.py`）

### C1 — `PROVED (UNSAT)`：无 `default` 分组 Token 创建/修改不变量
- **形式化公式**：当 `GroupRatio` 不含 `"default"`（`has_ratio[default] == False`）时，无论用户自身 `user_group` 是否为 `"default"`，凡通过 `requireTokenGroup` 的请求必然满足 `req_group != ""`、`req_group != "default"`，且非 `"auto"` 分组必有倍率配置。
- **模型假设**：覆盖 `AddToken`、`UpdateToken`（非 `status_only`）、`PatchToken(Group != nil)`。

### C2 — `PROVED (UNSAT)`：`PatchToken` 非额度字段修改不覆盖并发扣费
- **形式化公式**：当 `PATCH /api/token/:id` 仅携带 `name`（`remain_quota`, `unlimited_quota`, `allow_user_quota_query` 均为 `nil`）时，即使读取与更新之间发生并发扣费 `spend > 0` 与并发修改其他字段，最终 `db_quota_final == quota_0 - spend` 且其他未触碰字段完整保留。
- **模型假设**：`model.UpdateTokenColumns` 仅对 `columns` map 中的键生成 `SET` 子句。

### C3 — `COUNTEREXAMPLE (SAT)`（Confirmed）：自动健康检查恢复可静默重新启用被管理员手动禁用的渠道
- **形式化公式**：一旦管理员将渠道设为 `ChannelStatusManuallyDisabled (2)`，任何自动状态变更（失败禁用 `3` 或自动恢复 `1`）均不得修改该渠道状态。
- **Z3 反例**：`snap_status = 3 (AutoDisabled), db_after_admin = 2 (ManuallyDisabled), auto_target = 1 (Enabled)` → 写入成功，DB 变为 `1 (Enabled)`。
- **根因**：`controller/channel-test.go:963-964` 用测试前快照 `channel.Status == AutoDisabled` 调用 `service.ShouldEnableChannel` 后触发 `service.EnableChannel` → `model.UpdateChannelStatus(id, "", ChannelStatusEnabled, "")`。但 `tryUpdateChannelStatus`（`model/channel.go:816, 830`）仅阻断 `status == ChannelStatusAutoDisabled && channel.Status == ChannelStatusManuallyDisabled`，**未阻断 `status == ChannelStatusEnabled`**！于是第 825 行重新读取 `previousStatus = 2`，第 863 行 CAS `WHERE id=? AND status=2` 反而命中并把渠道和 `abilities.enabled` 全部改为启用！
- **Go 复现输出**（`model/channel_invariants_abc_test.go`）：
  `[C3 CONFIRMED] Admin set status=2 (ManuallyDisabled), then automatic UpdateChannelStatus(Enabled) returned changed=true -> DB status=1 (Enabled), ability.enabled=true`

### C4 — `COUNTEREXAMPLE (SAT)`（Confirmed）：Token 额度 CAS 存在 ABA 覆盖漏洞
- **形式化公式**：若在表单读取与 `PATCH` 提交之间发生过扣费（`spend > 0`，`used_quota` 增长）与并发补额（`replenish > 0`），则过期 `PATCH` 的 CAS 必须拒绝（返回 `token_conflict`）。
- **Z3 反例**：`remain_0 = 100, used_0 = 0, spend = 1, replenish = 1, remain_new = 0` → `remain_mid = 100 == remain_0`，`cas_ok = True`。
- **根因**：`model/token.go:423-425` 的 `UpdateTokenColumns` 仅以 `WHERE remain_quota = ? AND unlimited_quota = ?` 作为 CAS 谓词，未包含 `used_quota` 或单调递增版本号（version），导致 `remain_quota` 经历 `100 -> 99 -> 100` 的 ABA 变化后过期写仍以 `RowsAffected = 1` 成功提交并覆盖并发修改。
- **Go 复现输出**（`controller/token_invariants_abc_test.go`）：
  `[C4 CONFIRMED] After ABA (remain 100->99->100, used 0->1), stale PATCH(expected=100, new=0) returned success=true; stored remain=0 used=1`

### C5 — `COUNTEREXAMPLE (SAT)`（Confirmed）：`AllowUserQuotaQuery=false` 在旧版 OpenAI 兼容余额接口被绕过
- **形式化公式**：当 `token.AllowUserQuotaQuery == false` 时，所有由 Token 鉴权的余额查询接口（`/api/usage/token/`、`/v1/dashboard/billing/subscription`、`/v1/dashboard/billing/usage`）均不得返回账户拥有者的用户级额度。
- **Z3 反例**：`endpoint = 1 (/v1/dashboard/billing/subscription), allow_user_quota_query = False, display_token_stat_enabled = False` → `discloses_user_quota = True`。
- **根因**：`controller/token.go:353` 在 `/api/usage/token/` 正确检查了 `token.AllowUserQuotaQuery`；但同属 API Key 鉴权（`router/dashboard.go:16-21`）的 `GetSubscription`（`controller/billing.go:11-69`）与 `GetUsage`（`controller/billing.go:71-108`）仅判断全局开关 `common.DisplayTokenStatEnabled`（默认 `true`，可被管理员设为 `false`），完全未检查 `token.AllowUserQuotaQuery`，因此在 `DisplayTokenStatEnabled == false` 时直接泄露账户总余额与已用额度。
- **Go 复现输出**（`controller/token_invariants_abc_test.go`）：
  `[C5 CONFIRMED] Token AllowUserQuotaQuery=false (token=$1): /api/usage/token/ hid user_quota, while /v1/dashboard/billing/subscription leaked hard_limit_usd=120.00 and /v1/dashboard/billing/usage leaked total_usage=2000.00 cents`

---

## 5. 复现命令汇总

```bash
# 运行域 A / B / C 全部 Z3 形式化验证脚本
formal-venv/Scripts/python.exe formal/domain_a_billing.py
formal-venv/Scripts/python.exe formal/domain_b_topup.py
formal-venv/Scripts/python.exe formal/domain_c_concurrency.py

# 运行域 A / B / C 全部 Go 实证复现测试
go test -v -run TestInvariantA ./service
go test -v -run TestInvariantB ./model ./controller
go test -v -run TestInvariantC ./model ./controller
```


---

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
