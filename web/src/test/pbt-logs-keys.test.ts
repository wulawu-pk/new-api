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
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { apiBaseUrl } from '@/features/console/keys/lib/api-address'
import {
  autoKeyName,
  buildKeyPatch,
  editKeyValues,
  maskedKeyTail,
} from '@/features/console/keys/lib/create-key'
import {
  ensureGroupKey,
  withSkPrefix,
} from '@/features/console/keys/lib/create-key-flow'
import { getLogBilling } from '@/features/console/request-logs/lib/billing-kind'
import {
  compactTokens,
  toConsoleLogRow,
} from '@/features/console/request-logs/lib/log-row'
import {
  toConsoleTopupRow,
  type TopupSource,
} from '@/features/console/request-logs/lib/topup-row'
import type { ApiKey, ApiKeyFormData } from '@/features/keys/types'
import { LOG_TYPE_ENUM } from '@/features/usage-logs/constants'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import {
  getResponseModelObservation,
  isResponseModelMismatch,
  isSameModelName,
} from '@/features/usage-logs/lib/response-model'
import type { LogOtherData } from '@/features/usage-logs/types'

import { arb, forAll, SeededRng } from './pbt'

const mockGetApiKeys = vi.fn()
const mockCreateApiKeyOnce = vi.fn()

vi.mock('@/features/keys/api', () => ({
  getApiKeys: (...args: unknown[]) => mockGetApiKeys(...args),
  fetchTokenKey: vi.fn(),
}))

vi.mock('@/features/keys/lib/idempotent-create', () => ({
  createApiKeyOnce: (...args: unknown[]) => mockCreateApiKeyOnce(...args),
}))

const RUNS = 250
const identityT = (key: string) => key

function makeApiKey(overrides: Partial<ApiKey> = {}): ApiKey {
  return {
    id: 1,
    name: 'prod-key',
    key: 'abcd**********1234',
    status: 1,
    remain_quota: 5_000_000,
    used_quota: 100_000,
    unlimited_quota: false,
    expired_time: -1,
    created_time: 1_700_000_000,
    accessed_time: 1_700_000_100,
    group: 'gpt-pro',
    auto_groups: ['gpt-pro', 'gpt-promax'],
    cross_group_retry: true,
    model_limits_enabled: true,
    model_limits: 'gpt-5,claude-sonnet-5',
    allow_ips: '10.0.0.1\n192.168.1.0/24',
    allow_user_quota_query: true,
    ...overrides,
  }
}

function makeFormPayload(overrides: Partial<ApiKeyFormData> = {}): ApiKeyFormData {
  return {
    name: 'auto-key',
    remain_quota: 0,
    expired_time: -1,
    unlimited_quota: true,
    model_limits_enabled: false,
    model_limits: '',
    allow_ips: '',
    allow_user_quota_query: true,
    group: 'gpt-pro',
    auto_groups: [],
    cross_group_retry: false,
    ...overrides,
  }
}

function makeUsageLog(overrides: Partial<UsageLog> = {}): UsageLog {
  return {
    id: 1,
    user_id: 10,
    created_at: 1_700_000_000,
    type: LOG_TYPE_ENUM.CONSUME,
    content: 'ok',
    username: 'alice',
    token_name: 'main-key',
    model_name: 'gpt-5',
    quota: 50_000,
    prompt_tokens: 1000,
    completion_tokens: 500,
    use_time: 2,
    is_stream: true,
    channel: 3,
    channel_name: 'ch-a',
    token_id: 1,
    group: 'gpt-pro',
    ip: '127.0.0.1',
    other: '{}',
    request_id: 'req-1',
    upstream_request_id: 'up-1',
    ...overrides,
  }
}

const SEPS = ['-', '.', '_', ' ', '--', '._', ' - '] as const

