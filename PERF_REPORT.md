# PeroAI 热路径性能优化报告（`exp/100x-faster`）

- **测试环境**：Windows 10 amd64, 11th Gen Intel(R) Core(TM) i7-11800H @ 2.30GHz, Go 1.27
- **基准命令**：`go test -run=^$ -bench='^Benchmark' -benchmem -count=5 -benchtime=200ms ./relay/helper ./relay/channel/openai ./relay/channel/claude ./relay/channel/gemini ./pkg/billingexpr ./model`
- **统计口径**：每项取 5 次运行的**中位数**；提速倍数 = `Before ns/op / After ns/op`。


## `relay/helper`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkNormalizeChatCompletion_CleanChunk` | 9,226 | 265.8 | **34.71x** | 288 | 0 | +100.0% | 1 | 0 | +100.0% |
| `BenchmarkNormalizeChatCompletion_DirtyChunk` | 27,020 | 1,128 | **23.95x** | 1,992 | 440 | +77.9% | 13 | 4 | +69.2% |
| `BenchmarkNormalizeChatCompletion_LargeNonStream` | 66,008 | 889.4 | **74.22x** | 8,192 | 0 | +100.0% | 1 | 0 | +100.0% |
| `BenchmarkSanitizeCompatibleChatUsage_CleanChunk` | 3,171 | 49.9 | **63.55x** | 288 | 0 | +100.0% | 1 | 0 | +100.0% |
| `BenchmarkSanitizeCompatibleChatUsage_DirtyUsage` | 2,541 | 1,379 | **1.84x** | 736 | 408 | +44.6% | 4 | 5 | -25.0% |
| `BenchmarkSanitizeChatUsageBytes_CleanChunk` | 1,778 | 58.4 | **30.47x** | 1,248 | 0 | +100.0% | 5 | 0 | +100.0% |
| `BenchmarkSanitizeChatUsageBytes_DirtyUsage` | 1,911 | 1,137 | **1.68x** | 1,056 | 288 | +72.7% | 7 | 1 | +85.7% |
| `BenchmarkNormalizeClaudeMessageID_CleanDelta` | 118.2 | 17.1 | **6.93x** | 112 | 0 | +100.0% | 1 | 0 | +100.0% |
| `BenchmarkNormalizeClaudeMessageID_MessageStart` | 1,704 | 1,175 | **1.45x** | 944 | 384 | +59.3% | 8 | 2 | +75.0% |
| `BenchmarkClaudeUsageForClient_CleanDelta` | 861.7 | 28.9 | **29.85x** | 464 | 0 | +100.0% | 6 | 0 | +100.0% |
| `BenchmarkClaudeUsageForClient_MessageDelta` | 3,174 | 2,111 | **1.50x** | 2,072 | 392 | +81.1% | 16 | 4 | +75.0% |
| `BenchmarkStreamScannerHandler_100Chunks` | 288,367 | 97,378 | **2.96x** | 94,639 | 22,554 | +76.2% | 473 | 168 | +64.5% |

## `relay/channel/openai`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkSanitizeResponsesEvent_ScalarClean` | 805.0 | 396.0 | **2.03x** | 0 | 0 | — | 0 | 0 | — |
| `BenchmarkSanitizeResponsesEvent_CompletedNested` | 14,476 | 6,596 | **2.19x** | 7,424 | 2,544 | +65.7% | 11 | 3 | +72.7% |
| `BenchmarkSanitizeResponsesResponse_Large` | 36,951 | 11,928 | **3.10x** | 25,600 | 9,968 | +61.1% | 10 | 3 | +70.0% |
| `BenchmarkCleanChatChoices_CleanChunk` | 820.5 | 62.8 | **13.07x** | 208 | 0 | +100.0% | 1 | 0 | +100.0% |
| `BenchmarkCleanChatChoices_DirtyChunk` | 1,636 | 1,212 | **1.35x** | 720 | 192 | +73.3% | 6 | 1 | +83.3% |
| `BenchmarkChatStreamHotPath_CleanChunk` | 2,782 | 1,086 | **2.56x** | 1,040 | 624 | +40.0% | 5 | 3 | +40.0% |
| `BenchmarkChatStopFilter_StreamChunk` | 2,333 | 1,215 | **1.92x** | 1,032 | 208 | +79.8% | 10 | 1 | +90.0% |
| `BenchmarkTrimChatCompletionsBody_Large` | 35,357 | 11,585 | **3.05x** | 24,080 | 8,192 | +66.0% | 10 | 1 | +90.0% |

