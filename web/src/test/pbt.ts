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

/**
 * Zero-dependency deterministic Property-Based Testing (PBT) helper for Vitest.
 * Uses Mulberry32 seeded PRNG + automatic shrinking to report minimal
 * counterexamples with reproducible seeds.
 */

export const DEFAULT_PBT_SEED = 0x5045524f // "PERO"
export const DEFAULT_PBT_RUNS = 250

export class SeededRng {
  private state: number

  constructor(seed: number) {
    this.state = seed >>> 0
  }

  /** Uniform float in [0, 1). */
  next(): number {
    this.state = (this.state + 0x6d2b79f5) >>> 0
    let t = Math.imul(this.state ^ (this.state >>> 15), 1 | this.state)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }

  int(min: number, max: number): number {
    if (max <= min) return min
    return min + Math.floor(this.next() * (max - min + 1))
  }

  bool(): boolean {
    return this.next() < 0.5
  }

  pick<T>(items: readonly T[]): T {
    return items[this.int(0, items.length - 1)]
  }
}

export interface Arbitrary<T> {
  generate(rng: SeededRng): T
  shrink?(value: T): Iterable<T>
}

function hashLabel(label: string): number {
  let h = 2166136261 >>> 0
  for (let i = 0; i < label.length; i++) {
    h ^= label.charCodeAt(i)
    h = Math.imul(h, 16777619) >>> 0
  }
  return h
}

function* shrinkNumber(n: number, min = 0): Iterable<number> {
  if (!Number.isFinite(n) || n === min) return
  if (min <= 0 && n !== 0) yield 0
  if (n > min) {
    let target = min
    let current = n
    while (current - target > 1) {
      const mid = Math.trunc(target + (current - target) / 2)
      if (mid === current) break
      yield mid
      current = mid
    }
    if (n - 1 >= min) yield n - 1
  } else if (n < min) {
    yield min
  }
}

function* shrinkString(s: string, minLen = 0): Iterable<string> {
  if (s.length <= minLen) return
  if (minLen === 0) yield ''
  if (s.length > minLen + 1) {
    const mid = Math.max(minLen, Math.floor(s.length / 2))
    yield s.slice(0, mid)
    if (s.length - mid >= minLen) yield s.slice(mid)
  }
  for (let i = 0; i < s.length && i < 16; i++) {
    const candidate = s.slice(0, i) + s.slice(i + 1)
    if (candidate.length >= minLen) yield candidate
  }
}

function* shrinkArray<T>(
  arr: readonly T[],
  minLen: number,
  itemArb: Arbitrary<T>
): Iterable<T[]> {
  if (arr.length > minLen) {
    if (minLen === 0) yield []
    const mid = Math.max(minLen, Math.floor(arr.length / 2))
    if (mid < arr.length) yield arr.slice(0, mid)
    for (let i = 0; i < arr.length; i++) {
      const next = [...arr.slice(0, i), ...arr.slice(i + 1)]
      if (next.length >= minLen) yield next
    }
  }
  if (itemArb.shrink) {
    for (let i = 0; i < arr.length; i++) {
      for (const shrunkItem of itemArb.shrink(arr[i])) {
        const next = [...arr]
        next[i] = shrunkItem
        yield next
      }
    }
  }
}

