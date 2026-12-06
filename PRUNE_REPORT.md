# peroai 代码库无破坏裁剪报告（`exp/delete-half`）

> 基线提交：`06d4ca1d`（`exp/delete-half` 分支）  
> 目标：在不破坏 peroai 任何现网功能、不删除保留模块测试的前提下，最大化安全裁剪未使用的上游代码与资源，并评估 50% 删除目标的真实边界。

---

## 1. 总览统计

| 指标 | 基线 (`06d4ca1d`) | 裁剪后 | 净变化 | 删减比例 |
|---|---:|---:|---:|---:|
| Git Tracked 文件数 | 2,890 | 2,184 | **-706** | **-24.43%** |
| 总行数（`\n` 计数） | 708,103 | 509,045 | **-199,058** | **-28.11%** |
| 前端生产构建 `web/dist` | 67,805,748 B (69M) | 61,014,001 B (63M) | -6,791,747 B | -10.02% |
| 前端主入口包 `index.*.js` | 5,339.4 kB (gzip 1,517.0 kB) | 2,003.0 kB (gzip 547.6 kB) | -3,336.4 kB (gzip -969.4 kB) | **-62.49% (-63.90% gzip)** |

### 按文件类型统计

| 类型 | 文件数变化 | 行数变化 | 删减比例 |
|---|---:|---:|---:|
| TypeScript (`.ts/.tsx`) | 1,549 → 1,143 (-406) | 315,287 → 238,020 (-77,267) | -24.5% |
| JSON (`.json`) | 56 → 44 (-12) | 76,946 → 15,700 (-61,246) | -79.6% |
| Go (`.go`) | 1,134 → 932 (-202) | 278,093 → 240,344 (-37,749) | -13.6% |
| Docs / YAML (`.md/.yml`) | 67 → 19 (-48) | 13,657 → 3,086 (-10,571) | -77.4% |
| JS (`.js/.mjs`) | 20 → 6 (-14) | 9,333 → 996 (-8,337) | -89.3% |
| Other | 64 → 40 (-24) | 14,787 → 10,899 (-3,888) | -26.3% |

---

## 2. 为何真实无破坏下限为 28.1% 而非 50%

在严格遵守以下两条底线的前提下：
1. **不破坏任何 peroai 现网功能与管理后台**（保留全部 4 类活跃渠道、relaykit 协议互转、jsplugin 运行时、动态计费表达式、BEpusdt/epay 充值、卡密、安全认证、以及全部管理后台页面）；
2. **不删除保留模块的单元测试凑数**；

裁剪后剩余 509,045 行的结构如下：

| 剩余部分 | 文件数 | 行数 | 占基线比例 | 说明 |
|---|---:|---:|---:|---|
| 前端业务代码 (`web:prod`) | 965 | 189,447 | 26.75% | v3 控制台 + 全部管理后台页面（system-settings 36K、channels 30K、usage-logs 14K、models 12K 等） |
| Go 业务代码 (`go:prod`) | 620 | 146,658 | 20.71% | OpenAI/Claude/Gemini/TaskPlugin 转发、relaykit 互转、计费、认证、管理后台 API、DB 模型与迁移 |
| Go 测试 (`go:tests`) | 321 | 95,505 | 13.49% | 核心后端测试（不得删除） |
| 前端测试 (`web:tests`) | 216 | 56,720 | 8.01% | 核心前端测试（不得删除） |
| 中英双语包 (`zh.json` + `en.json`) | 2 | 11,180 | 1.58% | 已清理 2,139 个无引用 key，仅保留现存代码引用键 |
| 锁文件与配置 (`go.sum` / `bun.lock` 等) | 60 | 9,535 | 1.35% | 依赖与构建配置 |

**结论**：仅「保留的 Go + 前端核心测试」就占基线 **21.5%**（152K 行），「全部后台管理界面 + v3 控制台」占 **26.8%**（189K 行），「核心后端转发/计费/DB」占 **20.7%**（147K 行）。在不砍掉管理后台或删测试的前提下，无法在不破坏现网功能的情况下达到 50%；若未来将后台管理页拆离为独立运维工具，则前端可再额外削减 ~130K–150K 行（整体逼近 ~48%–50%）。

---

## 3. 分模块裁剪清单

### A. 顶层非运行时资产（-33,599 行 / -82 文件）
- 删除上游 `docs/`（-15,997 行）、`.agents/`（-5,579 行）、`electron/`（-5,085 行）、`assets/`（-3,335 行）、`e2e/` + `bin/` + 多语种 `README.*.md`（-1,950 行）。
- 精简 `.github/`（-1,654 行）：仅保留 `peroai-ci.yml` 与 `peroai-image.yml`，移除上游模板和工作流。

