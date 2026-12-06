/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { describe, expect, it } from 'vitest'

import {
  CREDIT_GROUPS,
  GROUP_ORDER,
  ratioLabel,
  sortGroups,
} from '@/features/console/lib/groups'
import {
  buildGroupSections,
  CREDIT_BILLED_GROUPS,
  formatCreditGroupLabel,
  getCreditGroupPriceUSD,
  getCreditGroupUnitPrice,
  modelForGroup,
  stripProviderCreditBranch,
} from '@/features/pricing/lib/group-sections'
import {
  readCreditUnitPriceFromExpression,
  readFixedTiersFromSource,
  summarizeSpecialExpression,
} from '@/features/pricing/lib/special-price'
import type { PricingModel } from '@/features/pricing/types'
import {
  cacheWriteTokens,
  formatCacheHitRate,
  getCacheHitRate,
} from '@/features/usage-logs/lib/cache-hit-rate'
import {
  formatCredits,
  getCreditBillingSummary,
} from '@/features/usage-logs/lib/credit-billing'
import type { LogOtherData } from '@/features/usage-logs/types'
import { extractRedemptionCode } from '@/features/wallet/lib/redemption-code'

import { arb, forAll } from './pbt'

const RUNS = 250

function makeModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'claude-sonnet-5',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 1,
    enable_groups: ['gpt-pro'],
    ...overrides,
  }
}

function toBase64(text: string): string {
  return Buffer.from(text, 'utf8').toString('base64')
}