export const arb = {
  int(min: number, max: number): Arbitrary<number> {
    return {
      generate: (rng) => rng.int(min, max),
      shrink: (v) => shrinkNumber(v, min),
    }
  },

  nat(max = 100_000): Arbitrary<number> {
    return arb.int(0, max)
  },

  float(min: number, max: number): Arbitrary<number> {
    return {
      generate: (rng) => min + rng.next() * (max - min),
      shrink: (v) => {
        const out: number[] = []
        if (min <= 0 && max >= 0 && v !== 0) out.push(0)
        const rounded = Math.round(v * 100) / 100
        if (rounded !== v && rounded >= min && rounded <= max) out.push(rounded)
        return out
      },
    }
  },

  bool(): Arbitrary<boolean> {
    return {
      generate: (rng) => rng.bool(),
      shrink: (v) => (v ? [false] : []),
    }
  },

  constant<T>(value: T): Arbitrary<T> {
    return { generate: () => value }
  },

  constantFrom<T>(...values: readonly T[]): Arbitrary<T> {
    return {
      generate: (rng) => rng.pick(values),
      shrink: (v) => (v === values[0] ? [] : [values[0]]),
    }
  },

  string(opts?: {
    minLength?: number
    maxLength?: number
    charset?: string
  }): Arbitrary<string> {
    const minLength = opts?.minLength ?? 0
    const maxLength = opts?.maxLength ?? 24
    const charset =
      opts?.charset ??
      'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./ :@?&#=中文字'
    return {
      generate: (rng) => {
        const len = rng.int(minLength, maxLength)
        let out = ''
        for (let i = 0; i < len; i++) {
          out += charset[rng.int(0, charset.length - 1)]
        }
        return out
      },
      shrink: (v) => shrinkString(v, minLength),
    }
  },

  hexString(length: number, mixedCase = true): Arbitrary<string> {
    const chars = mixedCase
      ? '0123456789abcdefABCDEF'
      : '0123456789abcdef'
    return {
      generate: (rng) => {
        let out = ''
        for (let i = 0; i < length; i++) {
          out += chars[rng.int(0, chars.length - 1)]
        }
        return out
      },
    }
  },

  array<T>(
    item: Arbitrary<T>,
    opts?: { minLength?: number; maxLength?: number }
  ): Arbitrary<T[]> {
    const minLength = opts?.minLength ?? 0
    const maxLength = opts?.maxLength ?? 8
    return {
      generate: (rng) => {
        const len = rng.int(minLength, maxLength)
        const out: T[] = []
        for (let i = 0; i < len; i++) out.push(item.generate(rng))
        return out
      },
      shrink: (v) => shrinkArray(v, minLength, item),
    }
  },

  option<T>(inner: Arbitrary<T>, nilWeight = 0.25): Arbitrary<T | undefined> {
    return {
      generate: (rng) => (rng.next() < nilWeight ? undefined : inner.generate(rng)),
      shrink: (v) => {
        if (v === undefined) return []
        const out: (T | undefined)[] = [undefined]
        if (inner.shrink) {
          for (const s of inner.shrink(v)) out.push(s)
        }
        return out
      },
    }
  },

  oneOf<T>(...arbs: readonly Arbitrary<T>[]): Arbitrary<T> {
    return {
      generate: (rng) => rng.pick(arbs).generate(rng),
    }
  },

  record<T extends Record<string, unknown>>(
    spec: { [K in keyof T]: Arbitrary<T[K]> }
  ): Arbitrary<T> {
    const keys = Object.keys(spec) as (keyof T)[]
    return {
      generate: (rng) => {
        const obj = {} as T
        for (const k of keys) obj[k] = spec[k].generate(rng)
        return obj
      },
      *shrink(value: T): Iterable<T> {
        for (const k of keys) {
          const s = spec[k].shrink
          if (!s) continue
          for (const candidateVal of s(value[k])) {
            yield { ...value, [k]: candidateVal }
          }
        }
      },
    }
  },

  tuple<T extends readonly unknown[]>(
    ...arbs: { [K in keyof T]: Arbitrary<T[K]> }
  ): Arbitrary<T> {
    return {
      generate: (rng) => arbs.map((a) => a.generate(rng)) as unknown as T,
      *shrink(value: T): Iterable<T> {
        for (let i = 0; i < arbs.length; i++) {
          const s = arbs[i].shrink
          if (!s) continue
          for (const candidateVal of s(value[i])) {
            const copy = [...value]
            copy[i] = candidateVal
            yield copy as unknown as T
          }
        }
      },
    }
  },

  map<A, B>(source: Arbitrary<A>, fn: (a: A) => B): Arbitrary<B> {
    return {
      generate: (rng) => fn(source.generate(rng)),
    }
  },
}

export interface ForAllOptions {
  runs?: number
  seed?: number
  label?: string
}

function runProp<T>(prop: (v: T) => void | boolean, value: T): unknown | null {
  try {
    const res = prop(value)
    if (res === false) return new Error('Property returned false')
    return null
  } catch (err) {
    return err
  }
}

/**
 * Executes `runs` deterministic samples against `prop`. On failure, shrinks
 * the counterexample and throws an error containing seed and minimal witness.
 */
export function forAll<T>(
  arbitrary: Arbitrary<T>,
  prop: (value: T) => void | boolean,
  options?: ForAllOptions
): void {
  const runs = options?.runs ?? DEFAULT_PBT_RUNS
  const baseSeed = options?.seed ?? DEFAULT_PBT_SEED
  const seed = options?.label
    ? (baseSeed ^ hashLabel(options.label)) >>> 0
    : baseSeed
  const rng = new SeededRng(seed)

  for (let i = 0; i < runs; i++) {
    const sample = arbitrary.generate(rng)
    const err = runProp(prop, sample)
    if (err !== null) {
      let minimal = sample
      let minimalErr = err
      let shrinkSteps = 0
      if (arbitrary.shrink) {
        for (let step = 0; step < 120; step++) {
          let improved = false
          for (const cand of arbitrary.shrink(minimal)) {
            const candErr = runProp(prop, cand)
            if (candErr !== null) {
              minimal = cand
              minimalErr = candErr
              shrinkSteps++
              improved = true
              break
            }
          }
          if (!improved) break
        }
      }
      const msg =
        minimalErr instanceof Error ? minimalErr.message : String(minimalErr)
      throw new Error(
        `PBT${options?.label ? `[${options.label}]` : ''} failed at run ${i + 1}/${runs} (seed=0x${seed.toString(16)}, shrinks=${shrinkSteps})\n` +
          `Minimal counterexample: ${JSON.stringify(minimal)}\n` +
          `Error: ${msg}`
      )
    }
  }
}