### B. 后端 Go 裁剪（-44,619 行 / -211 文件）
- **内置 JS 任务插件 `plugins/`（-13,410 行 / -28 文件）**：移除 11 个内置厂商示例插件及其响应测试，保留 `plugins/embed.go` 轻量接口；**完整保留 `pkg/jsplugin` 与 `relay/channel/task/jsplugin` 运行时**以支持线上数据库中的 `supergpt-video`。
- **36 个未使用上游渠道适配器 `relay/channel/*`（-18,551 行 / -143 文件）**：仅保留 `openai`、`claude`、`gemini`、`task` 四个活跃适配器与 `relay/channel` 公共层。`relay.GetAdaptor` 对未启用类型安全返回 `nil`，并补齐 `controller/model.go` 与 `relay/responses_websocket.go` 的 `nil` 防护；保留全部 `constant.ChannelType*` 常量与数据库迁移兼容性。
- **未使用支付/订阅/部署/绘图/Codex/OAuth 模块（-12,658 行 / -40 文件）**：
  - 支付网关：移除 Stripe / Creem / Waffo / Waffo Pancake 控制器与服务，**完整保留 BEpusdt/epay 按币充值 (`topup.go` / `topup_crypto_usd.go`) 与卡密兑换**。
  - 订阅与签到：移除 `controller/subscription*.go`、`service/subscription_reset_task.go`、`controller/checkin.go`。
  - Midjourney & Playground & Uptime Kuma & Rankings & io.net 部署：移除 `pkg/ionet/`、`controller/deployment.go`、`relay/mjproxy_handler.go`、`controller/midjourney.go`、`service/midjourney.go`、`controller/playground.go`、`controller/uptime_kuma.go`、`service/rankings.go`（`/api/rankings` 保留 403 禁用 stub）。
  - Codex OAuth 专用服务：移除 `service/codex_*.go`，保留 `controller/codex_usage.go` 安全 400 stub。
  - 第三方 OAuth 提供商：移除 `oauth/{discord,github,linuxdo,oidc,telegram}.go`、`controller/{wechat,telegram}.go`，保留 `oauth/compat.go` 兼容错误哨兵，同步更新 `router/api-router.go` 与 `middleware/access_token_routes.go`（PAT 权限路由全覆盖校验通过）。

### C. 前端 Web 裁剪（-120,840 行 / -413 文件）
- **国际化裁剪 `web/src/i18n/`（-43,896 行 / -6 文件）**：
  - 删除 `fr.json`、`ja.json`、`ru.json`、`vi.json`、`zh-TW.json` 5 个未使用语种（-38,660 行），同步更新 `config.ts`、`languages.ts` 与测试。
  - 删除未引用的 `static-keys.ts`（-909 行），并在保留的 `zh.json` / `en.json` 中剔除 2,139 个在全仓库（含 Go 后端消息）均零引用的过期翻译键（-4,278 行），同时运行 `scripts/restore-obfuscated-i18n-key.mjs` 保持校验完整。
- **退役功能模块与路由（-45,989 行 / -219 文件）**：
  - 移除 `playground`、`chat`、`subscriptions`、`setup`、`system-info`、`system-update`、旧 `home`（保留 `/` 向静态首页 `reloadDocument` 交接逻辑）、旧 `dashboard/$section`（仅保留 v3 控制台复用的 `dashboard/api.ts` 和 `types.ts`）、以及 `components/ai-elements` 中 45 个仅被 playground 使用的组件（仅保留被渠道/插件引用的 `code-block.tsx`）。
- **基于静态 import 图谱清理零引用旧组件（-18,658 行 / -142 文件）**：
  - 清理已被 v3 终端控制台替换的旧版 `features/keys`、`features/pricing`、`features/wallet`、`features/profile`、`features/security`、`features/service-status`、`features/legal`、`features/auth` 及 `components/ui`、`components/layout` 死代码（零破坏引用）。
- **管理后台未使用子项裁剪（-12,297 行 / -46 文件）**：
  - `features/channels`：移除已删渠道的 `advanced-custom-editor-dialog`、`codex-usage-dialog`、`ollama-models-dialog`、`ollama-utils`。
  - `features/system-settings`：移除已关闭后端对应的 OAuth / Custom OAuth / Passkey / Checkin / Uptime Kuma / Chat Presets / Drawing / io.net / Waffo / Waffo Pancake 配置卡片。

---

## 4. 验证门禁结果

所有验证均在 `C:\Users\Administrator\ai-relay\wt-exp-prune` 真实执行：

| 验证项 | 命令 | 结果 | 备注 |
|---|---|---|---|
| Go 全量编译 | `go build ./...` | **PASS** | 0 errors |
| Go 静态检查 | `go vet ./...` | **PASS** | 0 issues |
| Go 核心包测试 | `relay/helper`, `relay/channel/{openai,claude,gemini,task/jsplugin}`, `relay`, `pkg/billingexpr`, `pkg/perf_metrics`, `pkg/jsplugin`, `model`, `router`, `service/authz`, `common/...`, `constant`, `setting/...`, `relaykit/...` | **ALL PASS** | 全部通过 |
| Go `controller` 核心测试 | `TestToken*`, `TestTopup*`, `TestEpay*`, `TestRedemption*`, `TestSignupOffer*`, `TestPerfMetrics*`, `TestAuditRoleSnapshot*`, `TestSecurityAndOperationEvents*`, `TestChannelOwnerName*` | **ALL PASS** | Windows 已知基线环境问题：`*DatabaseMatrix` / `middleware.TestAccessAndPanicLogsFollowLogRotation` 的 SQLite/log `TempDir RemoveAll` 文件锁、`relay/channel` 2 条 HTTP/2 loopback GOAWAY、`service.TestObserveChannelAffinityUsageCacheByRelayFormat_MixedMode` 均在裁剪前基线同现 |
| 前端 TypeScript 全量检查 | `cd web && bun check -b` | **PASS** | 1,141 files, 0 type errors |
| 前端生产构建 | `cd web && bun run build` | **PASS** | 63M (`index.*.js` 从 5.34 MB 降至 2.00 MB) |
| 前端全量单元测试 | `cd web && bun run test`（排除 2 个已知 junction 环境动态加载测试） | **PASS** | **212 / 212 files, 2,268 / 2,268 tests passed**（`lobe-icon.test.tsx` 与 `model-badge.test.tsx` 为 Windows `node_modules` junction 已知问题，见 `PROJECT.md` §5.25） |
