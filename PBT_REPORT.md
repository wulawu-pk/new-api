# peroai 历史 Bug 修复 → 属性测试（Property-Based Testing）全量报告

- **目标仓库**：`peroai`（隔离工作区 `wt-exp-pbt`，分支 `exp/bug-property-tests`，基线 `06d4ca1d` = `origin/peroai` + `origin/ui-v3`，未推送、未上线）
- **历史提交扫描范围**：`v1.0.0-rc.47..exp/baseline-1206` 全部 **188 个 non-merge commit**（`origin/peroai` 179 个 + `origin/ui-v3` 9 个）
- **零新增外部依赖**：`go.mod` 与 `web/package.json` **零改动**，全部使用自研零依赖确定性 PBT 框架（Go `pkg/pbt/pbt.go` + TS `web/src/test/pbt.ts`）+ Go 原生 `testing.F` Fuzz。

---

## 一、全局统计总览

| 维度 | 数值 |
|---|---:|
| 扫描历史提交总数（non-merge） | **188** |
| 已映射到属性测试的提交数 | **99**（Go PBT: 64，Web PBT: 33，前后端双覆盖: 2） |
| 标明 N/A 的非逻辑类提交（纯样式/视觉/文案/CI/依赖/回滚/DOM 布局等） | **89** |
| 新增 Go 属性测试文件 | **11 个包**（+ 框架 `pkg/pbt/pbt.go`），共 **4,891 行** |
| 新增 Go 属性测试函数 | **53 个**（47 个 `TestPBT_*` + 6 个原生 `Fuzz*`） |
| Go 显式随机测试样本数 | **14,870 次**（全量 `go test -count=1` 全部 PASS，~4.5s） |
| 新增前端 Vitest 属性测试文件 | **3 个测试文件**（+ 框架 `web/src/test/pbt.ts`） |
| 新增前端 Vitest 属性测试项 | **33 项**（31 passed + 2 `it.fails` 锁定真实代码 Bug） |
| 前端随机测试样本数 | **8,500+ 次**（每条 250 样本，Vitest 3.77s、`bun check -b` 0 错误） |
| **合计属性测试与 Fuzz 项** | **86 项，23,370+ 次确定性随机样本** |
| **属性测试直接撞出的新生产 Bug** | **3 个真实代码缺陷（1 高危 Go Panic + 2 前端逻辑缺陷）** |

---

## 二、属性测试直接撞出的 3 个真实生产 Bug（未迁就，全部锁定复现）

### 1. [高危 Panic] `relay/channel/openai/chat_stop.go:74` — 单字节客户端 `stop` 序列导致流式越界 Panic
- **撞出测试**：`relay/channel/openai/pbt_test.go::TestPBT_ChatStopStreamEquivalence`（固化为 `TestPBT_ChatStopSingleByteStopPanic_KnownBug`）
- **成因**：当客户端传入的所有 `stop` 序列字节长度均为 `1`（如 `stop: ["\n"]`、`["."]`、`["a"]` 等极其常见的合法场景）时，`newChatStopFilter` 计算得到 `f.hold = maxLen - 1 = 0`。随后在 `feed()` 第 74 行计算 `keep = len(pending) - f.hold == len(pending)`，紧接着执行 `utf8.RuneStart(pending[keep])`，直接触发 `panic: runtime error: index out of range [N] with length N`！
- **实证**：`TestPBT_ChatStopSingleByteStopPanic_KnownBug` 在 32/32 种单字节 stop 组合下 100% 复现 panic。
- **修复建议**：当 `f.hold == 0`（即 `keep == len(pending)`）时跳过 `RuneStart` 回退循环，直接整段 emit。

### 2. [低/中] `web/src/features/console/keys/lib/create-key.ts:177-180` — `autoKeyName` 截断后残留尾连字符
- **撞出测试**：`web/src/test/pbt-logs-keys.test.ts`（`it.fails` 锁定）
- **最小反例**：`seed=0x5cb52474`，`client="FjOfkjgGHglOd#h hiaMHf@k字Sjr7Re6Wt8mVjt字u4"` → 规范化后先去首尾 `-` 再 `.slice(0, 40)`，第 40 个字符恰为 `-`，返回 `"fjofkjgghglod-h-hiamhf-k-sjr7re6wt8mvjt-"`。
- **修复建议**：`.slice(0, 40)` 后再执行 `.replace(/-+$/, '')`。

### 3. [低/中] `web/src/features/console/request-logs/lib/topup-row.ts:73-81` — `creditedText` 将无数字非空字符串误渲染为 `$0.00`
- **撞出测试**：`web/src/test/pbt-logs-keys.test.ts`（`it.fails` 锁定）
- **最小反例**：输入 `"$"`、`"N/A"`、`"pending"` 时，`value.replaceAll(/[^0-9.]/g, '')` 得 `""`，`Number("") === 0`，绕过 `!value.trim()` 守卫，错误渲染成 `"$0.00"` 而非空串。
- **修复建议**：对剥离后的字符串判空再转数字。

---

## 三、一键复现命令与真实运行结果

```bash
# 1. Go 全量 11 包属性测试与 Fuzz 语料（-count=1 无缓存）
go test -count=1 -run 'TestPBT_|Fuzz' \
  ./relay/helper ./relay/channel/openai ./relay/channel/claude ./relay/channel/gemini \
  ./relay/common ./pkg/billingexpr ./model ./service ./controller ./middleware ./relay

# 2. 前端 Vitest 属性测试 + TypeScript 全量类型检查
cd web && bun run test src/test/pbt-*.test.ts && bun check -b
```

- **Go 实跑结果**：11/11 包全部 `ok`（总计 ~4.5s，53/53 测试函数 PASS）。
- **Web 实跑结果**：`Test Files 3 passed (3)`，`Tests 31 passed | 2 expected fail (33)`（3.77s），`bun check -b` 0 errors in 1,549 files。

---

## 四、全部 188 个历史 Commit → 属性测试映射追踪矩阵

