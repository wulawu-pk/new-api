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

import { GIFT_VALID_DAYS, activeGift, type GiftLog } from '../gift-expiry'

const DAY = 86400
const T0 = 1797172044 // a real grant time (log 49042)

// Contents as the server writes them (copied from production logs).
const grantNew = (at: number, quota = 1000000): GiftLog => ({
  type: 4,
  content: 'openprice 注册赠金：$2 已到账，3 天内有效，过期收回未用完部分',
  quota,
  created_at: at,
})
const grantOld = (at: number, quota = 1500000): GiftLog => ({
  type: 4,
  content: 'openprice 注册赠金：$3 已到账',
  quota,
  created_at: at,
})
const clawback = (at: number): GiftLog => ({
  type: 4,
  content: '注册赠金已过期：到账满 3 天，未用完的 $1.23 已收回',
  quota: 615425,
  created_at: at,
})

describe('activeGift', () => {
  it('shows an unexpired bonus with its amount and expiry time', () => {
    expect(activeGift([grantNew(T0)], T0 + DAY)).toEqual({
      quota: 1000000,
      grantedAt: T0,
      expiresAt: T0 + GIFT_VALID_DAYS * DAY,
    })
  })

  it('recognises the older grant wording and other campaign prefixes', () => {
    expect(activeGift([grantOld(T0)], T0 + 60)?.quota).toBe(1500000)
    const icecat = { ...grantNew(T0), content: 'ICECAT 注册赠金：$2 已到账' }
    expect(activeGift([icecat], T0 + 60)?.expiresAt).toBe(T0 + 3 * DAY)
  })

  it('still shows one second before expiry', () => {
    expect(activeGift([grantNew(T0)], T0 + 3 * DAY - 1)).not.toBeNull()
  })

  it('hides at exactly the expiry time', () => {
    expect(activeGift([grantNew(T0)], T0 + 3 * DAY)).toBeNull()
  })

  it('hides once the unused part was taken back', () => {
    const logs = [clawback(T0 + 3 * DAY + 300), grantNew(T0)]
    expect(activeGift(logs, T0 + 3 * DAY + 400)).toBeNull()
  })

  it('hides a taken-back bonus even when the browser clock is behind', () => {
    const logs = [clawback(T0 + 3 * DAY + 300), grantNew(T0)]
    expect(activeGift(logs, T0 + DAY)).toBeNull()
  })

  it('hides after expiry when the bonus was used up (no take-back log)', () => {
    expect(activeGift([grantNew(T0)], T0 + 3 * DAY + 3600)).toBeNull()
  })

  it('returns null without any bonus', () => {
    expect(activeGift([], T0)).toBeNull()
    const other: GiftLog[] = [
      { type: 4, content: '管理员调整额度', quota: 500000, created_at: T0 },
      { type: 1, content: '在线充值成功', quota: 500000, created_at: T0 },
      { type: 4, created_at: T0 },
    ]
    expect(activeGift(other, T0 + 60)).toBeNull()
  })

  it('ignores grant-like text that is not a system log', () => {
    expect(activeGift([{ ...grantNew(T0), type: 2 }], T0 + 60)).toBeNull()
  })

  it('uses the newest grant when an older one was already taken back', () => {
    const second = T0 + 5 * DAY
    const logs = [
      grantNew(second, 1000000),
      clawback(T0 + 3 * DAY),
      grantOld(T0),
    ]
    expect(activeGift(logs, second + 60)).toMatchObject({
      quota: 1000000,
      grantedAt: second,
    })
  })
})