describe('PBT: cache-hit-rate.ts', () => {
  it('bounds rate to [0, 1] and formatted percentage to [0, 100] for all non-negative integer counts', () => {
    const sampleArb = arb.record({
      promptTokens: arb.nat(5_000_000),
      cacheRead: arb.nat(5_000_000),
      cacheWrite: arb.nat(5_000_000),
      cacheWrite5m: arb.nat(2_500_000),
      cacheWrite1h: arb.nat(2_500_000),
      useSplit: arb.bool(),
      semantic: arb.constantFrom('openai', 'anthropic', undefined),
    })

    forAll(
      sampleArb,
      (s) => {
        const other: LogOtherData = {
          cache_tokens: s.cacheRead,
          cache_creation_tokens: s.cacheWrite,
          ...(s.useSplit
            ? {
                cache_creation_tokens_5m: s.cacheWrite5m,
                cache_creation_tokens_1h: s.cacheWrite1h,
              }
            : {}),
          usage_semantic: s.semantic,
        }
        const rate = getCacheHitRate({ promptTokens: s.promptTokens, other })
        if (rate === null) return

        expect(rate).toBeGreaterThanOrEqual(0)
        expect(rate).toBeLessThanOrEqual(1)

        const formatted = formatCacheHitRate(rate)
        expect(formatted).toMatch(/^\d+(?:\.\d)?%$/)
        const pct = Number(formatted.slice(0, -1))
        expect(pct).toBeGreaterThanOrEqual(0)
        expect(pct).toBeLessThanOrEqual(100)
        // Always floors, never rounds up above true percentage
        expect(pct).toBeLessThanOrEqual(rate * 100 + 1e-12)
      },
      { runs: RUNS, label: 'cache-hit-rate-bounds' }
    )
  })

  it('never formats a rate strictly below 100% as 100% (floor to 1 decimal)', () => {
    const subFullArb = arb.record({
      // Test both small and huge denominators (e.g. 999_999 / 1_000_000)
      missed: arb.int(1, 50),
      read: arb.int(1, 10_000_000),
      semantic: arb.constantFrom('openai', 'anthropic'),
    })

    forAll(
      subFullArb,
      ({ missed, read, semantic }) => {
        const promptTokens = semantic === 'anthropic' ? missed : read + missed
        const rate = getCacheHitRate({
          promptTokens,
          other: { cache_tokens: read, usage_semantic: semantic },
        })
        expect(rate).not.toBeNull()
        if (rate === null) return
        expect(rate).toBeLessThan(1)
        expect(formatCacheHitRate(rate)).not.toBe('100%')
        expect(Number(formatCacheHitRate(rate).slice(0, -1))).toBeLessThanOrEqual(
          99.9
        )
      },
      { runs: RUNS, label: 'cache-hit-rate-never-rounds-to-100' }
    )
  })

  it('distinguishes OpenAI (prompt includes cache) vs Anthropic (total = input + read + write) semantics', () => {
    const arbCounts = arb.record({
      promptTokens: arb.int(1, 500_000),
      read: arb.int(1, 500_000),
      write5m: arb.nat(200_000),
      write1h: arb.nat(200_000),
    })

    forAll(
      arbCounts,
      ({ promptTokens, read, write5m, write1h }) => {
        const writeTotal = write5m + write1h
        const anthropicOther: LogOtherData = {
          usage_semantic: 'anthropic',
          cache_tokens: read,
          cache_creation_tokens_5m: write5m,
          cache_creation_tokens_1h: write1h,
          cache_creation_tokens: 999_999,
        }
        const openaiOther: LogOtherData = {
          usage_semantic: 'openai',
          cache_tokens: read,
          cache_creation_tokens_5m: write5m,
          cache_creation_tokens_1h: write1h,
        }

        const expectedWrite = writeTotal > 0 ? writeTotal : 999_999
        expect(cacheWriteTokens(anthropicOther)).toBe(expectedWrite)

        const anthRate = getCacheHitRate({ promptTokens, other: anthropicOther })
        expect(anthRate).not.toBeNull()
        if (anthRate === null) return
        expect(anthRate).toBeCloseTo(
          read / (promptTokens + read + expectedWrite),
          12
        )
        // Anthropic rate is strictly < 1 whenever promptTokens > 0
        expect(anthRate).toBeLessThan(1)

        const oaiRate = getCacheHitRate({ promptTokens, other: openaiOther })
        expect(oaiRate).not.toBeNull()
        if (oaiRate === null) return
        expect(oaiRate).toBeCloseTo(Math.min(read / promptTokens, 1), 12)
        // With identical positive prompt and read, Anthropic denominator is strictly larger
        expect(anthRate).toBeLessThan(oaiRate + 1e-12)
      },
      { runs: RUNS, label: 'cache-hit-rate-semantics' }
    )
  })

  it('returns null whenever there is no cache read and no cache write', () => {
    const noCacheArb = arb.record({
      promptTokens: arb.int(-100, 1_000_000),
      badRead: arb.constantFrom(0, -1, -999, undefined, Number.NaN),
      badWrite: arb.constantFrom(0, -5, undefined, Number.NaN),
      semantic: arb.constantFrom('openai', 'anthropic', undefined),
    })

    forAll(
      noCacheArb,
      ({ promptTokens, badRead, badWrite, semantic }) => {
        const rate = getCacheHitRate({
          promptTokens,
          other: {
            usage_semantic: semantic,
            cache_tokens: badRead,
            cache_creation_tokens: badWrite,
            cache_creation_tokens_5m: badWrite,
            cache_creation_tokens_1h: badWrite,
          },
        })
        expect(rate).toBeNull()
        expect(getCacheHitRate({ promptTokens, other: null })).toBeNull()
        expect(getCacheHitRate({ promptTokens, other: undefined })).toBeNull()
      },
      { runs: RUNS, label: 'cache-hit-rate-no-activity' }
    )
  })
})

