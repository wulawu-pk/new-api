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

import { successRateClass } from '@/features/console/lib/success-rate'
import {
  ACCOUNT_PATHS,
  CONSOLE_WINDOWS,
  customerConsoleRedirect,
  findConsoleWindow,
  isAccountPath,
  isConsolePath,
} from '@/features/console/lib/windows'
import { resolveLegacyRoute } from '@/lib/legacy-route'

import { arb, forAll, SeededRng } from './pbt'

const RUNS = 250

function randomizeCase(input: string, rng: SeededRng): string {
  let out = ''
  for (const ch of input) {
    out += rng.bool() ? ch.toUpperCase() : ch.toLowerCase()
  }
  return out
}

describe('PBT: legacy-route.ts', () => {
  const slugArb = arb.string({
    minLength: 1,
    maxLength: 18,
    charset: 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._',
  })

  const queryPairArb = arb.record({
    k: arb.string({ minLength: 1, maxLength: 10, charset: 'abcdefghijklmnopqrstuvwxyz' }),
    v: arb.string({ minLength: 1, maxLength: 14, charset: 'abcdefghijklmnopqrstuvwxyz0123456789-_' }),
  })

  const hashArb = arb.option(
    arb.string({ minLength: 1, maxLength: 12, charset: 'abcdefghijklmnopqrstuvwxyz0123456789-_' })
  )

  it('redirects /about and /rankings to / for any casing, trailing slashes, query, and hash', () => {
    forAll(
      arb.record({
        base: arb.constantFrom('/about', '/rankings'),
        caseSeed: arb.int(1, 0x7fffffff),
        trailingSlashes: arb.int(0, 5),
        queries: arb.array(queryPairArb, { minLength: 0, maxLength: 3 }),
        hash: hashArb,
      }),
      ({ base, caseSeed, trailingSlashes, queries, hash }) => {
        const path =
          randomizeCase(base, new SeededRng(caseSeed)) +
          '/'.repeat(trailingSlashes)
        const qs =
          queries.length > 0
            ? `?${queries.map((q) => `${q.k}=${q.v}`).join('&')}`
            : ''
        const frag = hash ? `#${hash}` : ''
        expect(resolveLegacyRoute(`${path}${qs}${frag}`)).toBe('/')
      },
      { runs: RUNS, label: 'legacy-about-rankings' }
    )
  })

  it('redirects /pricing/<x> to /pricing for any casing/trailing slashes while preserving query & fragment', () => {
    forAll(
      arb.record({
        modelSlug: slugArb,
        caseSeed: arb.int(1, 0x7fffffff),
        trailingSlashes: arb.int(0, 5),
        queries: arb.array(queryPairArb, { minLength: 0, maxLength: 3 }),
        hash: hashArb,
      }),
      ({ modelSlug, caseSeed, trailingSlashes, queries, hash }) => {
        // Avoid pure dot segments (`.` / `..`) which URL resolution collapses before route matching
        const safeSlug = /^\.+$/.test(modelSlug) ? `m-${modelSlug}` : modelSlug
        const prefix = randomizeCase('/pricing', new SeededRng(caseSeed))
        const qs =
          queries.length > 0
            ? `?${queries.map((q) => `${q.k}=${q.v}`).join('&')}`
            : ''
        const frag = hash ? `#${hash}` : ''
        const raw = `${prefix}/${safeSlug}${'/'.repeat(trailingSlashes)}${qs}${frag}`

        const resolved = resolveLegacyRoute(raw)
        expect(resolved).not.toBeNull()
        if (resolved === null) return
        const parsed = new URL(resolved, 'https://legacy-route.invalid')
        expect(parsed.pathname).toBe('/pricing')
        for (const q of queries) {
          expect(parsed.searchParams.getAll(q.k)).toContain(q.v)
        }
        expect(parsed.hash).toBe(frag)

        // Bare /pricing (any case/trailing slashes) must NOT redirect to avoid a loop
        const bare = `${prefix}${'/'.repeat(trailingSlashes)}${qs}${frag}`
        expect(resolveLegacyRoute(bare)).toBeNull()
      },
      { runs: RUNS, label: 'legacy-pricing-subpath' }
    )
  })

  it('maps legacy console & settings routes safely, resisting prototype keys and open redirects', () => {
    const legacyPaths = [
      '/login',
      '/forbidden',
      '/console',
      '/console/topup',
      '/console/token',
      '/console/log',
      '/console/user',
      '/console/channel',
      '/console/models',
      '/console/personal',
      '/console/setting',
      '/console/chat',
      '/console/unknown-subpage',
    ] as const

    const tabArb = arb.constantFrom(
      'operation',
      'dashboard',
      'payment',
      'ratio',
      'ratelimit',
      'models',
      'system',
      'other',
      'unknown',
      'constructor',
      '__proto__',
      'toString',
      'valueOf',
      'hasOwnProperty'
    )

    forAll(
      arb.record({
        base: arb.constantFrom(...legacyPaths),
        caseSeed: arb.int(1, 0x7fffffff),
        trailingSlashes: arb.int(0, 4),
        tab: tabArb,
        extra: queryPairArb,
        hash: hashArb,
      }),
      ({ base, caseSeed, trailingSlashes, tab, extra, hash }) => {
        const path =
          randomizeCase(base, new SeededRng(caseSeed)) +
          '/'.repeat(trailingSlashes)
        const qs =
          base === '/console/setting'
            ? `?tab=${randomizeCase(tab, new SeededRng(caseSeed + 7))}&${extra.k}=${extra.v}`
            : `?${extra.k}=${extra.v}`
        const frag = hash ? `#${hash}` : ''

        const resolved = resolveLegacyRoute(`${path}${qs}${frag}`)
        expect(resolved).not.toBeNull()
        if (resolved === null) return
        // Must always be a safe relative path (single leading slash, never protocol-relative)
        expect(resolved.startsWith('/')).toBe(true)
        expect(resolved.startsWith('//')).toBe(false)

        const parsed = new URL(resolved, 'https://legacy-route.invalid')
        expect(parsed.searchParams.get(extra.k)).toBe(extra.v)
        expect(parsed.hash).toBe(frag)

        // Prototype keys on /console/setting must fall back to /system-settings
        if (
          base === '/console/setting' &&
          ['constructor', '__proto__', 'toString', 'valueOf', 'hasOwnProperty', 'unknown'].includes(
            tab
          )
        ) {
          expect(parsed.pathname).toBe('/system-settings')
        }
      },
      { runs: RUNS, label: 'legacy-console-and-proto-guard' }
    )
  })

  it('never returns an open redirect or protocol-relative URL for arbitrary adversarial inputs', () => {
    const adversarialArb = arb.oneOf(
      arb.string({ minLength: 0, maxLength: 40 }),
      arb.map(slugArb, (s) => `//evil.com/pricing/${s}`),
      arb.map(slugArb, (s) => `https://evil.com/console/${s}`),
      arb.map(slugArb, (s) => `/console/chat/${s}`),
      arb.constant('javascript:alert(1)'),
      arb.constant('///about///')
    )

    forAll(
      adversarialArb,
      (raw) => {
        const res = resolveLegacyRoute(raw)
        if (res === null) return
        expect(res.startsWith('/')).toBe(true)
        expect(res.startsWith('//')).toBe(false)
        expect(res.toLowerCase().startsWith('javascript:')).toBe(false)
      },
      { runs: RUNS, label: 'legacy-route-no-open-redirect' }
    )
  })
})