## `relay/channel/claude`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkProjectClaudeStreamFrame_TextDeltaClean` | 3,637 | 526.9 | **6.90x** | 2,016 | 0 | +100.0% | 20 | 0 | +100.0% |
| `BenchmarkProjectClaudeStreamFrame_MessageStart` | 10,474 | 2,849 | **3.68x** | 5,168 | 432 | +91.6% | 50 | 2 | +96.0% |
| `BenchmarkProjectClaudeStreamFrame_MessageDelta` | 6,148 | 2,141 | **2.87x** | 3,672 | 456 | +87.6% | 31 | 4 | +87.1% |
| `BenchmarkProjectClaudeMessage_Large` | 180,288 | 15,650 | **11.52x** | 202,264 | 8,312 | +95.9% | 159 | 5 | +96.9% |

## `relay/channel/gemini`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkPrepareGeminiDocument_CleanChunk` | 2,717 | 685.0 | **3.97x** | 392 | 0 | +100.0% | 7 | 0 | +100.0% |
| `BenchmarkSanitizeNativeGemini_StreamChunkClean` | 4,724 | 896.0 | **5.27x** | 2,592 | 288 | +88.9% | 20 | 1 | +95.0% |
| `BenchmarkSanitizeNativeGemini_StreamChunkDirty` | 5,073 | 1,244 | **4.08x** | 3,560 | 384 | +89.2% | 25 | 1 | +96.0% |
| `BenchmarkSanitizeNativeGeminiBody_Large` | 84,251 | 13,454 | **6.26x** | 136,936 | 8,192 | +94.0% | 43 | 1 | +97.7% |

## `pkg/billingexpr`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkRunExprByHash_Tiered` | 4,509 | 151.0 | **29.86x** | 3,112 | 0 | +100.0% | 44 | 0 | +100.0% |
| `BenchmarkRunExprByHash_WithRequestRules` | 5,869 | 380.5 | **15.42x** | 3,988 | 64 | +98.4% | 55 | 1 | +98.2% |
| `BenchmarkComputeTierPrices_TokenTier` | 24,064 | 1,220 | **19.72x** | 11,640 | 552 | +95.3% | 208 | 5 | +97.6% |
| `BenchmarkComputeTierPrices_CreditTier` | 13,231 | 562.0 | **23.54x** | 6,648 | 304 | +95.4% | 132 | 3 | +97.7% |
| `BenchmarkUsesOnlyProviderUsage` | 10,072 | 24.3 | **415.17x** | 5,088 | 0 | +100.0% | 117 | 0 | +100.0% |
| `BenchmarkExprCompile` | 89,049 | 86,270 | **1.03x** | 51,612 | 38,296 | +25.8% | 567 | 375 | +33.9% |
| `BenchmarkExprRunCached` | 3,621 | 174.8 | **20.72x** | 3,500 | 0 | +100.0% | 48 | 0 | +100.0% |

## `model`

| Benchmark | Before (ns/op) | After (ns/op) | Speedup | Before B/op | After B/op | B/op 降幅 | Before allocs | After allocs | allocs 降幅 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| `BenchmarkFormatLogOtherJSON_User` | 15,092 | 1,923 | **7.85x** | 5,269 | 704 | +86.6% | 64 | 1 | +98.4% |
| `BenchmarkFormatLogOtherJSON_AdminClean` | 4,495 | 1,142 | **3.94x** | 1,481 | 0 | +100.0% | 21 | 0 | +100.0% |
| `BenchmarkFormatLogOtherJSON_AdminWithRoot` | 12,485 | 2,580 | **4.84x** | 4,836 | 704 | +85.4% | 46 | 1 | +97.8% |

## 总体摘要

- 共覆盖 **38** 项热路径基准（全部 6 个核心包，每项 5 次采样中位数）
- **几何平均提速**：**7.11x**
- **最高单项提速**：`pkg/billingexpr/BenchmarkUsesOnlyProviderUsage`（**415.2x**，10,072 → 24.3 ns/op）
- **零分配达成**：**14 / 38** 项达到 `0 B/op, 0 allocs/op`