function joinWithVariantSeparators(
  parts: readonly string[],
  rng: SeededRng
): string {
  let out = ''
  for (let i = 0; i < parts.length; i++) {
    let seg = ''
    for (const ch of parts[i]) {
      seg += rng.bool() ? ch.toUpperCase() : ch.toLowerCase()
    }
    if (i > 0) out += rng.pick(SEPS)
    out += seg
  }
  if (rng.bool()) out = rng.pick(SEPS) + out
  if (rng.bool()) out = out + rng.pick(SEPS)
  return out
}

describe('PBT: response-model.ts', () => {
  const tokenArb = arb.string({
    minLength: 1,
    maxLength: 8,
    charset: 'abcdefghijklmnopqrstuvwxyz0123456789',
  })

  it('isSameModelName forms an equivalence relation (reflexive, symmetric, transitive) ignoring -, ., _, spaces and case', () => {
    const partsArb = arb.record({
      parts: arb.array(tokenArb, { minLength: 1, maxLength: 5 }),
      seed1: arb.int(1, 0x7fffffff),
      seed2: arb.int(1, 0x7fffffff),
      seed3: arb.int(1, 0x7fffffff),
      otherParts: arb.array(tokenArb, { minLength: 1, maxLength: 4 }),
    })

    forAll(
      partsArb,
      ({ parts, seed1, seed2, seed3, otherParts }) => {
        const a = joinWithVariantSeparators(parts, new SeededRng(seed1))
        const b = joinWithVariantSeparators(parts, new SeededRng(seed2))
        const c = joinWithVariantSeparators(parts, new SeededRng(seed3))
        const d = otherParts.join('-')

        // Reflexive (for non-empty core)
        expect(isSameModelName(a, a)).toBe(true)

        // Separator/case invariance -> equivalence class
        expect(isSameModelName(a, b)).toBe(true)
        expect(isSameModelName(b, c)).toBe(true)
        // Transitive
        expect(isSameModelName(a, c)).toBe(true)

        // Symmetric on both equal and unrelated pairs
        expect(isSameModelName(a, b)).toBe(isSameModelName(b, a))
        expect(isSameModelName(a, d)).toBe(isSameModelName(d, a))
      },
      { runs: RUNS, label: 'response-model-equivalence' }
    )
  })

  it('isSameModelName preserves provider namespace slashes and rejects empty/separator-only inputs', () => {
    const nsArb = arb.record({
      provider: tokenArb,
      model: tokenArb,
      sepOnly: arb.string({ minLength: 0, maxLength: 10, charset: '-._ ' }),
    })

    forAll(
      nsArb,
      ({ provider, model, sepOnly }) => {
        expect(isSameModelName(`${provider}/${model}`, `${provider}-${model}`)).toBe(
          false
        )
        expect(isSameModelName(sepOnly, sepOnly)).toBe(false)
        expect(isSameModelName(sepOnly, `${provider}/${model}`)).toBe(false)
      },
      { runs: RUNS, label: 'response-model-slash-and-empty' }
    )
  })

  it('isResponseModelMismatch accepts dated suffix variants & provider prefixes, flags unrelated models', () => {
    const sampleArb = arb.record({
      parts: arb.array(tokenArb, { minLength: 2, maxLength: 4 }),
      provider: tokenArb,
      dateSuffix: arb.int(20240101, 20261231),
      seed: arb.int(1, 0x7fffffff),
    })

    forAll(
      sampleArb,
      ({ parts, provider, dateSuffix, seed }) => {
        const rng = new SeededRng(seed)
        const requested = joinWithVariantSeparators(parts, rng)
        const variant = joinWithVariantSeparators(parts, new SeededRng(seed + 1))

        // Dated suffix variant must NOT be flagged
        expect(
          isResponseModelMismatch({
            requested_model: requested,
            upstream_model: requested,
            returned_model: `${variant}-${dateSuffix}`,
          })
        ).toBe(false)

        // Provider namespace prefix must NOT be flagged
        expect(
          isResponseModelMismatch({
            requested_model: requested,
            upstream_model: requested,
            returned_model: `${provider}/${variant}`,
          })
        ).toBe(false)

        // Completely disjoint returned model MUST be flagged
        expect(
          isResponseModelMismatch({
            requested_model: requested,
            upstream_model: requested,
            returned_model: 'zzz-unrelated-model-99999',
          })
        ).toBe(true)

        // Empty returned model is never a mismatch
        expect(
          isResponseModelMismatch({
            requested_model: requested,
            upstream_model: requested,
            returned_model: '   ',
          })
        ).toBe(false)
      },
      { runs: RUNS, label: 'response-model-mismatch' }
    )
  })

  it('getResponseModelObservation ignores legacy top-level response_model and only reads admin_info', () => {
    const obsArb = arb.record({
      requested_model: tokenArb,
      upstream_model: tokenArb,
      returned_model: tokenArb,
      inAdminInfo: arb.bool(),
    })

    forAll(
      obsArb,
      ({ requested_model, upstream_model, returned_model, inAdminInfo }) => {
        const obs = { requested_model, upstream_model, returned_model }
        const other: LogOtherData = inAdminInfo
          ? { admin_info: { response_model: obs } }
          : { response_model: obs }

        if (inAdminInfo) {
          expect(getResponseModelObservation(other)).toEqual(obs)
        } else {
          expect(getResponseModelObservation(other)).toBeUndefined()
        }
      },
      { runs: RUNS, label: 'response-model-admin-only' }
    )
  })
})