describe('PBT: windows.ts (console shell & non-admin route guard)', () => {
  const CONSOLE_PATHS = [
    ...CONSOLE_WINDOWS.map((w) => w.path),
    ...ACCOUNT_PATHS,
  ]

  const LEGACY_ADMIN_PATHS = [
    '/channels',
    '/users',
    '/models',
    '/models/deployments',
    '/redemption-codes',
    '/subscriptions',
    '/playground',
    '/system-settings',
    '/system-settings/site/system-info',
    '/system-settings/billing/model-pricing',
    '/task-plugins',
    '/chat2link',
    '/usage-logs/audit',
    '/usage-logs/drawing',
    '/usage-logs/task',
  ] as const

  it('recognizes all console & account paths regardless of casing and trailing slashes and never redirects them', () => {
    forAll(
      arb.record({
        path: arb.constantFrom(...CONSOLE_PATHS),
        caseSeed: arb.int(1, 0x7fffffff),
        trailingSlashes: arb.int(0, 5),
        isAdmin: arb.bool(),
      }),
      ({ path, caseSeed, trailingSlashes, isAdmin }) => {
        const variant =
          randomizeCase(path, new SeededRng(caseSeed)) +
          '/'.repeat(trailingSlashes)

        expect(isConsolePath(variant)).toBe(true)
        if (ACCOUNT_PATHS.includes(path)) {
          expect(isAccountPath(variant)).toBe(true)
          expect(findConsoleWindow(variant)).toBeUndefined()
        } else {
          expect(isAccountPath(variant)).toBe(false)
          expect(findConsoleWindow(variant)?.path).toBe(path)
        }
        expect(customerConsoleRedirect(variant, isAdmin)).toBeNull()
      },
      { runs: RUNS, label: 'windows-console-paths' }
    )
  })

  it('redirects non-admins away from legacy admin/non-console routes into a console path, while allowing admins', () => {
    const unknownAdminSeg = arb.string({
      minLength: 2,
      maxLength: 14,
      charset: 'abcdefghijklmnopqrstuvwxyz0123456789-',
    })

    const nonConsolePathArb = arb.oneOf(
      arb.constantFrom(...LEGACY_ADMIN_PATHS),
      arb.map(unknownAdminSeg, (s) => `/system-settings/${s}`),
      arb.map(unknownAdminSeg, (s) => `/usage-logs/${s}`),
      arb.map(unknownAdminSeg, (s) => `/admin/${s}`)
    )

    forAll(
      arb.record({
        path: nonConsolePathArb,
        caseSeed: arb.int(1, 0x7fffffff),
        trailingSlashes: arb.int(0, 4),
      }),
      ({ path, caseSeed, trailingSlashes }) => {
        const variant =
          randomizeCase(path, new SeededRng(caseSeed)) +
          '/'.repeat(trailingSlashes)

        // Admin is never redirected
        expect(customerConsoleRedirect(variant, true)).toBeNull()

        // Non-admin MUST be redirected to a valid console shell path (no loop)
        const target = customerConsoleRedirect(variant, false)
        expect(target).not.toBeNull()
        if (target === null) return
        expect(isConsolePath(target)).toBe(true)
        expect(customerConsoleRedirect(target, false)).toBeNull()

        if (path.toLowerCase().startsWith('/usage-logs/')) {
          expect(target).toBe('/usage-logs')
        } else {
          expect(target).toBe('/dashboard')
        }
      },
      { runs: RUNS, label: 'windows-non-admin-redirect' }
    )
  })
})