describe('PBT: redemption-code.ts', () => {
  // Non-hex charset so random noise cannot accidentally create a 32-hex run or fuse with boundaries
  const NON_HEX_CHARS = 'ghijklmnopqrstuvwxyzGHIJKLMNOPQRSTUVWXYZ !?@#%&*()-_=+/:;,\n\t中文卡密'

  it('extracts exact lowercased 32-char hex code from arbitrary surrounding noise, whitespace, or URLs', () => {
    const wrappedCodeArb = arb.record({
      code: arb.hexString(32, true),
      prefix: arb.string({ minLength: 0, maxLength: 24, charset: NON_HEX_CHARS }),
      suffix: arb.string({ minLength: 0, maxLength: 24, charset: NON_HEX_CHARS }),
      style: arb.constantFrom('plain', 'url', 'multiline', 'shopText'),
    })

    forAll(
      wrappedCodeArb,
      ({ code, prefix, suffix, style }) => {
        let input: string
        if (style === 'url') {
          input = `  https://peroai.cc/redeem?code=${code}&from=shop#ok  `
        } else if (style === 'multiline') {
          input = `${prefix}\n  ${code}  \n${suffix}`
        } else if (style === 'shopText') {
          input = `兑换码：${prefix} ${code} ${suffix}（请及时使用）`
        } else {
          input = `${prefix}${code}${suffix}`
        }
        const extracted = extractRedemptionCode(input)
        expect(extracted).toBe(code.toLowerCase())
        // Idempotent
        expect(extractRedemptionCode(extracted)).toBe(extracted)
      },
      { runs: RUNS, label: 'redemption-code-extract' }
    )
  })

  it('never mis-extracts hex runs of invalid length (< 32 or > 32) or non-hex text', () => {
    const invalidLenArb = arb.oneOf(
      arb.int(1, 31),
      arb.int(33, 64)
    )
    const invalidInputArb = arb.record({
      len: invalidLenArb,
      prefix: arb.string({ minLength: 0, maxLength: 16, charset: NON_HEX_CHARS }),
      suffix: arb.string({ minLength: 0, maxLength: 16, charset: NON_HEX_CHARS }),
      seedHex: arb.hexString(64, true),
    })

    forAll(
      invalidInputArb,
      ({ len, prefix, suffix, seedHex }) => {
        const badToken = seedHex.slice(0, len)
        expect(extractRedemptionCode(`${prefix}${badToken}${suffix}`)).toBe('')
        expect(extractRedemptionCode(`${prefix}${suffix}`)).toBe('')
      },
      { runs: RUNS, label: 'redemption-code-invalid-length' }
    )
  })
})