describe('PBT: create-key.ts, create-key-flow.ts, api-address.ts', () => {
  beforeEach(() => {
    mockGetApiKeys.mockReset()
    mockCreateApiKeyOnce.mockReset()
  })

  it('buildKeyPatch returns null on round-trip edit and preserves untouched advanced fields when editing', () => {
    const keyArb = arb.record({
      name: arb.string({
        minLength: 1,
        maxLength: 30,
        charset: 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_',
      }),
      newName: arb.string({
        minLength: 1,
        maxLength: 30,
        charset: 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_',
      }),
      group: arb.constantFrom('gpt-pro', 'claude-kiro', 'gemini-ultra', 'image-all'),
      newGroup: arb.constantFrom('gpt-pro', 'claude-kiro', 'gemini-ultra', 'image-all'),
      cents: arb.int(1, 500_000),
      unlimited: arb.bool(),
      expiredTime: arb.oneOf(arb.constant(-1), arb.int(1_700_000_000, 1_900_000_000)),
      allowUserQuotaQuery: arb.bool(),
      modelLimitsEnabled: arb.bool(),
      modelLimits: arb.string({ minLength: 0, maxLength: 30 }),
      allowIps: arb.string({ minLength: 0, maxLength: 30 }),
      crossGroupRetry: arb.bool(),
      autoGroups: arb.array(arb.constantFrom('gpt-pro', 'gpt-promax', 'claude-kiro'), {
        minLength: 0,
        maxLength: 3,
      }),
    })

    forAll(
      keyArb,
      (s) => {
        const remainQuota = Math.round((s.cents / 100) * 500_000)
        const key = makeApiKey({
          name: s.name,
          group: s.group,
          remain_quota: remainQuota,
          unlimited_quota: s.unlimited,
          expired_time: s.expiredTime,
          allow_user_quota_query: s.allowUserQuotaQuery,
          model_limits_enabled: s.modelLimitsEnabled,
          model_limits: s.modelLimits,
          allow_ips: s.allowIps,
          cross_group_retry: s.crossGroupRetry,
          auto_groups: s.autoGroups,
        })

        const initial = editKeyValues(key)
        // Round-trip without edits must produce null patch
        expect(buildKeyPatch(key, initial)).toBeNull()

        // Edit only name and/or group -> patch never touches advanced fields or quota
        const edited = { ...initial, name: s.newName, group: s.newGroup }
        const patch = buildKeyPatch(key, edited)
        if (s.newName === s.name && s.newGroup === s.group) {
          expect(patch).toBeNull()
        } else {
          expect(patch).not.toBeNull()
          if (patch === null) return
          const keys = Object.keys(patch)
          for (const forbidden of [
            'allow_ips',
            'model_limits',
            'model_limits_enabled',
            'auto_groups',
            'cross_group_retry',
            'remain_quota',
            'unlimited_quota',
            'expected_remain_quota',
            'expected_unlimited_quota',
            'expired_time',
            'allow_user_quota_query',
          ]) {
            expect(keys).not.toContain(forbidden)
          }
        }

        // Changing quota MUST carry expected_remain_quota and expected_unlimited_quota
        const toggledQuota = {
          ...initial,
          limit: s.unlimited ? '12.5' : '',
        }
        const quotaPatch = buildKeyPatch(key, toggledQuota)
        expect(quotaPatch).not.toBeNull()
        if (quotaPatch === null) return
        expect(quotaPatch.expected_remain_quota).toBe(key.remain_quota)
        expect(quotaPatch.expected_unlimited_quota).toBe(key.unlimited_quota)
      },
      { runs: RUNS, label: 'create-key-patch-preserves-advanced' }
    )
  })

  it('maskedKeyTail, autoKeyName, and withSkPrefix maintain core output format invariants', () => {
    forAll(
      arb.record({
        raw: arb.string({ minLength: 0, maxLength: 40 }),
        client: arb.option(arb.string({ minLength: 0, maxLength: 50 })),
        group: arb.string({ minLength: 0, maxLength: 40 }),
      }),
      ({ raw, client, group }) => {
        const masked = maskedKeyTail(raw)
        expect(masked.startsWith('sk-…')).toBe(true)
        expect(masked).not.toContain('*')

        const name = autoKeyName(client, group)
        expect(name.length).toBeGreaterThan(0)
        expect(name.length).toBeLessThanOrEqual(40)
        expect(name).toMatch(/^[a-z0-9][a-z0-9-]*$/)
        expect(name).not.toContain('--')

        const prefixed = withSkPrefix(raw)
        expect(prefixed.startsWith('sk-')).toBe(true)
        // Idempotent
        expect(withSkPrefix(prefixed)).toBe(prefixed)
      },
      { runs: RUNS, label: 'create-key-string-helpers' }
    )
  })

  // Real bug caught by PBT: autoKeyName() runs `.replaceAll(/^-+|-+$/g, '')`
  // BEFORE `.slice(0, 40)`, so inputs whose 40th normalized char is '-' return
  // a slug with a dangling trailing hyphen (e.g. "...wt8mvjt-").
  it.fails(
    'KNOWN BUG (autoKeyName): trims trailing hyphen after slicing to 40 chars',
    () => {
      forAll(
        arb.record({
          client: arb.option(arb.string({ minLength: 0, maxLength: 50 })),
          group: arb.string({ minLength: 0, maxLength: 50 }),
        }),
        ({ client, group }) => {
          const name = autoKeyName(client, group)
          expect(name).not.toMatch(/-$/)
        },
        { runs: RUNS, label: 'auto-key-name-no-trailing-hyphen' }
      )
    }
  )

  it('ensureGroupKey deduplicates strictly by target group + enabled status (status === 1)', async () => {
    const groups = ['gpt-pro', 'claude-kiro', 'gemini-ultra', 'image-all'] as const
    const existingKeyArb = arb.record({
      id: arb.int(1, 10_000),
      name: arb.string({ minLength: 1, maxLength: 16, charset: 'abcdefghijklmnopqrstuvwxyz0123456789-' }),
      group: arb.constantFrom(...groups),
      status: arb.constantFrom(1, 2, 3, 4),
    })

    const scenarioArb = arb.record({
      targetGroup: arb.constantFrom(...groups),
      existing: arb.array(existingKeyArb, { minLength: 0, maxLength: 8 }),
      listSuccess: arb.bool(),
    })

    const rng = new SeededRng(0x5045524f ^ 0x13572468)
    for (let i = 0; i < RUNS; i++) {
      const s = scenarioArb.generate(rng)
      mockGetApiKeys.mockReset()
      mockCreateApiKeyOnce.mockReset()

      const items = s.existing.map((item) =>
        makeApiKey({
          id: item.id,
          name: item.name,
          group: item.group,
          status: item.status,
        })
      )
      mockGetApiKeys.mockResolvedValue(
        s.listSuccess
          ? {
              success: true,
              data: { items, total: items.length, page: 1, page_size: 100 },
            }
          : { success: false, message: 'network error' }
      )
      mockCreateApiKeyOnce.mockResolvedValue({
        success: true,
        data: { id: 99999, name: `created-${s.targetGroup}` },
      })

      const res = await ensureGroupKey(
        makeFormPayload({ group: s.targetGroup, name: `new-${s.targetGroup}` }),
        'failed'
      )

      const matchingEnabled = s.listSuccess
        ? items.find((k) => k.group === s.targetGroup && k.status === 1)
        : undefined

      if (matchingEnabled) {
        expect(res).toEqual({ created: false, name: matchingEnabled.name })
        expect(mockCreateApiKeyOnce).not.toHaveBeenCalled()
      } else {
        expect(res).toEqual({ created: true, name: `created-${s.targetGroup}` })
        expect(mockCreateApiKeyOnce).toHaveBeenCalledTimes(1)
      }
    }
  })

  it('apiBaseUrl normalizes valid http(s) URLs without trailing slash and rejects unsafe/invalid values', () => {
    const hostArb = arb.string({
      minLength: 2,
      maxLength: 12,
      charset: 'abcdefghijklmnopqrstuvwxyz0123456789',
    })
    const pathSegArb = arb.string({
      minLength: 1,
      maxLength: 10,
      charset: 'abcdefghijklmnopqrstuvwxyz0123456789-_',
    })

    forAll(
      arb.record({
        proto: arb.constantFrom('http', 'https'),
        host: hostArb,
        tld: arb.constantFrom('com', 'cc', 'io', 'dev'),
        port: arb.option(arb.int(8000, 9999)),
        segs: arb.array(pathSegArb, { minLength: 0, maxLength: 3 }),
        trailingSlashes: arb.int(0, 5),
        padLeft: arb.string({ minLength: 0, maxLength: 3, charset: ' \t' }),
        padRight: arb.string({ minLength: 0, maxLength: 3, charset: ' \t' }),
        query: arb.option(arb.constant('?foo=bar#baz')),
      }),
      (s) => {
        const portPart = s.port !== undefined ? `:${s.port}` : ''
        const pathPart = s.segs.length > 0 ? `/${s.segs.join('/')}` : ''
        const slashes = '/'.repeat(s.trailingSlashes)
        const raw = `${s.padLeft}${s.proto}://${s.host}.${s.tld}${portPart}${pathPart}${slashes}${s.query ?? ''}${s.padRight}`

        const normalized = apiBaseUrl(raw)
        expect(normalized).toBe(`${s.proto}://${s.host}.${s.tld}${portPart}${pathPart}`)
        expect(normalized.endsWith('/')).toBe(false)
        expect(normalized).not.toContain('?')
        expect(normalized).not.toContain('#')
        // Idempotent
        expect(apiBaseUrl(normalized)).toBe(normalized)
      },
      { runs: RUNS, label: 'api-base-url-valid' }
    )

    forAll(
      arb.oneOf(
        arb.constant('javascript:alert(1)'),
        arb.constant('data:text/html,<script>alert(1)</script>'),
        arb.constant('ftp://files.example.com/api'),
        arb.constant('file:///etc/passwd'),
        arb.constant('not a url at all'),
        arb.constant('   '),
        arb.constant(''),
        arb.constant(null as unknown),
        arb.constant(undefined as unknown),
        arb.constant(12345 as unknown)
      ),
      (bad) => {
        const res = apiBaseUrl(bad)
        expect(res).toBe(window.location.origin)
        expect(res.startsWith('javascript:')).toBe(false)
        expect(res.startsWith('data:')).toBe(false)
      },
      { runs: RUNS, label: 'api-base-url-invalid-fallback' }
    )
  })
})