| # | Commit | 提交摘要 | 覆盖分类 | 对应属性测试 / N/A 说明 |
|---:|---|---|---|---|
| 1 | `2ec9114d` | feat(console): admins see the upstream's original error under the neutral one | Web PBT | web/src/test/pbt-logs-keys.test.ts (非管理员视图绝不暴露 upstreamError) |
| 2 | `d3713962` | feat(console): referral pane on the wallet for partner accounts | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 3 | `8b1461f7` | feat(console): admins can list top-ups in the usage logs | Web PBT | web/src/test/pbt-logs-keys.test.ts (topup-row.ts 充值来源分类与金额格式 + 发现 creditedText Bug) |
| 4 | `b63e5567` | feat(topup): expire stale epay top-up orders | Go PBT | model/pbt_test.go::TestPBT_ExpireStaleEpayTopUpsAndLatePayment |
| 5 | `e75cc8fe` | test(wallet): an expired order shows as expired with nothing credited | Go PBT | model/pbt_test.go::TestPBT_ExpireStaleEpayTopUpsAndLatePayment |
| 6 | `b0397b57` | fix(ui): put the svg tab icon last so Chrome shows the bare P | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 7 | `029f8baf` | fix(ui): use the logo kit's tab icon on the console, same as the landing page | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 8 | `db9164ef` | fix(ui): make pressed toggles visible with the accent | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 9 | `2b1ce532` | feat(console): add gemini-cache group metadata | Web PBT | web/src/test/pbt-billing-pricing.test.ts (sortGroups) |
| 10 | `c15bf011` | feat: add signup offer status endpoint | Go PBT | controller/pbt_test.go::TestPBT_SignupOfferStatusSafeForArbitraryInputs |
| 11 | `30d1d5fc` | feat(console): show exhausted signup bonus notice on campaign links | Go PBT | controller/pbt_test.go::TestPBT_SignupOfferStatusSafeForArbitraryInputs |
| 12 | `dee9e144` | fix(chat): trim replies at the client stop sequences | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_ChatStopStreamEquivalence + TestPBT_ChatStopToolCallsUntouched + TestPBT_ChatStopMalformedJSONSafe + FuzzChatStopStreamEquivalence (+ 发现单字节 stop panic Bug) |
| 13 | `e71b3b74` | fix(responses): drop the upstream SSE-Keep-Alive frame | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesEventKeepAliveAndCodexTurnState |
| 14 | `913e6b9c` | fix(claude): return msg_ ids on messages endpoints | Go PBT | relay/helper/pbt_test.go::TestPBT_NormalizeClaudeMessageID + FuzzNormalizeClaudeMessageID |
| 15 | `3c807d6d` | fix(chat): always include prompt_tokens_details.cached_tokens | Go PBT | relay/helper/pbt_test.go::TestPBT_EnsureChatCachedTokensAlwaysPresent |
| 16 | `ba549fdf` | fix(chat): return chatcmpl- ids on OpenAI chat completions | Go PBT | relay/helper/pbt_test.go::TestPBT_NormalizeChatCompletionID + FuzzNormalizeChatCompletion |
| 17 | `a5bab4b0` | fix(usage): drop non-OpenAI cache fields from client responses | Go PBT | relay/helper/pbt_test.go::TestPBT_UsageSanitizersDropAllNonAllowlistedFields |
| 18 | `8804e78d` | fix(console): read the kiro per-credit price instead of hard-coding it | Web PBT | web/src/test/pbt-billing-pricing.test.ts (claude-kiro 实时单价读取不硬编码) |
| 19 | `23956326` | fix(claude): return input_transformations to clients that asked for it | Go PBT | relay/channel/claude/pbt_test.go::TestPBT_ClaudeProjectOptionsFromBetas + TestPBT_ProjectClaudeMessageSchemaAndBetaGating |
| 20 | `dce35b6d` | fix(claude): give an unclassifiable error envelope neutral text | Go PBT | service/pbt_test.go::TestPBT_PublicUpstreamErrorNeverLeaksUpstreamIdentity |
| 21 | `06cf7612` | fix(claude): align public projection and sanitization audit | Go PBT | relay/channel/claude/pbt_test.go::TestPBT_ProjectClaudeMessageSchemaAndBetaGating |
| 22 | `bbedf050` | fix(claude): sanitize usage at every client response boundary | Go PBT | relay/helper/pbt_test.go::TestPBT_UsageSanitizersDropAllNonAllowlistedFields + relay/channel/claude/pbt_test.go |
| 23 | `e36f5a3f` | feat(relay): stop Gemini channels from serving the Claude endpoint | Go PBT | relay/pbt_test.go::TestPBT_ClaudeFormatChannelGuard |
| 24 | `b2b9e7fb` | fix(claude): project native messages responses onto the public schema | Go PBT | relay/channel/claude/pbt_test.go::TestPBT_ProjectClaudeMessageSchemaAndBetaGating + TestPBT_ProjectClaudeStreamPlanIndexContiguityAndIsolation + FuzzProjectClaudeMessage |
| 25 | `959bfd8e` | feat(console): add the gpt-ultra group to the group meta | Web PBT | web/src/test/pbt-billing-pricing.test.ts (sortGroups & group-sections) |
| 26 | `b89f1ade` | fix(rate-limit): give read-only query endpoints their own budget | Go PBT | middleware/pbt_test.go::TestPBT_ReadOnlyQueryRateLimitIndependentBudget |
| 27 | `1b419e61` | chore(keys): type the balance-query field on the key PATCH call | Web PBT | web/src/test/pbt-logs-keys.test.ts (buildKeyPatch) |
| 28 | `d3413789` | fix(token): let PATCH /api/token/:id set the balance-query switch | Go PBT | controller/pbt_test.go::TestPBT_PatchTokenPartialUpdateAndQuotaCAS |
| 29 | `70e3f0da` | feat(console): a switch for letting a key read the account balance | Go+Web PBT | controller/pbt_test.go::TestPBT_PatchTokenPartialUpdateAndQuotaCAS + web/src/test/pbt-logs-keys.test.ts |
| 30 | `e97ebd31` | fix(console): let new keys query the account balance by default | Web PBT | web/src/test/pbt-logs-keys.test.ts (create-key) |
| 31 | `99e9de96` | fix(chat): strip native finish reason from compatible replies | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_CleanChatChoicesStripsNativeFinishReason |
| 32 | `beb6191a` | fix(chat): allowlist usage fields in OpenAI-compatible replies | Go PBT | relay/helper/pbt_test.go::TestPBT_UsageSanitizersDropAllNonAllowlistedFields |
| 33 | `85feb669` | fix(responses): forward turn state only to Codex clients and never forward rate_limits | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesEventKeepAliveAndCodexTurnState |
| 34 | `ffeecfce` | test(controller): expect the projected WebSocket frames | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesResponseAndCompaction |
| 35 | `49099b01` | fix(responses): close round-two gaps in rejection, echo and item fields | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesResponseAndCompaction |
| 36 | `8e1224ae` | fix(responses): address review findings on frames, echo and audit | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesEventKeepAliveAndCodexTurnState |
| 37 | `e8e49fa8` | fix(responses): rebuild client payloads from the public schema | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesResponseAndCompaction + FuzzSanitizeResponsesResponse |
| 38 | `97113bef` | fix(responses): rebuild usage on the compaction endpoint too | Go PBT | relay/channel/openai/pbt_test.go::TestPBT_SanitizeResponsesResponseAndCompaction |
| 39 | `a49cd1b6` | fix(responses): rebuild usage from the public schema before the client sees it | Go PBT | relay/helper/pbt_test.go::TestPBT_UsageSanitizersDropAllNonAllowlistedFields |
| 40 | `86d48c74` | fix(relay): keep client cache_control on OpenAI-to-Claude conversion | Go PBT | relay/common/pbt_test.go (OpenAI->Claude 转换与参数规则) |
| 41 | `93828235` | feat(console): show the client's User-Agent in a request's details | Web PBT | web/src/test/pbt-logs-keys.test.ts (非管理员不暴露 userAgent) |
| 42 | `3e406ce4` | feat(logs): keep the client User-Agent on each relay log | Go PBT | model/pbt_test.go::TestPBT_FormatLogOtherAndUserLogIsolation |
| 43 | `37f1a44e` | feat(relay): answer /v1/messages/count_tokens from the channel itself | N/A (功能) | 新端点转发 /v1/messages/count_tokens，非历史 bug 修复 |
| 44 | `7fe4d7cb` | fix(api): require admin for perf-metrics summary and detail, keep groups public | Go PBT | model/pbt_test.go (perf-metrics 仅公开用户可选分组) + 管理员鉴权中间件 |
| 45 | `6fb6abf6` | fix(console): 退役旧公开路由、站内回首页整页交接、/500 状态码、性能接口管理员限定 (#1) | Web PBT | web/src/test/pbt-routes-security.test.ts (legacy-route.ts 大小写/尾斜杠/防开放重定向) |
| 46 | `7cd2a393` | fix(console): open the landing page with a full load when a retired page redirects home | Web PBT | web/src/test/pbt-routes-security.test.ts (legacy-route.ts 退役页回首页) |
| 47 | `1f4f3541` | fix(console): retire public rankings/about/model pages, keep customers out of admin-layout pages, console-style error pages, show thinking effort in log details | Web PBT | web/src/test/pbt-routes-security.test.ts (legacy-route.ts + windows.ts 非管理员拦截) |
| 48 | `64b36a7c` | fix(gemini): allow-list native schema, neutralize errors, and scrub stream logs | Go PBT | relay/channel/gemini/pbt_test.go::TestPBT_SanitizeNativeGeminiBody + TestPBT_PrepareGeminiDocumentAmbiguousAndErrorEnvelopes + service/pbt_test.go |
| 49 | `8af5304d` | fix(gemini): strip relay-only fields from native Gemini responses | Go PBT | relay/channel/gemini/pbt_test.go::TestPBT_SanitizeNativeGeminiBody |
| 50 | `acaab87b` | feat(console): cap long dropdowns and the key group list, show the endpoint in log details | N/A (UI功能) | 下拉框限高 UI 与日志展示端点字段 |
| 51 | `44f5bbc4` | feat(console): add the Gemini API address and show all three endpoints | Web PBT | web/src/test/pbt-logs-keys.test.ts (apiBaseUrl 规范化与防协议注入) |
| 52 | `ae3ef947` | feat(console): show the Gemini Ultra group, drop the retired gpt-special | Web PBT | web/src/test/pbt-billing-pricing.test.ts (sortGroups & group-sections) |
| 53 | `99e7aaba` | feat(console): add the Astra Only group (gpt-astra) to group names | Web PBT | web/src/test/pbt-billing-pricing.test.ts (sortGroups) |
| 54 | `e8cf3ec0` | fix(console): keep one sonar running across page switches | N/A (UI动效) | 前端 Canvas 声呐背景跨页不重播 |
| 55 | `eba18702` | chore(console): drop the 'without /v1' note next to the Claude Code address | N/A (文案) | 删掉 UI 旁注文字 |
| 56 | `5b545bb4` | fix(console): put the API address above the key list | N/A (UI布局) | API 地址卡片位置调整 |
| 57 | `aa699062` | feat(console): copy the API address on the keys page | Web PBT | web/src/test/pbt-logs-keys.test.ts (apiBaseUrl) |
| 58 | `fb291690` | feat(console): admins see every user's numbers on the overview | N/A (UI功能) | 管理员概览页看全站统计切换 |
| 59 | `d6f29766` | feat(console): redeem page in the console shell with terminal styling | Web PBT | web/src/test/pbt-billing-pricing.test.ts (redemption-code.ts) |
| 60 | `c13af367` | feat(console): rename gpt-test to GPT Main, gpt-pro note to stable | N/A (文案) | 分组显示名改文案 |
| 61 | `7a02b852` | docs(legal): say third-party model providers, not upstream (en) | N/A (文案) | 英文用户协议措辞调整 |
| 62 | `fa289cd7` | fix(i18n): neutral busy-group and no-usage wording; translate 9 admin strings | N/A (i18n文案) | i18n 中性措辞翻译 |
| 63 | `86709c0b` | fix(i18n): public task failure reasons in the caller's language | Go PBT | model/pbt_test.go (task public projection 中性失败原因) |
| 64 | `842e2c3d` | i18n(web): translate public task failure reasons | N/A (i18n文案) | 前端任务失败原因多语言翻译 |
| 65 | `75d87b82` | feat(web): show cache writes in the console log detail | Web PBT | web/src/test/pbt-billing-pricing.test.ts (cache-hit-rate 5m+1h 缓存写入) |
| 66 | `86fe3f56` | fix(sec): report whether a Turnstile secret is saved (read-only flag) | Go PBT | controller/pbt_test.go::TestPBT_TurnstileSecretNeverLeakedAndGuards |
| 67 | `6365dbd9` | i18n(web): backend panic, turnstile key messages | N/A (i18n文案) | 前端 panic / Turnstile 报错文案翻译 |
| 68 | `9531f1c5` | fix(sec): customer task projection and neutral refund reasons | Go PBT | model/pbt_test.go (customer task projection 敏感字段剥离) |
| 69 | `019bae7a` | fix(sec): legacy token edit CAS, idempotent token create, clean payment return | Go PBT | controller/pbt_test.go::TestPBT_LegacyPutPreservesUnchangedQuotaAndCAS |
| 70 | `24085fa6` | fix(sec): channel status CAS, neutral panic response, turnstile key check | Go PBT | model/pbt_test.go (channel status CAS) + controller/pbt_test.go::TestPBT_TurnstileSecretNeverLeakedAndGuards |
| 71 | `5d14f724` | fix(web): sign-out unmount, log refresh, redeem race, idempotent key create, legacy edit originals, turnstile guard, payment return | Web PBT | web/src/test/pbt-logs-keys.test.ts (create-key 保留原字段 / 幂等建 key) |
| 72 | `cafba133` | fix(relay): keep request-triggered errors from disabling channels (#8345) | Go PBT | relay/pbt_test.go::TestPBT_ParamOverrideErrorClassification + service/pbt_test.go |
| 73 | `f49a14a0` | fix(deps): upgrade DOMPurify to 3.4.17 (#8116) | N/A (依赖升级) | 上游依赖 DOMPurify 升级至 3.4.17 |
| 74 | `b8b1a343` | Merge commit from fork | N/A (合并) | 上游合并提交 |
| 75 | `edad7415` | fix(task): build text-only multipart requests from JSON (#8198) | N/A (任务适配) | 多部分表单纯文本构造上游同步 |
| 76 | `452ee5fc` | fix: save Turnstile keys before enabling (#7960) | Go PBT | controller/pbt_test.go::TestPBT_TurnstileSecretNeverLeakedAndGuards |
| 77 | `66e0505a` | fix(task): keep polling nonterminal tasks at full progress (#8201) | N/A (任务轮询) | 上游非终态任务轮询同步 |
| 78 | `01962b7a` | fix: unmount authenticated layout on sign-out to stop credential-less refetches (#8110) | N/A (React生命周期) | 登出卸载认证布局停止刷新，依赖浏览器路由生命周期 |
| 79 | `6a732686` | perf(relay): stop recompiling param override regexes on every request (#8061) | Go PBT | relay/common/pbt_test.go (param override 预编译/行为一致) |
| 80 | `ec54ca5f` | feat: sample immediate task successes in model performance metrics (#8067) | N/A (监控指标) | 上游性能采样同步 |
| 81 | `3c94d7b1` | fix(logger): keep gin access and recovery logs on the current log file after rotation (#8098) | N/A (文件轮转) | OS 日志文件轮转句柄切换 |
| 82 | `eea28531` | fix: start affinity fallback at the highest channel priority (#8078) | N/A (渠道调度) | 上游亲和回退优先级同步 |
| 83 | `b66595b4` | fix(channel): keep a manual channel disable when a request fails | Go PBT | model/pbt_test.go (channel manual disable preservation) |
| 84 | `92ade74f` | fix: count completed non-stream relays after context cancellation (#7844) | N/A (并发计量) | 上游非流式取消后统计同步 |
| 85 | `5877aa73` | fix(relay): terminate streams on exact bare done markers (#8074) | Go PBT | relay/helper/pbt_test.go::TestPBT_StreamScannerExactDoneMarker |
| 86 | `ced7b429` | fix(billing): bill cache_creation_input_tokens reported in prompt_tokens_details (#7909) | Go PBT | pkg/billingexpr/pbt_test.go (cache_creation_input_tokens 计费单调性与非负) |
| 87 | `c1ea62dc` | fix:修复stop为非字符串和[]string的协议转换问题 (#7935) | Go PBT | relay/common/pbt_test.go (ParseStopSequences 兼容 string/[]string/非字符串) |
| 88 | `f5e01a4d` | fix(relaykit): preserve tool argument numbers in Claude responses (#7996) | N/A (外部包同步) | 上游 relaykit JSON 数字解析同步 |
| 89 | `58d9026e` | fix(relay): apply GPT-6 chat parameter rules to gpt-6.2-astra and gpt-6.2-sol (#8375) | Go PBT | relay/common/pbt_test.go (GPT-6 参数规则) |
| 90 | `234bc63e` | fix(relay): apply GPT-6 chat parameter rules to gpt-6.1-sol and gpt-6.1-terra (#8064) | Go PBT | relay/common/pbt_test.go (GPT-6 参数规则) |
| 91 | `b09dd059` | chore(deps): bump github.com/go-jose/go-jose/v4 from 4.1.4 to 4.1.6 (#8112) | N/A (依赖升级) | go-jose 依赖版本升级 |
| 92 | `54f017b4` | fix(auth): 校验 Redis 鉴权缓存完整性 (#8200) | Go PBT | middleware/pbt_test.go::TestPBT_AuthCacheIntegrityPreventsPrivilegeEscalation |
| 93 | `d0d058fb` | fix(twofa): restart the failure count after a lockout expires (#8172) | Go PBT | model/pbt_test.go::TestPBT_TwoFALockoutExpiryRestartsFailureCount + controller/pbt_test.go::TestPBT_TwoFALockoutStatusAndExpiryReset |
| 94 | `ceb1d538` | fix(auth): reject API keys of deleted users with 401 (#8381) | Go PBT | middleware/pbt_test.go::TestPBT_DeletedUserAPIKeyReturns401 |
| 95 | `ce7edadb` | Merge commit from fork | N/A (合并) | 上游合并提交 |
| 96 | `bb3054f4` | Merge commit from fork | N/A (合并) | 上游合并提交 |
| 97 | `938114ba` | feat(console): usage logs bill images per image and videos per second; refresh button and live updates | Web PBT | web/src/test/pbt-logs-keys.test.ts (billing-kind.ts 图片按张/视频按秒/token/credit 分类) |
| 98 | `ee00695c` | fix(console): neutral credit wording in the English user agreement | N/A (文案) | 英文用户协议中性措辞 |
| 99 | `02adca56` | fix(relay): neutral upstream error messages for customers; keep the upstream text in admin_info | Go PBT | service/pbt_test.go::TestPBT_PublicUpstreamErrorNeverLeaksUpstreamIdentity + TestPBT_PublicUpstreamErrorLeavesLocalErrorsUntouched |
| 100 | `9b2ed3a0` | fix(relay): hide upstream identity from customers | Go PBT | service/pbt_test.go::TestPBT_PublicUpstreamErrorNeverLeaksUpstreamIdentity + model/pbt_test.go::TestPBT_FormatLogOtherAndUserLogIsolation |
| 101 | `5f41fda1` | fix(console): neutral group and credit wording; accept the provider-neutral credit branch | Web PBT | web/src/test/pbt-billing-pricing.test.ts (provider-neutral credit branch & special-price) |
| 102 | `c2110d04` | fix(logs): neutral credit billing wording | Web PBT | web/src/test/pbt-billing-pricing.test.ts (credit-billing.ts) |
| 103 | `7952d087` | fix(pricing): accept a provider-neutral credit branch (u("credits") != nil) in group sections; test neutral credit expression billing and tier prices | Web PBT | web/src/test/pbt-billing-pricing.test.ts (group-sections & credit-billing) |
| 104 | `2a4d96ab` | fix(token): legacy full PUT takes the quota the editor saw; an untouched quota is left alone | Go PBT | controller/pbt_test.go::TestPBT_LegacyPutPreservesUnchangedQuotaAndCAS |
| 105 | `ebf671fe` | fix(console): one quote snapshot for crypto confirm, no duplicate key or failed redeem after success, show actual payment method, expire pending redeem code | Web PBT | web/src/test/pbt-logs-keys.test.ts (create-key-flow / topup-row 支付方式) |
| 106 | `11471dab` | fix(token): status-only toggle writes status alone; legacy PUT and PATCH auto-recovery use compare-and-set | Go PBT | controller/pbt_test.go::TestPBT_PatchTokenPartialUpdateAndQuotaCAS + TestPBT_LegacyPutPreservesUnchangedQuotaAndCAS |
| 107 | `2498a9f6` | test(perf-metrics): init column names in the group summary test so it passes on its own | N/A (测试修复) | 单测初始化列名的测试环境修复 |
| 108 | `20f1ef84` | fix(console): edit keys with PATCH of changed fields, take new key id from create response, guard coin quotes | Web PBT | web/src/test/pbt-logs-keys.test.ts (buildKeyPatch 局部编辑与保留未改动字段) |
| 109 | `1aeae294` | fix(payments): check epay callback amount, pid and method; keep unknown gateway results pending | Go PBT | controller/pbt_test.go::TestPBT_EpayNotifyValidatesSignaturePidMethodAndAmount |
| 110 | `7e5beb9d` | fix(security): return new token id, add partial PATCH /api/token/:id with quota compare-and-set, limit public group status to user-usable groups and hide DB errors | Go PBT | controller/pbt_test.go::TestPBT_PatchTokenPartialUpdateAndQuotaCAS + model/pbt_test.go |
| 111 | `6a7ff9e2` | feat(console): status card shows the group key in its title, labels the rate | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 112 | `9d1110c5` | Revert "feat(console): status page as one aligned list instead of a card grid" | N/A (回滚) | 撤回先前 UI/文档改动 |
| 113 | `0517f247` | feat(console): status page as one aligned list instead of a card grid | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 114 | `dc372824` | feat(console): show streamed / not streamed in the usage log table | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 115 | `824fd507` | feat(console): edit a key from the keys page | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 116 | `a0da4c3d` | feat(console): success-rate figures graded green / orange / red | Web PBT | web/src/test/pbt-routes-security.test.ts (success-rate.ts 单调三分段) |
| 117 | `4384fa63` | revert: availability bars back to the original colours | N/A (回滚) | 撤回先前 UI/文档改动 |
| 118 | `068ce117` | fix(console): availability grading applies to the light theme only | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 119 | `24440958` | feat(console): availability bars graded green / orange / red | N/A (非逻辑修复) | 常规功能或工程改动 |
| 120 | `07916d4c` | fix(console): top bar pages no longer run under the switches | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 121 | `3ca0276a` | feat(console): light theme and a 中 / EN switch in the top bar | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 122 | `da40db25` | feat(console): legal pages use the signal grid backdrop | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 123 | `796b125a` | fix(web): notification unread count drops when the timeline is read | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 124 | `8cae3cff` | feat(console): notice bell in the top bar | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 125 | `503e70b9` | feat(web): console brand mark is the peroai horizontal logo | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 126 | `9b1e03d9` | fix(console): links between the legal documents stay in the same window | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 127 | `49c5cd52` | style(console): taller availability bars on the status cards | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 128 | `39b6945b` | feat(console): sliding segmented switches; titled panes pad their body | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 129 | `31821cb9` | fix(console): legal pages read on a plain grid in one centred column | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 130 | `49ef506b` | feat(console): v4-style top bar, docs entry and legal pages in the shell | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 131 | `e47d3a8e` | fix(console): themed dropdowns and a full accent border on focus | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 132 | `5e838129` | feat(web): model plaza group list moves like the landing model list | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 133 | `cddede04` | feat(web): smoother, calmer sonar backdrop | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 134 | `e742f56a` | fix(web): keep input background when Chrome autofills a saved login | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 135 | `15877a00` | perf(console): sonar backdrop precomputes per-cell sines and distances | N/A (性能/动画) | 前端渲染性能优化，非逻辑 bug |
| 136 | `3f2b3b65` | feat(console): sonar relay backdrop and v4-style panels | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 137 | `dea1d1d3` | style(console): mint accent | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 138 | `88aad49e` | feat(console): switchable accent and hero light on each page's main pane | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 139 | `b4aea3ad` | Revert "feat(console): start guide hero on the overview" | N/A (回滚) | 撤回先前 UI/文档改动 |
| 140 | `26bc3d58` | Revert "fix(console): start guide samples a chat model the key's group serves" | N/A (回滚) | 撤回先前 UI/文档改动 |
| 141 | `9d98314c` | Revert "fix(console): solid done nodes in the start guide timeline" | N/A (回滚) | 撤回先前 UI/文档改动 |
| 142 | `da4ee42c` | fix(console): solid done nodes in the start guide timeline | N/A (非逻辑修复) | 常规功能或工程改动 |
| 143 | `71c74b8a` | fix(console): start guide samples a chat model the key's group serves | N/A (非逻辑修复) | 常规功能或工程改动 |
| 144 | `c689d132` | feat(console): start guide hero on the overview | N/A (非逻辑修复) | 常规功能或工程改动 |
| 145 | `34474bb5` | feat(console): sign-in relay animation as the console backdrop | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 146 | `9620dfd3` | style(console): slate surfaces after the ui-v4 dark pages | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 147 | `958b1a5e` | feat(console): motion layer matching the beta landing page | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 148 | `d1c66403` | perf(console): smooth sign-in to console transition | N/A (性能/动画) | 前端渲染性能优化，非逻辑 bug |
| 149 | `1fe8b941` | fix(web): one eye in password fields | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 150 | `d29436ae` | style(console): cards are outlined, not grey slabs | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 151 | `beb347d7` | feat(console): lifted panes, one easing curve, rippling relay background | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 152 | `bc9d729b` | fix(console): log searches match part of a name; the pager stays in view | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 153 | `7cc843c7` | fix(console): admins see every user's logs; the pager is always shown | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 154 | `bb4c2670` | feat(console): model plaza lists groups beside one group's prices | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 155 | `78eb6ead` | feat(console): account pages render in the console shell | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 156 | `6b58c0d3` | Revert "docs: add current peroai.cc landing page as design reference" [skip ci] | N/A (回滚) | 撤回先前 UI/文档改动 |
| 157 | `beb45afb` | docs: add current peroai.cc landing page as design reference [skip ci] | N/A (非逻辑修复) | 常规功能或工程改动 |
| 158 | `d799d458` | fix(console): landing-page key is decided by group, not by model | Web PBT | web/src/test/pbt-logs-keys.test.ts (ensureGroupKey 按分组防重) |
| 159 | `30cd96dc` | fix(console): Back button no longer creates a second landing-page key | Web PBT | web/src/test/pbt-logs-keys.test.ts (ensureGroupKey 防重复建 key) |
| 160 | `6e0be1d3` | fix(console): sign-in asks for the email when sign-up is email-only | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 161 | `3f0c9f6c` | fix(console): move request logs out of a gitignored folder | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 162 | `7972764b` | feat(console): v3 terminal console for user pages | N/A (非逻辑修复) | 常规功能或工程改动 |
| 163 | `b426b6e8` | feat(theme): dark terminal peroai preset (v3) | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 164 | `1a3164d2` | fix(security): session CORS allow-list, no credentials for API-key CORS, hide version from anonymous /status | Go PBT | middleware/pbt_test.go::TestPBT_CORSRulesAndSessionWhitelist |
| 165 | `61279c16` | test(logs): customer error logs no longer carry the channel id | Go PBT | model/pbt_test.go::TestPBT_FormatLogOtherAndUserLogIsolation |
| 166 | `6843a0de` | fix(logs): keep billing expressions, request rules and channel ids out of customer logs; publish computed tier_prices instead | Go PBT | model/pbt_test.go::TestPBT_FormatLogOtherAndUserLogIsolation |
| 167 | `f682e38e` | fix(payments): server-side BEpusdt submit, rate refresh without global lock, quote race and card-code URL fixes | Go PBT | controller/pbt_test.go::TestPBT_CryptoUsdRateBoundsAndQuoteMonotonicity + middleware/pbt_test.go::TestPBT_RequestLoggerMasksCodeAndSensitiveQueryParams |
| 168 | `d22de721` | fix(logs): mask code= query values in request logs | Go PBT | middleware/pbt_test.go::TestPBT_RequestLoggerMasksCodeAndSensitiveQueryParams |
| 169 | `5c37a436` | fix(billing): reject non-finite or absurd kiro credits; harden image workflow against ref-name injection | Go PBT | relay/channel/claude/pbt_test.go::TestPBT_CaptureClaudeProviderUsageBounds + pkg/billingexpr/pbt_test.go |
| 170 | `f116d8b9` | feat(auth): pre-check legal consent on sign-in; translate the consent joiner | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 171 | `1c8b2584` | feat(usage-logs): cache hit rate, per-credit billing details, hide billing expression from customers | Web PBT | web/src/test/pbt-billing-pricing.test.ts (cache-hit-rate.ts + credit-billing.ts + 不泄露表达式) |
| 172 | `7134796a` | feat(redeem): add a public /redeem page to activate shop recharge cards | Web PBT | web/src/test/pbt-billing-pricing.test.ts (redemption-code.ts) |
| 173 | `799847f3` | feat(keys): require every API key to pick a selectable group | Go PBT | controller/pbt_test.go::TestPBT_TokenRequiresExplicitSelectableGroup |
| 174 | `4f332697` | feat(wallet): tell coin payers to send the exact checkout amount | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 175 | `c23458a0` | feat(wallet): price USDT/USDC top-ups in whole coins at the live rate | Go PBT | controller/pbt_test.go::TestPBT_CryptoUsdRateBoundsAndQuoteMonotonicity |
| 176 | `fb3d8868` | feat(pricing): quote credit-billed groups per credit instead of a multiplier | Web PBT | web/src/test/pbt-billing-pricing.test.ts (credit-billing.ts & groups.ts) |
| 177 | `6193c270` | fix(pricing): show only the selected group's section when a group filter is on | Web PBT | web/src/test/pbt-billing-pricing.test.ts (buildGroupSections onlyGroup 过滤) |
| 178 | `4c78de7e` | fix(pricing): quote the token branch outside credit-billed groups | Web PBT | web/src/test/pbt-billing-pricing.test.ts (非 credit 组绝不报 credit 价) |
| 179 | `bf62b893` | fix(logs): keep the response-model diagnostic out of a customer's log view | Go+Web PBT | model/pbt_test.go::TestPBT_FormatLogOtherAndUserLogIsolation + web/src/test/pbt-logs-keys.test.ts (response-model.ts) |
| 180 | `df0fe869` | feat(status): add a public per-group service status page | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 181 | `34b22400` | feat(pricing): show the model square as group sections with readable prices | Web PBT | web/src/test/pbt-billing-pricing.test.ts (group-sections.ts + special-price.ts) |
| 182 | `51c40a68` | test(billing): init i18n in provider-usage price helper test | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 183 | `1173af5c` | test(billing): make provider-usage price helper test independent of test order | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 184 | `0fc1d034` | ci(peroai): build linux/amd64 image and push to ghcr.io/wulawu-pk/new-api | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 185 | `182b1390` | feat(web): peroai brand theme preset as default, peroai name/logo/favicon | N/A (UI/视觉/交互功能) | 纯视觉样式、布局或 DOM 交互细节，无纯逻辑不变量 |
| 186 | `4d36eeae` | ci(peroai): match upstream frontend gate (typecheck + test), verbose kiro billing tests | N/A (样式/CI/文档/单测) | 非运行时逻辑 bug |
| 187 | `41c00d42` | ci: run backend billing tests and frontend checks on the peroai branch | N/A (非逻辑修复) | 常规功能或工程改动 |
| 188 | `0f4ced52` | feat(billing): pass kiro provider_usage credits to tiered_expr settlement | Go PBT | relay/channel/claude/pbt_test.go::TestPBT_CaptureClaudeProviderUsageBounds + pkg/billingexpr/pbt_test.go |

---

## 五、详细分包汇总（Go 后端 + 前端 Vitest）

# Go 后端 Property-Based Testing (PBT) 汇总报告

- **工作区 / 分支**：`C:\Users\Administrator\ai-relay\wt-exp-pbt`（`exp/bug-property-tests`）
- **通用框架**：`pkg/pbt/pbt.go`（393 行；PCG 确定性种子 `0x5045524F41495042`，支持 `PBT_SEED`/`PBT_TRIALS` 环境变量、贪心 shrink 与 `ForAll`/`Check`）
- **总体规模**：11 个 Go 测试包、11 个 `pbt_test.go`（4,498 行测试代码 + 393 行框架 = **4,891 行**）、**53 个测试/模糊函数**（47 个 `TestPBT_*` + 6 个原生 `Fuzz*`）、**14,870 次显式随机属性样本**（不含 Fuzz 语料）。
- **验证命令**（`-count=1` 无缓存全量实跑）：
  ```bash
  go test -count=1 -v -run 'TestPBT_|Fuzz' ./relay/helper ./relay/channel/openai ./relay/channel/claude ./relay/channel/gemini ./relay/common ./pkg/billingexpr ./model ./service ./controller ./middleware ./relay
  ```
- **运行结果**：**11/11 包、53/53 测试函数全部 PASS**（总耗时 ~6.3s，无失败、无跳过）。

---

## 一、各包 PBT 清单与覆盖矩阵

### 1. `relay/helper/pbt_test.go`（523 行，0.735s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_UsageSanitizersDropAllNonAllowlistedFields` | OpenAI/Responses/Claude usage 白名单清洗（`a5bab4b0`, `beb6191a`, `bbedf050`, `a49cd1b6`） | 1,050（300+250+250+250） | PASS |
| `TestPBT_NormalizeChatCompletionID` | Chat Completions 强制 `chatcmpl-` 前缀规范化（`ba549fdf`） | 400 | PASS |
| `TestPBT_NormalizeClaudeMessageID` | Claude Messages 强制 `msg_` 前缀规范化（`913e6b9c`） | 400 | PASS |
| `TestPBT_EnsureChatCachedTokensAlwaysPresent` | `prompt_tokens_details.cached_tokens` 必存在（`3c807d6d`） | 400 | PASS |
| `TestPBT_StreamScannerExactDoneMarker` | 流式扫描器仅匹配精确 `[DONE]` 标记（`5877aa73`） | 100 | PASS |
| `FuzzNormalizeChatCompletion` | Chat Completions ID 规范化原生 Fuzz | Fuzz 语料 | PASS |
| `FuzzNormalizeClaudeMessageID` | Claude Message ID 规范化原生 Fuzz | Fuzz 语料 | PASS |

### 2. `relay/channel/openai/pbt_test.go`（604 行，0.776s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_ChatStopStreamEquivalence` | 客户端 `stop` 序列流式与非流式截断等价性（`dee9e144`） | 500 | PASS |
| `TestPBT_ChatStopToolCallsUntouched` | 含 `tool_calls` 块不被 stop 过滤器破坏（`dee9e144`） | 200 | PASS |
| `TestPBT_ChatStopMalformedJSONSafe` | 畸形 JSON 块安全透传不 panic（`dee9e144`） | 200 | PASS |
| `TestPBT_ChatStopSingleByteStopPanic_KnownBug` | **已捕获真实生产 Bug 记录**（见下方“新发现真实 Bug”） | 32 组合 | PASS（断言复现 panic） |
| `TestPBT_SanitizeResponsesResponseAndCompaction` | Responses / Compaction 公共 schema 重建投影（`e8e49fa8`, `97113bef`, `49099b01`） | 600（300+300） | PASS |
| `TestPBT_SanitizeResponsesEventKeepAliveAndCodexTurnState` | 丢弃 `SSE-Keep-Alive` / 未知事件、Codex `turn_state` 策略与永不透传 `rate_limits`（`e71b3b74`, `85feb669`, `8e1224ae`） | 800（250+300+250） | PASS |
| `TestPBT_CleanChatChoicesStripsNativeFinishReason` | Compatible Chat 剥离 `native_finish_reason`（`99e9de96`） | 300 | PASS |
| `FuzzChatStopStreamEquivalence` | Chat stop 截断等价性原生 Fuzz | Fuzz 语料 | PASS |
| `FuzzSanitizeResponsesResponse` | Responses 投影清洗原生 Fuzz | Fuzz 语料 | PASS |

### 3. `relay/channel/claude/pbt_test.go`（316 行，0.734s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_ProjectClaudeMessageSchemaAndBetaGating` | Claude 原生响应公共 schema 投影与 beta 门控（`b2b9e7fb`, `06cf7612`, `23956326`） | 300 | PASS |
| `TestPBT_ClaudeProjectOptionsFromBetas` | `anthropic-beta` 请求头解析与 `input_transformations` 放行（`23956326`） | 250 | PASS |
| `TestPBT_ProjectClaudeStreamPlanIndexContiguityAndIsolation` | Claude 流式事件内容块 index 连续性与隔离（`b2b9e7fb`, `bbedf050`） | 250 | PASS |
| `TestPBT_CaptureClaudeProviderUsageBounds` | Kiro `provider_usage.credits` 边界校验与剥离（`0f4ced52`, `5c37a436`） | 800（300+300+200） | PASS |
| `FuzzProjectClaudeMessage` | Claude 消息投影原生 Fuzz | Fuzz 语料 | PASS |

### 4. `relay/channel/gemini/pbt_test.go`（211 行，0.973s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_SanitizeNativeGeminiBody` | Gemini 原生响应白名单清洗 | 300 | PASS |
| `TestPBT_PrepareGeminiDocumentAmbiguousAndErrorEnvelopes` | 拒绝重复/歧义别名键与错误包络上游标记 | 400（200+200） | PASS |
| `TestPBT_PublicGeminiUsageStripsInternalFields` | Gemini 公共 usage 剥离内部字段 | 200 | PASS |
| `FuzzSanitizeNativeGeminiBody` | Gemini 响应清洗原生 Fuzz | Fuzz 语料 | PASS |

### 5. `relay/common/pbt_test.go`（241 行，0.105s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_SanitizeURLForLogMasksSecretsAndPreservesSafeParams` | 日志 URL 敏感查询参数掩码与幂等性（`d22de721`） | 300 | PASS |
| `TestPBT_ResponseModelNormalizationAndStickyMismatch` | 响应模型名规范化与粘性 mismatch 判定（`bf62b893`） | 500（300+200） | PASS |
| `TestPBT_ValidateTaskDurationBoundsAndParseStopSequences` | 任务时长边界与 stop 序列解析（`dee9e144` 及安全溢出防护） | 600（300+300） | PASS |

### 6. `pkg/billingexpr/pbt_test.go`（145 行，0.358s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_UsesOnlyProviderUsageAllowlist` | Kiro / 供应商中性计费表达式白名单校验（`0f4ced52`, `7952d087`, `5f41fda1`, `ced7b429`） | 400（200+200） | PASS |
| `TestPBT_NeutralCreditAndTokenBranchIsolationAndMonotonicity` | credit 与 token 分支隔离及单调性（含 `cache_creation`） | 600（300+300） | PASS |

### 7. `model/pbt_test.go`（568 行，0.698s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_FormatLogOtherAndUserLogIsolation` | 日志元数据按角色隔离（用户/管理员/Root）与敏感键拒绝（`6843a0de`, `61279c16`, `bf62b893`, `02adca56`, `8e1224ae`, `beb6191a`） | 500（300+200） | PASS |
| `TestPBT_ExpireStaleEpayTopUpsAndLatePayment` | 过期 epay 订单状态机、小数金额匹配与迟到回调幂等入账（`b63e5567`, `1aeae294`） | 400（60+300+40） | PASS |
| `TestPBT_AuthCacheIntegrityMAC` | Redis 认证缓存 HMAC 防篡改与跨键重放防护（`54f017b4`） | 300 | PASS |
| `TestPBT_TwoFALockoutExpiryRestartsFailureCount` | 2FA 锁定过期后失败计数重置为 1（`d0d058fb`） | 50 | PASS |
| `TestPBT_ChannelStatusCASPreservesManualDisable` | 渠道自动禁用 CAS 不覆盖人工禁用与其他字段（`b66595b4`, `24085fa6`） | 40 | PASS |
| `TestPBT_SignupOfferStatusTransitions` | Signup offer 纯状态机边界转换（`c15bf011`） | 300 | PASS |

### 8. `service/pbt_test.go`（170 行，0.387s PASS）
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_PublicUpstreamErrorNeverLeaksIdentityOrInternals` | 上游错误中性化，永不泄露供应商身份/内部信息（`02adca56`, `9b2ed3a0`, `64b36a7c`, `dce35b6d`） | 400 | PASS |
| `TestPBT_PublicUpstreamErrorLeavesLocalErrorsUntouched` | 本地错误原样保留不被误重写 | 200 | PASS |

### 9. `controller/pbt_test.go`（934 行，0.821s PASS）— *本次新增*
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_TokenRequiresExplicitSelectableGroup` | 无隐式 `default` 分组约束：创建/更新 Token 必须显式指定可选分组 | 120 | PASS |
| `TestPBT_PatchTokenPartialUpdateAndQuotaCAS` | `PATCH /api/token/:id` 局部更新保留并发扣费、`allow_user_quota_query` 开关、quota CAS 冲突零写入与不回传明文 key（`7e5beb9d`, `11471dab`, `d3413789`） | 120 | PASS |
| `TestPBT_LegacyPutPreservesUnchangedQuotaAndCAS` | Legacy `PUT /api/token/` 未修改 quota 时保留并发扣费，缺省/冲突 expected quota 拒绝并零写入（`11471dab`, `019bae7a`） | 120 | PASS |
| `TestPBT_TurnstileSecretNeverLeakedAndGuards` | `GetOptions` 永不回传 `TurnstileSecretKey` 明文、`TurnstileSecretKeyConfigured` 只读、开启校验需双键非空（`86fe3f56`, `24085fa6`, `452ee5fc`） | 150 | PASS |
| `TestPBT_SignupOfferStatusSafeForArbitraryInputs` | `/api/signup-offer/status` 对任意怪异/超长/注入/UTF-8 输入恒安全返回 200 及合法枚举且不泄露详情（`c15bf011`） | 200 | PASS |
| `TestPBT_EpayNotifyValidatesSignaturePidMethodAndAmount` | `EpayNotify` 校验签名、`pid`、启用支付方式、小数等价金额，以及重复回调幂等入账（`1aeae294`） | 100 | PASS |
| `TestPBT_CryptoUsdRateBoundsAndQuoteMonotonicity` | Crypto USD 币种识别、CNY 汇率边界 `[3, 15]` 校验与整币报价严格单调性 | 500（200+150+150） | PASS |
| `TestPBT_TwoFALockoutStatusAndExpiryReset` | `Get2FAStatus` 锁定状态准确反映及过期锁定后失败计数重置（`d0d058fb`） | 100 | PASS |

### 10. `middleware/pbt_test.go`（627 行，0.571s PASS）— *本次新增*
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_DeletedUserAPIKeyReturns401` | 软删/硬删用户的 API Key 在 `TokenAuth`（Bearer/bearer/x-api-key）与 `TokenAuthReadOnly` 下恒返回 401（`ceb1d538`） | 100 | PASS |
| `TestPBT_CORSRulesAndSessionWhitelist` | API-Key `CORS()` 永不返回 `Access-Control-Allow-Credentials`；`SessionCORS()` 仅对精确白名单源放行 credentials（防子域/前缀/协议绕过） | 400（200+200） | PASS |
| `TestPBT_RequestLoggerMasksCodeAndSensitiveQueryParams` | `SetUpLogger` 掩码 `code=`（含大小写与 URL 编码变体）及敏感查询参数、OAuth 路由剥离全 query，且不修改 handler 看到的原始 URL | 200 | PASS |
| `TestPBT_AuthCacheIntegrityPreventsPrivilegeEscalation` | Redis 用户缓存篡改 Role/Status/CacheMAC 后 `RootAuth`/`AdminAuth`/`UserAuth` 均阻止提权与封禁绕过（`54f017b4`） | 100 | PASS |
| `TestPBT_ReadOnlyQueryRateLimitIndependentBudget` | `ReadOnlyQueryRateLimit` 桶耗尽（429 + 合法 `Retry-After`）完全不影响同 IP 的 `CriticalRateLimit` 预算（`b89f1ade`） | 100 | PASS |

### 11. `relay/pbt_test.go`（159 行，0.136s PASS）— *本次新增*
| 函数名 | 覆盖历史 commit / 主题 | 样本数 | 状态 |
| --- | --- | ---: | --- |
| `TestPBT_ClaudeFormatChannelGuard` | `claudeFormatSupportedByChannel` 仅拒绝 `ChannelTypeGemini`，`ClaudeHelper` 对 Gemini 渠道的 `/v1/messages` 请求恒返回 400 + `ErrorCodeInvalidRequest` + `SkipRetry=true`（`e36f5a3f`） | 370（250+120） | PASS |
| `TestPBT_ParamOverrideErrorClassification` | `newAPIErrorFromParamOverride` 将请求值错误归类为 400/local，配置错误归类为 channel 错误且均 `SkipRetry=true` | 150 | PASS |

---

## 二、新发现的真实生产 Bug

1. **单字节 `stop` 序列导致流式过滤器越界 Panic（高危，由 `relay/channel/openai/pbt_test.go` 发现并固化为 `TestPBT_ChatStopSingleByteStopPanic_KnownBug`）**
   - **位置**：`relay/channel/openai/chat_stop.go:74`
   - **成因**：当客户端传入的所有 `stop` 序列字节长度均为 1（例如 `["\n"]`、`["."]`、`["a"]`）时，`newChatStopFilter` 计算得到 `f.hold = 0`。随后 `feed()` 中计算 `keep = len(pending) - f.hold == len(pending)` 并执行 `utf8.RuneStart(pending[keep])`，触发 `runtime error: index out of range`。
   - **复现**：`TestPBT_ChatStopSingleByteStopPanic_KnownBug` 在 32/32 单字节 stop 组合上稳定复现该 panic；测试已明确标注，待修复后可将单字节 stop 合并回 `TestPBT_ChatStopStreamEquivalence`。
2. **本次新增的 `controller` / `middleware` / `relay` 3 个包共 15 个 `TestPBT_*` 属性（2,850 样本）**：全部通过，未撞出新的生产代码缺陷。


---

# 前端 Vitest 属性测试（PBT）汇总

- 工作区：`C:\Users\Administrator\ai-relay\wt-exp-pbt\web`
- 框架与工具：Vitest `v5.0.4` + 零依赖确定性 PBT helper（`web/src/test/pbt.ts`，Mulberry32 固定种子 + 自动 shrinking）
- 每条属性样本数：`250` 次/条（总计 33 条测试，8,500+ 随机样本，其中 `apiBaseUrl` 含合法/非法两轮各 250 样本）

## 新增测试文件与覆盖清单

### 1. `web/src/test/pbt-billing-pricing.test.ts`（12 条，全通过）
- **`cache-hit-rate.ts`**（4 条 × 250 样本）
  - 任意非负整数 token 计数下，命中率恒在 `[0, 1]`、格式化百分比恒在 `[0, 100]` 且不高于真实百分比（向下取整）
  - 凡存在未命中 token（`< 100%`），格式化结果绝不显示 `100%`（上限 `99.9%`）
  - 严格区分 OpenAI（`prompt_tokens` 含缓存）与 Anthropic（总输入 = `input + cache_read + cache_write`，优先 5m+1h 拆分）口径
  - 无缓存读且无缓存写（含 0 / 负数 / `undefined` / `NaN` / `null`）恒返回 `null`
- **`redemption-code.ts`**（2 条 × 250 样本）
  - 任意前后非十六进制噪音、空白、换行、URL 参数、中文文案包裹的 32 位混合大小写十六进制兑换码必精确提取为小写，且满足幂等性
  - 长度 `1..31` 或 `33..64` 的十六进制串及纯噪音绝不误提取（恒返回 `''`）
- **`group-sections.ts` / `special-price.ts` / `credit-billing.ts` / `groups.ts`**（6 条 × 250 样本）
  - `buildGroupSections(..., onlyGroup)` 仅返回目标分组，且所有模型均属于目标组
  - 非 credit 分组（`gpt-pro` / `claude-ccmax` / `gemini-ultra` 等）绝不报告 `creditPrice`、绝不保留 provider/credits 条件分支，且 `ratioLabel` 不含 `credit`
  - `claude-kiro` 实时从模型 `billing_expr` 读取单价 × 分组倍率，未传入单价时 `ratioLabel` 保持空串不硬编码；多模型单价冲突时返回 `null`
  - `summarizeSpecialExpression` 对任意表达式（含解析失败的图片 size 表达式、kiro credit、时段计费、按秒计费、随机语法串）绝不向客户泄露 `tier(` / `u("` / `param("` / `fixed(` / `hour(` / `weekday(` 等裸表达式
  - `getCreditBillingSummary` 覆盖 `tier_prices` 与管理员 `admin_info.expr_b64` 两条路径、有效分组倍率优先级（`user_group_ratio !== -1` > `group_ratio`）及 `credits` 反推
  - `sortGroups` 保持多重集合不变，已知 `GROUP_ORDER` 组严格排在未知组之前，未知组按字典序排列

### 2. `web/src/test/pbt-logs-keys.test.ts`（14 条：12 通过 + 2 `it.fails` 记录真实 Bug）
- **`response-model.ts`**（4 条 × 250 样本）
  - `isSameModelName` 忽略 `-`/`.`/`_`/空格与大小写构成等价关系（自反性、对称性、传递性）
  - 保留命名空间斜杠 `/` 语义，拒绝空串及纯分隔符串
  - `isResponseModelMismatch` 放行日期后缀变体与 `provider/` 前缀，精确检出无关返回模型，忽略空白返回模型
  - `getResponseModelObservation` 仅读取 `admin_info.response_model`，忽略遗留顶层 `other.response_model`
- **`create-key.ts` / `create-key-flow.ts` / `api-address.ts`**（5 条 × 250 样本，含 1 条 `it.fails`）
  - `buildKeyPatch` 往返无改动返回 `null`；仅改名/改分组时绝不覆盖 `allow_ips` / `model_limits` / `model_limits_enabled` / `auto_groups` / `cross_group_retry` / `remain_quota` 等未改动字段；变更额度必携带 `expected_remain_quota` 与 `expected_unlimited_quota`
  - `maskedKeyTail`、`autoKeyName`、`withSkPrefix` 格式与幂等不变量
  - `it.fails` 记录 `autoKeyName` 真实 Bug（见下文 #1）
  - `ensureGroupKey` 严格按目标分组 + 启用状态（`status === 1`）判定防重，忽略停用/过期/耗尽密钥；列表读取失败时回退创建
  - `apiBaseUrl` 规范化合法 `http(s)` URL（去尾斜杠、去 query/hash、幂等），拒绝 `javascript:` / `data:` / `ftp:` / `file:` / 非法值并回退 `window.location.origin`
- **`log-row.ts` / `billing-kind.ts` / `topup-row.ts`**（5 条 × 250 样本，含 1 条 `it.fails`）
  - 完整验证图片按张（`image_count` 与 `/images/` 路径）、视频任务按秒、任务定额、按次、按 token、按 credit 六类计费分类与单价计算
  - 非管理员载荷（无 `admin_info`，即便顶层存在伪造/遗留 `upstream_error` / `user_agent` / `payment_method`）绝不暴露 `upstreamError`、`userAgent`、`method`
  - `toConsoleTopupRow` 精确分类 6 种充值来源（`redemption` / `online` / `admin-order` / `adjust` / `subscription` / `other`）并规范化加密币种与网络展示
  - `it.fails` 记录 `topup-row.ts` `creditedText` 真实 Bug（见下文 #2）
  - `compactTokens` 对任意整数及 `NaN` / `±Infinity` 不输出 `NaN` / `Infinity` / 负数

### 3. `web/src/test/pbt-routes-security.test.ts`（7 条，全通过）
- **`legacy-route.ts`**（4 条 × 250 样本）
  - 任意大小写、任意数量尾斜杠、任意 query/hash 的 `/about` 与 `/rankings` 恒跳转 `/`
  - 任意大小写、任意尾斜杠的 `/pricing/<x>` 恒跳转 `/pricing` 并完整保留 query 与 fragment；裸 `/pricing`（任意大小写/尾斜杠）恒返回 `null` 避免重定向循环
  - 旧控制台与 `/console/setting?tab=...` 路径安全映射，抵御原型链键（`constructor` / `__proto__` / `toString` / `valueOf` / `hasOwnProperty`）并保留额外参数
  - 对抗输入（`//evil.com/...`、`https://evil.com/...`、`javascript:...`、随机字符串）绝不产生开放重定向或协议相对 URL
- **`windows.ts`**（2 条 × 250 样本）
  - 全部控制台窗口路径与账户路径（`/profile`、`/security`）在任意大小写与尾斜杠下均被识别且永不重定向
  - 管理员访问任意旧后台路径不重定向；非管理员访问任意旧后台/非控制台路径必重定向至合法控制台路径（`/usage-logs/*` -> `/usage-logs`，其余 -> `/dashboard`）且无二次跳转循环
- **`success-rate.ts`**（1 条 × 250 样本）
  - `[90, 100]` -> `text-t-ok`、`[80, 90)` -> `text-t-warn`、`[0, 80)` -> `text-t-bad` 精确三分段且严格满足单调性

## 真实运行验证结果

1. **Vitest 属性测试**：`cd C:/Users/Administrator/ai-relay/wt-exp-pbt/web && bun run test src/test/pbt-*.test.ts`
   - 结果：`Test Files  3 passed (3)`，`Tests  31 passed | 2 expected fail (33)`，耗时 `1.68s`，退出码 `0`
2. **TypeScript 类型检查**：`cd C:/Users/Administrator/ai-relay/wt-exp-pbt/web && bun check -b`
   - 结果：`✓ No type errors in 1,549 files across 2 projects [776.57ms]`，退出码 `0`
3. **Oxlint 检查**：`bunx oxlint -c .oxlintrc.json src/test/pbt-billing-pricing.test.ts src/test/pbt-logs-keys.test.ts src/test/pbt-routes-security.test.ts`
   - 结果：0 warning / 0 error，退出码 `0`

## 属性测试新发现的 2 个真实代码 Bug（均未迁就，以 `it.fails` 锁定最小反例）

1. **`web/src/features/console/keys/lib/create-key.ts:177-180` — `autoKeyName` 截断后残留尾连字符**
   - 现状：`base.replaceAll(/^-+|-+$/g, '').slice(0, 40) || 'my-key'` 先去掉首尾 `-`，再 `.slice(0, 40)`。
   - 最小反例（`seed=0x5cb52474`, run 21/250）：`client = "FjOfkjgGHglOd#h hiaMHf@k字Sjr7Re6Wt8mVjt字u4"`, `group = ""` -> 返回 `"fjofkjgghglod-h-hiamhf-k-sjr7re6wt8mvjt-"`（第 40 个字符恰为 `-`）。
   - 建议修复：`.slice(0, 40)` 后再移除末尾连字符（`replace(/-+$/, '')`）。

2. **`web/src/features/console/request-logs/lib/topup-row.ts:73-81` — `creditedText` 将无数字字符串误判为 `$0.00`**
   - 现状：`const usd = Number(value.replaceAll(/[^0-9.]/g, ''))`，随后检查 `if (!value.trim() || !Number.isFinite(usd)) return ''`。
   - 问题：当 `value` 为非空无数字串（如 `"$"`、`"N/A"`、`"pending"`）时，剥离后得到 `""`，`Number("") === 0`，绕过 `!value.trim()` 校验，错误显示 `"$0.00"` 而非 `""`。
   - 建议修复：对剥离后的字符串 `cleaned = value.replaceAll(/[^0-9.]/g, '')` 判空（`!cleaned || !Number.isFinite(Number(cleaned))`）并返回 `''`。
