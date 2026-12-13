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
import { LOG_TYPE_ENUM } from '@/features/usage-logs/constants'

/**
 * Sign-up bonuses expire: GIFT_VALID_DAYS after the bonus arrives, whatever
 * part of it is still unspent is taken back (server timer
 * `pero_gift_expiry.run()`). The bonus and the take-back are both system logs
 * (type 4), so the console finds the newest bonus and shows when it expires.
 */
export const GIFT_VALID_DAYS = 3

const DAY = 86400
const GRANT = /注册(赠金|奖励)：\$[\d.]+ 已到账/
const EXPIRED = /^注册赠金已过期/

export type GiftLog = {
  type: number
  content?: string
  quota?: number
  created_at: number
}

export type ActiveGift = {
  /** Bonus amount in quota units. */
  quota: number
  grantedAt: number
  /** Unix seconds. */
  expiresAt: number
}

/** The newest sign-up bonus that has not expired yet, or null. */
export function activeGift(logs: GiftLog[], nowSec: number): ActiveGift | null {
  let grant: GiftLog | null = null
  let expiredAt = -1
  for (const log of logs) {
    if (log.type !== LOG_TYPE_ENUM.SYSTEM || !log.content) continue
    if (GRANT.test(log.content)) {
      if (!grant || log.created_at > grant.created_at) grant = log
    } else if (EXPIRED.test(log.content)) {
      expiredAt = Math.max(expiredAt, log.created_at)
    }
  }
  if (!grant || expiredAt >= grant.created_at) return null
  const expiresAt = grant.created_at + GIFT_VALID_DAYS * DAY
  if (nowSec >= expiresAt) return null
  return { quota: grant.quota ?? 0, grantedAt: grant.created_at, expiresAt }
}