describe('PBT: log-row.ts, billing-kind.ts, topup-row.ts', () => {
  it('classifies image / video-seconds / per-request / token / credit billing kinds accurately', () => {
    const kindArb = arb.constantFrom(
      'image-by-count',
      'image-by-path',
      'video-seconds',
      'task-flat',
      'request-unit',
      'token',
      'credit'
    )

    const sampleArb = arb.record({
      scenario: kindArb,
      count: arb.int(1, 10),
      seconds: arb.int(1, 120),
      unitPrice: arb.map(arb.int(1, 500), (n) => Number((n / 1000).toFixed(4))),
      groupRatio: arb.map(arb.int(50, 300), (n) => Number((n / 100).toFixed(2))),
      credits: arb.map(arb.int(1, 1000), (n) => Number((n / 100).toFixed(2))),
      tier: arb.constantFrom('1K', '2K', '4K'),
      size: arb.constantFrom('1024x1024', '1536x1024', '2048x2048'),
    })

    forAll(
      sampleArb,
      (s) => {
        let other: LogOtherData = { group_ratio: s.groupRatio }

        if (s.scenario === 'image-by-count') {
          other = {
            group_ratio: s.groupRatio,
            image_count: s.count,
            matched_tier: s.tier,
            content_parts: [{ key: 'Size {{size}}', params: { size: s.size } }],
            tier_prices: { unit: 'request', fixed: s.unitPrice },
          }
        } else if (s.scenario === 'image-by-path') {
          other = {
            group_ratio: s.groupRatio,
            request_path: '/v1/images/generations',
            fixed_price: s.unitPrice,
            content_parts: [
              { key: 'Image count {{count}}', params: { count: s.count } },
            ],
          }
        } else if (s.scenario === 'video-seconds') {
          other = {
            group_ratio: s.groupRatio,
            is_task: true,
            usage_facts: { seconds: s.seconds },
            tier_prices: { unit: 'task', per_unit: { seconds: s.unitPrice } },
          }
        } else if (s.scenario === 'task-flat') {
          other = {
            group_ratio: s.groupRatio,
            is_task: true,
            tier_prices: { unit: 'task', constant: s.unitPrice },
          }
        } else if (s.scenario === 'request-unit') {
          other = {
            group_ratio: s.groupRatio,
            billing_unit: 'request',
            model_price: s.unitPrice,
          }
        } else if (s.scenario === 'credit') {
          other = {
            group_ratio: s.groupRatio,
            billing_mode: 'tiered_expr',
            matched_tier: 'credit',
            credits: s.credits,
            tier_prices: { unit: 'credit', per_unit: { credits: s.unitPrice } },
          }
        }

        const row = toConsoleLogRow(
          makeUsageLog({ other: JSON.stringify(other) })
        )

        if (s.scenario === 'image-by-count') {
          expect(row.billing).toEqual({
            kind: 'image',
            tier: s.tier,
            size: s.size,
            count: s.count,
            unitPriceUSD: s.unitPrice,
          })
        } else if (s.scenario === 'image-by-path') {
          expect(row.billing.kind).toBe('image')
          if (row.billing.kind === 'image') {
            expect(row.billing.count).toBe(s.count)
            expect(row.billing.unitPriceUSD).toBeCloseTo(
              s.unitPrice * s.groupRatio,
              10
            )
          }
        } else if (s.scenario === 'video-seconds') {
          expect(row.billing).toEqual({
            kind: 'seconds',
            seconds: s.seconds,
            unitPriceUSD: s.unitPrice,
          })
        } else if (s.scenario === 'task-flat') {
          expect(row.billing).toEqual({
            kind: 'request',
            unitPriceUSD: s.unitPrice,
          })
        } else if (s.scenario === 'request-unit') {
          expect(row.billing.kind).toBe('request')
          if (row.billing.kind === 'request') {
            expect(row.billing.unitPriceUSD).toBeCloseTo(
              s.unitPrice * s.groupRatio,
              10
            )
          }
        } else if (s.scenario === 'token') {
          expect(row.billing).toEqual({ kind: 'token' })
          expect(row.credit).toBeNull()
        } else if (s.scenario === 'credit') {
          expect(row.credit).toEqual({
            unitPriceUSD: s.unitPrice,
            credits: s.credits,
          })
          expect(row.billing).toEqual({ kind: 'token' })
        }

        // Null `other` always defaults to token billing
        expect(getLogBilling(null, null, null)).toEqual({ kind: 'token' })
      },
      { runs: RUNS, label: 'log-billing-kind-classification' }
    )
  })

  it('non-admin log rows never expose upstreamError, userAgent, or payment method when admin_info is absent', () => {
    const secretArb = arb.string({
      minLength: 4,
      maxLength: 32,
      charset: 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789:-/ ',
    })

    forAll(
      arb.record({
        upstreamErr: secretArb,
        userAgent: secretArb,
        paymentMethod: arb.constantFrom('usdt.bep20', 'stripe', 'alipay'),
        isAdminPayload: arb.bool(),
      }),
      ({ upstreamErr, userAgent, paymentMethod, isAdminPayload }) => {
        // Even if someone puts legacy/spoofed fields at top-level of `other`,
        // only `admin_info` may populate admin-only fields.
        const rawOther: Record<string, unknown> = isAdminPayload
          ? {
              admin_info: {
                upstream_error: `  ${upstreamErr}  `,
                user_agent: `  ${userAgent}  `,
                payment_method: paymentMethod,
              },
            }
          : {
              upstream_error: upstreamErr,
              user_agent: userAgent,
              payment_method: paymentMethod,
            }

        const log = makeUsageLog({ other: JSON.stringify(rawOther) })
        const row = toConsoleLogRow(log)
        const topup = toConsoleTopupRow(log, identityT)

        if (isAdminPayload) {
          expect(row.upstreamError).toBe(upstreamErr.trim())
          expect(row.userAgent).toBe(userAgent.trim())
          expect(topup.method.length).toBeGreaterThan(0)
        } else {
          expect(row.upstreamError).toBe('')
          expect(row.userAgent).toBe('')
          expect(topup.method).toBe('')
        }
      },
      { runs: RUNS, label: 'log-row-non-admin-privacy' }
    )
  })

  it('toConsoleTopupRow classifies all top-up sources and formats credited/paid/method safely', () => {
    const sourceArb = arb.constantFrom<TopupSource>(
      'redemption',
      'online',
      'admin-order',
      'adjust',
      'subscription',
      'other'
    )

    forAll(
      arb.record({
        source: sourceArb,
        usd: arb.map(arb.int(1, 50_000), (n) => Number((n / 100).toFixed(2))),
        paidAmount: arb.map(arb.int(1, 50_000), (n) => Number((n / 100).toFixed(2))),
        method: arb.constantFrom('usdt.bep20', 'usdc.trc20', 'stripe', 'alipay', ''),
        adjustOverride: arb.bool(),
      }),
      (s) => {
        let other: Record<string, unknown> = {}
        if (s.source === 'redemption') {
          other = {
            content_parts: [
              {
                key: 'Topped up {{quota}} with a redemption code, code ID {{id}}',
                params: { quota: `$${s.usd}`, id: 42 },
              },
            ],
          }
        } else if (s.source === 'admin-order') {
          other = {
            content_parts: [
              {
                key: 'Administrator completed the order, amount added: {{quota}}, payment amount: {{amount}}',
                params: { quota: `$${s.usd}`, amount: s.paidAmount },
              },
            ],
          }
        } else if (s.source === 'online') {
          other = {
            content_parts: [
              {
                key: 'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
                params: { quota: `$${s.usd}`, amount: s.paidAmount },
              },
            ],
          }
        } else if (s.source === 'adjust') {
          other = {
            op: {
              action: s.adjustOverride ? 'user.quota_override' : 'user.quota_add',
              params: s.adjustOverride
                ? { to: `$${s.usd}` }
                : { quota: `$${s.usd}` },
            },
          }
        } else if (s.source === 'subscription') {
          other = {
            content_parts: [
              {
                key: 'Subscription purchased: Pro',
                params: { quota: `$${s.usd}` },
              },
            ],
          }
        }
        if (s.method) {
          other.admin_info = { payment_method: s.method }
        }

        const row = toConsoleTopupRow(
          makeUsageLog({
            type: LOG_TYPE_ENUM.TOPUP,
            other: JSON.stringify(other),
            content: 'fallback',
          }),
          identityT
        )

        expect(row.source).toBe(s.source)
        if (s.source !== 'other') {
          expect(row.credited).toBe(`$${s.usd.toFixed(2)}`)
        } else {
          expect(row.credited).toBe('')
        }

        if (s.source === 'online' || s.source === 'admin-order') {
          expect(row.paid).not.toBe('')
          if (s.method.startsWith('usdt.')) {
            expect(row.paid.endsWith(' USDT')).toBe(true)
            expect(row.method).toBe('USDT · BEP20')
          } else if (s.method.startsWith('usdc.')) {
            expect(row.paid.endsWith(' USDC')).toBe(true)
            expect(row.method).toBe('USDC · TRC20')
          }
        } else {
          expect(row.paid).toBe('')
        }
      },
      { runs: RUNS, label: 'topup-row-classification' }
    )
  })

  // Real bug caught by PBT: creditedText() strips non-[0-9.] chars and runs
  // `Number('') === 0`, so non-empty strings without any digit (e.g. "N/A", "$")
  // falsely render as "$0.00" instead of "".
  it.fails(
    'KNOWN BUG (topup-row creditedText): non-numeric quota strings should produce empty string, not $0.00',
    () => {
      forAll(
        arb.string({
          minLength: 1,
          maxLength: 16,
          charset: 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ$-_/: ',
        }),
        (nonNumericQuota) => {
          if (!nonNumericQuota.trim()) return
          const other = {
            content_parts: [
              {
                key: 'Topped up {{quota}} with a redemption code, code ID {{id}}',
                params: { quota: nonNumericQuota, id: 1 },
              },
            ],
          }
          const row = toConsoleTopupRow(
            makeUsageLog({
              type: LOG_TYPE_ENUM.TOPUP,
              other: JSON.stringify(other),
            }),
            identityT
          )
          expect(row.credited).toBe('')
        },
        { runs: RUNS, label: 'topup-row-non-numeric-quota' }
      )
    }
  )

  it('compactTokens formats any finite/non-finite token count without NaN or negative text', () => {
    forAll(
      arb.oneOf(
        arb.int(-1000, 50_000_000),
        arb.constant(Number.NaN),
        arb.constant(Number.POSITIVE_INFINITY),
        arb.constant(Number.NEGATIVE_INFINITY)
      ),
      (n) => {
        const out = compactTokens(n)
        expect(out).not.toContain('NaN')
        expect(out).not.toContain('Infinity')
        expect(out.startsWith('-')).toBe(false)
        if (!Number.isFinite(n) || n <= 0) {
          expect(out).toBe('0')
        }
      },
      { runs: RUNS, label: 'compact-tokens-format' }
    )
  })
})