describe('PBT: success-rate.ts', () => {
  const CLASS_RANK: Record<string, number> = {
    'text-t-bad': 0,
    'text-t-warn': 1,
    'text-t-ok': 2,
  }

  it('partitions [0, 100] (and out-of-range floats) into [90, 100] / [80, 90) / [0, 80) monotonically', () => {
    const percentArb = arb.oneOf(
      arb.float(0, 100),
      arb.float(79.9, 80.1),
      arb.float(89.9, 90.1),
      arb.constantFrom(0, 79.9999, 80, 89.9999, 90, 100)
    )

    forAll(
      arb.tuple(percentArb, percentArb),
      ([a, b]) => {
        const low = Math.min(a, b)
        const high = Math.max(a, b)

        const clsLow = successRateClass(low)
        const clsHigh = successRateClass(high)

        // Exact 3-way partition
        for (const [val, cls] of [
          [low, clsLow],
          [high, clsHigh],
        ] as const) {
          if (val >= 90) expect(cls).toBe('text-t-ok')
          else if (val >= 80) expect(cls).toBe('text-t-warn')
          else expect(cls).toBe('text-t-bad')
        }

        // Monotonicity: higher success rate never gets a worse severity class
        expect(CLASS_RANK[clsLow]).toBeLessThanOrEqual(CLASS_RANK[clsHigh])
      },
      { runs: RUNS, label: 'success-rate-monotonic-partition' }
    )
  })
})
