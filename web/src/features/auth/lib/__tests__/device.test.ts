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
import { beforeEach, describe, expect, it } from 'vitest'

import {
  DEVICE_ID_KEY,
  collectDeviceSignals,
  deviceFingerprintSource,
  getDeviceId,
} from '../device'

const HEX = /^[0-9a-f]+$/

describe('sign-up device signals', () => {
  beforeEach(() => {
    window.localStorage.clear()
    document.cookie = `${DEVICE_ID_KEY}=; max-age=0; path=/`
  })

  it('creates one device id and keeps returning it', () => {
    const first = getDeviceId()
    expect(first).toMatch(HEX)
    expect(first).toHaveLength(32)
    expect(getDeviceId()).toBe(first)
    expect(window.localStorage.getItem(DEVICE_ID_KEY)).toBe(first)
  })

  it('restores the id from the cookie after local storage is cleared', () => {
    const first = getDeviceId()
    window.localStorage.clear()
    expect(getDeviceId()).toBe(first)
  })

  it('ignores a tampered stored id and mints a new valid one', () => {
    window.localStorage.setItem(DEVICE_ID_KEY, "x'; drop table")
    const id = getDeviceId()
    expect(id).toMatch(HEX)
    expect(id).toHaveLength(32)
  })

  it('builds the fingerprint from stable browser traits, not the id', () => {
    const source = deviceFingerprintSource()
    expect(source).toContain(navigator.userAgent)
    expect(source).toContain(String(screen.width))
    expect(source).not.toContain(getDeviceId())
  })

  it('returns a hex device id and a 64-char hex fingerprint', async () => {
    const { device_id, device_fp } = await collectDeviceSignals()
    expect(device_id).toMatch(HEX)
    expect(device_fp).toMatch(HEX)
    expect(device_fp).toHaveLength(64)
    const again = await collectDeviceSignals()
    expect(again).toEqual({ device_id, device_fp })
  })
})
