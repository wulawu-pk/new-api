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
import type { UsageLog } from '@/features/usage-logs/data/schema'
import {
  parseLogOther,
  renderAuditContent,
  renderLogContent,
} from '@/features/usage-logs/lib/format'
import { getCoinOfPaymentMethod } from '@/features/wallet/lib/payment'
import { formatLogQuota } from '@/lib/format'

type Translate = (key: string, opts?: Record<string, unknown>) => string

/** How the balance was added, as the admin top-up view names it. */
export type TopupSource =
  | 'redemption'
  | 'online'
  | 'admin-order'
  | 'adjust'
  | 'subscription'
  | 'other'

/** Display facts of one top-up log (type 1) for the admin logs page. */
export type ConsoleTopupRow = {
  id: number
  createdAt: number
  username: string
  source: TopupSource
  /** Credited amount as text (`$50.00`), or '' when the log has none. */
  credited: string
  /** Amount paid, e.g. `2 USDT`; '' when nothing was paid. */
  paid: string
  /** Payment method the order used (admin view only); '' when unknown. */
  method: string
  /** The log's own sentence in the viewer's language. */
  detail: string
}

const REDEEM_KEY = 'Topped up {{quota}} with a redemption code, code ID {{id}}'
const ADMIN_ORDER_KEY =
  'Administrator completed the order, amount added: {{quota}}, payment amount: {{amount}}'
const ONLINE_KEYS = new Set([
  'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
  '{{provider}} top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
])

export const TOPUP_SOURCE_LABEL: Record<TopupSource, string> = {
  redemption: 'Redemption Code',
  online: 'Online top-up',
  'admin-order': 'Completed by admin',
  adjust: 'Adjust user quota',
  subscription: 'Subscription',
  other: 'Other',
}

/** `＄50.000000` or `$1.5` → `$50.00`; a number is a raw quota. */
function creditedText(value: unknown): string {
  if (typeof value === 'number' && Number.isFinite(value)) {
    return formatLogQuota(value)
  }
  if (typeof value !== 'string') return ''
  // `"$"`, `"N/A"` and `"pending"` clean down to nothing; `Number('')` is 0 and
  // would show a fake `$0.00`, so reject an empty or malformed number first.
  const cleaned = value.replaceAll(/[^0-9.]/g, '')
  if (!cleaned) return ''
  const usd = Number(cleaned)
  if (!Number.isFinite(usd)) return ''
  return `$${usd.toFixed(2)}`
}

/** `2.000000` → `2`, with the coin when the method is a crypto one. */
function paidText(value: unknown, method: string): string {
  if (value == null || value === '') return ''
  const amount = Number(value)
  if (!Number.isFinite(amount) || amount <= 0) return ''
  const text = String(Number(amount.toFixed(6)))
  const coin = getCoinOfPaymentMethod(method)
  return coin ? `${text} ${coin}` : text
}

/** `usdt.bep20` → `USDT · BEP20`; other methods as stored. */
function methodText(method: string): string {
  const [coin, network] = method.split('.')
  if (network && (coin === 'usdt' || coin === 'usdc')) {
    return `${coin.toUpperCase()} · ${network.toUpperCase()}`
  }
  return method
}

export function toConsoleTopupRow(
  log: UsageLog,
  t: Translate
): ConsoleTopupRow {
  const other = parseLogOther(log.other)
  const part = other?.content_parts?.[0]
  const action = other?.op?.action ?? ''
  const method =
    other?.admin_info?.payment_method ??
    other?.admin_info?.callback_payment_method ??
    ''

  let source: TopupSource = 'other'
  if (part?.key === REDEEM_KEY) source = 'redemption'
  else if (part?.key === ADMIN_ORDER_KEY) source = 'admin-order'
  else if (part?.key && ONLINE_KEYS.has(part.key)) source = 'online'
  else if (action.startsWith('user.quota_')) source = 'adjust'
  else if (part?.key?.startsWith('Subscription purchased')) {
    source = 'subscription'
  }

  let credited = ''
  if (source === 'adjust') {
    const params = other?.op?.params ?? {}
    credited = creditedText(
      action === 'user.quota_override' ? params.to : params.quota
    )
  } else {
    credited = creditedText(part?.params?.quota)
  }

  return {
    id: log.id,
    createdAt: log.created_at,
    username: log.username ?? '',
    source,
    credited,
    paid:
      source === 'online' || source === 'admin-order'
        ? paidText(part?.params?.amount, method)
        : '',
    method: method ? methodText(method) : '',
    detail:
      renderAuditContent(other, t) ?? renderLogContent(other, t) ?? log.content,
  }
}
