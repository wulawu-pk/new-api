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
import { describe, expect, test } from 'vitest'

import { formatCacheHitRate, getCacheHitRate } from '../cache-hit-rate'

describe('Domain F invariants: cache-hit-rate.ts', () => {
  test('F5: getCacheHitRate obeys null semantics and [0, 1] bounds', () => {
    // Zero cache activity returns null
    expect(getCacheHitRate({ promptTokens: 1000, other: {} })).toBeNull()
    expect(
      getCacheHitRate({
        promptTokens: 1000,
        other: { cache_tokens: 0, cache_creation_tokens: 0 },
      })
    ).toBeNull()

    // Anthropic semantic with promptTokens > 0 is strictly < 1
    const rate = getCacheHitRate({
      promptTokens: 1,
      other: { usage_semantic: 'anthropic', cache_tokens: 999999 },
    })
    expect(rate).not.toBeNull()
    expect(rate!).toBeGreaterThanOrEqual(0)
    expect(rate!).toBeLessThan(1)
    expect(formatCacheHitRate(rate!)).toBe('99.9%')
  })

  test('F6 (PROVED): IEEE-754 Float64 exactness for all 0.1%..99.9% and strict <100% for max float < 1', () => {
    for (let k = 1; k <= 999; k++) {
      const rate = getCacheHitRate({
        promptTokens: 1000,
        other: { cache_tokens: k },
      })
      expect(rate).not.toBeNull()
      const expected = `${Number((k / 10).toFixed(1))}%`
      expect(formatCacheHitRate(rate!)).toBe(expected)
    }

    // Largest IEEE-754 binary64 strictly below 1.0: 1 - Number.EPSILON / 2
    const maxBelowOne = 1 - Number.EPSILON / 2
    expect(maxBelowOne).toBeLessThan(1)
    expect(formatCacheHitRate(maxBelowOne)).toBe('99.9%')
  })
})