describe('PBT: group-sections.ts, special-price.ts, credit-billing.ts, groups.ts', () => {
  const KNOWN_NON_CREDIT_GROUPS = [
    'gpt-pro',
    'gpt-promax',
    'gpt-test',
    'claude-ccmax',
    'gemini-ultra',
    'gemini-pro',
    'image-gpt',
    'image-all',
    'deepseek',
    'grok-ultra',
  ] as const

  const ALL_SAMPLE_GROUPS = [
    ...KNOWN_NON_CREDIT_GROUPS,
    'claude-kiro',
    'default',
    'auto',
    'custom-alpha',
    'custom-zeta',
  ] as const

  it('buildGroupSections with onlyGroup returns exclusively that group and only its member models', () => {
    const modelSpecArb = arb.record({
      name: arb.string({
        minLength: 2,
        maxLength: 14,
        charset: 'abcdefghijklmnopqrstuvwxyz0123456789-',
      }),
      groups: arb.array(arb.constantFrom(...ALL_SAMPLE_GROUPS), {
        minLength: 1,
        maxLength: 4,
      }),
      hasCreditExpr: arb.bool(),
    })

    const scenarioArb = arb.record({
      models: arb.array(modelSpecArb, { minLength: 1, maxLength: 10 }),
      onlyGroup: arb.constantFrom(...KNOWN_NON_CREDIT_GROUPS, 'claude-kiro', 'custom-alpha'),
      padSpaces: arb.bool(),
    })

    forAll(
      scenarioArb,
      ({ models, onlyGroup, padSpaces }) => {
        const kiroExpr =
          'u("credits") != nil ? tier("credit", u("credits") * 0.25 * 1000000) : tier("token", p * 3 + c * 15)'
        const pricingModels = models.map((m, idx) =>
          makeModel({
            id: idx + 1,
            model_name: m.name,
            enable_groups: m.groups,
            billing_mode: m.hasCreditExpr ? 'tiered_expr' : undefined,
            billing_expr: m.hasCreditExpr ? kiroExpr : undefined,
          })
        )

        const filterArg = padSpaces ? `  ${onlyGroup}  ` : onlyGroup
        const sections = buildGroupSections(pricingModels, {}, {}, undefined, filterArg)

        const expectedCount = pricingModels.filter((m) =>
          m.enable_groups.includes(onlyGroup)
        ).length

        if (expectedCount === 0) {
          expect(sections).toEqual([])
        } else {
          expect(sections).toHaveLength(1)
          expect(sections[0].key).toBe(onlyGroup)
          expect(sections[0].models).toHaveLength(expectedCount)
          for (const m of sections[0].models) {
            expect(m.enable_groups).toContain(onlyGroup)
          }
        }
      },
      { runs: RUNS, label: 'group-sections-only-group-filter' }
    )
  })

  it('non-credit groups never report a credit price or retain provider credit branch expressions', () => {
    const rateArb = arb.map(arb.int(1, 500), (n) => Number((n / 1000).toFixed(4)))
    const scenarioArb = arb.record({
      group: arb.constantFrom(...KNOWN_NON_CREDIT_GROUPS, 'custom-team', 'default'),
      rate: rateArb,
      ratio: arb.map(arb.int(10, 400), (n) => Number((n / 100).toFixed(2))),
      condStyle: arb.constantFrom('provider', 'credits'),
      wrapFallbackParens: arb.bool(),
    })

    forAll(
      scenarioArb,
      ({ group, rate, ratio, condStyle, wrapFallbackParens }) => {
        expect(CREDIT_BILLED_GROUPS.has(group)).toBe(false)
        expect(CREDIT_GROUPS.has(group)).toBe(false)

        const cond =
          condStyle === 'provider' ? 'u("provider") == "kiro"' : 'u("credits") != nil'
        const tokenFallback = 'tier("token", p * 3 + c * 15)'
        const rhs = wrapFallbackParens ? `(${tokenFallback})` : tokenFallback
        const expr = `${cond} ? tier("credit", u("credits") * ${rate} * 1000000) : ${rhs}`

        expect(stripProviderCreditBranch(expr)).toBe(tokenFallback)

        const shared = makeModel({
          enable_groups: ['claude-kiro', group],
          billing_mode: 'tiered_expr',
          billing_expr: expr,
        })

        // Non-credit group must never report credit price anywhere
        expect(getCreditGroupUnitPrice([shared], group)).toBeNull()
        expect(getCreditGroupPriceUSD([shared], group, { [group]: ratio })).toBeNull()
        expect(
          formatCreditGroupLabel([shared], group, { [group]: ratio }, 'credit')
        ).toBeNull()
        expect(ratioLabel(group, ratio, rate)).not.toContain('credit')

        // modelForGroup strips credit branch for non-credit group, keeps it for claude-kiro
        const forNonCredit = modelForGroup(shared, group)
        expect(forNonCredit.billing_expr).toBe(tokenFallback)
        expect(forNonCredit.billing_expr).not.toContain('credit')
        expect(modelForGroup(shared, 'claude-kiro').billing_expr).toBe(expr)

        // buildGroupSections emits creditPrice only for claude-kiro, never for non-credit group
        const sections = buildGroupSections(
          [shared],
          {},
          { 'claude-kiro': ratio, [group]: ratio }
        )
        const nonCreditSection = sections.find((s) => s.key === group)
        if (nonCreditSection) {
          expect(nonCreditSection.creditPrice).toBeUndefined()
          expect(nonCreditSection.models[0].billing_expr).toBe(tokenFallback)
        }
      },
      { runs: RUNS, label: 'non-credit-group-isolation' }
    )
  })

  it('kiro credit price reads live expression rate * group multiplier without hardcoding', () => {
    const rateArb = arb.map(arb.int(1, 2000), (n) => Number((n / 1000).toFixed(4)))
    const ratioArb = arb.map(arb.int(10, 500), (n) => Number((n / 100).toFixed(2)))

    forAll(
      arb.record({
        rate: rateArb,
        otherRate: rateArb,
        ratio: ratioArb,
        hasRatio: arb.bool(),
      }),
      ({ rate, otherRate, ratio, hasRatio }) => {
        const exprA = `u("credits") != nil ? tier("credit", u("credits") * ${rate} * 1000000) : tier("token", p * 3)`
        const m1 = makeModel({
          id: 1,
          model_name: 'claude-a',
          enable_groups: ['claude-kiro'],
          billing_mode: 'tiered_expr',
          billing_expr: exprA,
        })

        expect(readCreditUnitPriceFromExpression(exprA)).toBeCloseTo(rate, 10)
        expect(getCreditGroupUnitPrice([m1], 'claude-kiro')).toBeCloseTo(rate, 10)

        const ratioMap = hasRatio ? { 'claude-kiro': ratio } : undefined
        const expectedUSD = rate * (hasRatio ? ratio : 1)
        expect(getCreditGroupPriceUSD([m1], 'claude-kiro', ratioMap)).toBeCloseTo(
          expectedUSD,
          10
        )

        // ratioLabel stays silent when creditUnitPrice is unknown (never a hardcoded constant)
        expect(ratioLabel('claude-kiro', ratio, undefined)).toBe('')
        expect(ratioLabel('claude-kiro', ratio, expectedUSD)).toBe(
          `$${expectedUSD} / credit`
        )

        // When two kiro models disagree on credit rate, group price must be null
        if (otherRate !== rate) {
          const exprB = `tier("credit", u("credits") * ${otherRate} * 1000000)`
          const m2 = makeModel({
            id: 2,
            model_name: 'claude-b',
            enable_groups: ['claude-kiro'],
            billing_mode: 'tiered_expr',
            billing_expr: exprB,
          })
          expect(getCreditGroupUnitPrice([m1, m2], 'claude-kiro')).toBeNull()
          expect(
            getCreditGroupPriceUSD([m1, m2], 'claude-kiro', ratioMap)
          ).toBeNull()
        }
      },
      { runs: RUNS, label: 'kiro-live-credit-price' }
    )
  })

  it('summarizeSpecialExpression never leaks raw billing expression syntax to customers', () => {
    const exprArb = arb.oneOf(
      arb.map(
        arb.tuple(
          arb.map(arb.int(1, 500), (n) => Number((n / 1000).toFixed(3))),
          arb.map(arb.int(1, 500), (n) => Number((n / 1000).toFixed(3)))
        ),
        ([p1, p2]) =>
          `param("size") in ["1K","1k"] ? tier("1K", fixed(${p1})) : tier("4K", fixed(${p2}))`
      ),
      arb.map(
        arb.map(arb.int(1, 500), (n) => Number((n / 1000).toFixed(3))),
        (r) =>
          `u("provider") == "kiro" ? tier("credit", u("credits") * ${r} * 1000000) : tier("token", p * 5 + c * 25)`
      ),
      arb.map(
        arb.int(1, 20),
        (h) => `hour("Asia/Shanghai") >= ${h} ? tier("peak", p * 4) : tier("off", p * 2)`
      ),
      arb.map(
        arb.int(5, 60),
        (s) => `u("seconds") > ${s} ? tier("long", u("seconds") * 0.3) : tier("short", u("seconds") * 0.4)`
      ),
      arb.string({
        minLength: 1,
        maxLength: 40,
        charset: 'abcdefghijklmnopqrstuvwxyz0123456789()?*+:" ',
      })
    )

    const RAW_SYNTAX_TOKENS = [
      'tier(',
      'u("',
      'param("',
      'fixed(',
      'hour(',
      'weekday(',
    ]

    forAll(
      arb.record({
        expr: exprArb,
        groupRatio: arb.map(arb.int(10, 300), (n) => Number((n / 100).toFixed(2))),
      }),
      ({ expr, groupRatio }) => {
        const summary = summarizeSpecialExpression(
          makeModel({ billing_mode: 'tiered_expr', billing_expr: expr }),
          { groupRatio }
        )
        expect(summary).not.toBeNull()
        if (summary === null) return
        const serialized = JSON.stringify(summary)
        for (const token of RAW_SYNTAX_TOKENS) {
          expect(serialized).not.toContain(token)
        }
        expect(typeof summary.note).toBe('string')
        expect(summary.note.length).toBeGreaterThan(0)

        // If fixed tiers exist in source, readFixedTiersFromSource only returns positive finite prices
        for (const tier of readFixedTiersFromSource(expr)) {
          expect(Number.isFinite(tier.price)).toBe(true)
          expect(tier.price).toBeGreaterThan(0)
        }
      },
      { runs: RUNS, label: 'special-price-no-raw-expr-leak' }
    )
  })

  it('getCreditBillingSummary computes credit unit price and credits accurately across tier_prices and expr_b64', () => {
    const sampleArb = arb.record({
      rate: arb.map(arb.int(5, 500), (n) => Number((n / 1000).toFixed(4))),
      groupRatio: arb.map(arb.int(50, 300), (n) => Number((n / 100).toFixed(2))),
      userGroupRatio: arb.constantFrom(-1, 0.5, 1.25, undefined),
      credits: arb.map(arb.int(1, 100_000), (n) => Number((n / 1000).toFixed(4))),
      hasTierPrices: arb.bool(),
      hasRecordedCredits: arb.bool(),
      matchedTier: arb.constantFrom('credit', 'CREDIT', ' Credit ', 'token', 'standard'),
      billingMode: arb.constantFrom('tiered_expr', 'ratio', undefined),
    })

    forAll(
      sampleArb,
      (s) => {
        const effectiveRatio =
          s.userGroupRatio !== undefined && s.userGroupRatio !== -1
            ? s.userGroupRatio
            : s.groupRatio
        const expectedUnit = s.rate * effectiveRatio
        const expr = `u("credits") != nil ? tier("credit", u("credits") * ${s.rate} * 1000000) : tier("token", p * 3)`
        const quota = Math.round(s.credits * expectedUnit * 500000)

        const other: LogOtherData = {
          billing_mode: s.billingMode,
          matched_tier: s.matchedTier,
          group_ratio: s.groupRatio,
          user_group_ratio: s.userGroupRatio,
          ...(s.hasRecordedCredits ? { credits: s.credits } : {}),
          ...(s.hasTierPrices
            ? {
                tier_prices: {
                  unit: 'credit',
                  per_unit: { credits: expectedUnit },
                },
              }
            : {
                admin_info: { expr_b64: toBase64(expr) },
              }),
        }

        const res = getCreditBillingSummary(other, quota)
        const isCreditTier =
          s.billingMode === 'tiered_expr' &&
          s.matchedTier.trim().toLowerCase() === 'credit'

        if (!isCreditTier) {
          expect(res).toBeNull()
          return
        }

        expect(res).not.toBeNull()
        if (res === null) return
        expect(res.unitPriceUSD).toBeCloseTo(expectedUnit, 10)
        if (s.hasRecordedCredits) {
          expect(res.credits).toBe(s.credits)
        } else {
          expect(res.credits).toBeCloseTo(quota / 500000 / expectedUnit, 8)
        }
        expect(res.credits).not.toBeNull()
        if (res.credits !== null) {
          expect(Number.isFinite(Number(formatCredits(res.credits)))).toBe(true)
        }
      },
      { runs: RUNS, label: 'credit-billing-summary' }
    )
  })

  it('sortGroups preserves multiset and orders known GROUP_ORDER keys before alphabetically sorted unknown keys', () => {
    const groupPool = [
      ...GROUP_ORDER,
      'alpha-new',
      'beta-new',
      'zeta-new',
      'custom-1',
    ]

    forAll(
      arb.array(arb.constantFrom(...groupPool), { minLength: 0, maxLength: 14 }),
      (keys) => {
        const sorted = sortGroups(keys)
        // Does not mutate input and preserves exact elements
        expect(sorted).toHaveLength(keys.length)
        expect([...sorted].sort()).toEqual([...keys].sort())

        for (let i = 1; i < sorted.length; i++) {
          const prev = sorted[i - 1]
          const curr = sorted[i]
          const iPrev = GROUP_ORDER.indexOf(prev)
          const iCurr = GROUP_ORDER.indexOf(curr)
          if (iPrev !== -1 && iCurr !== -1) {
            expect(iPrev).toBeLessThanOrEqual(iCurr)
          } else if (iPrev === -1 && iCurr !== -1) {
            // Known group must never appear after unknown group
            expect.unreachable(`Known group ${curr} appeared after unknown ${prev}`)
          } else if (iPrev === -1 && iCurr === -1) {
            expect(prev.localeCompare(curr)).toBeLessThanOrEqual(0)
          }
        }
      },
      { runs: RUNS, label: 'sort-groups-order' }
    )
  })
})
