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
