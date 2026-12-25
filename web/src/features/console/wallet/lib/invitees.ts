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
import { api } from '@/lib/api'

export const INVITEES_PAGE_SIZE = 20
/** The list and the month estimate refresh this often on page 1. */
export const INVITEES_LIVE_MS = 30_000

export type Invitee = {
  /** Masked by the server, e.g. `3***@q***.com`. */
  email: string | null
  created_at: number
  /** Null when the account has no commission rule. */
  month_commission_quota: number | null
  total_commission_quota: number | null
}

export type InviteesPage = {
  total: number
  offset: number
  limit: number
  share_rate: number | string | null
  month_start: number
  month_commission_quota: number | null
  total_commission_quota: number | null
  items: Invitee[]
}

type InviteesResponse = {
  success: boolean
  message?: string
  message_key?: string
  data?: InviteesPage
}

export async function getInvitees(
  page: number,
  pageSize = INVITEES_PAGE_SIZE
): Promise<InviteesResponse> {
  const res = await api.get('/api/user/aff/invitees', {
    params: { p: page, page_size: pageSize },
  })
  return res.data
}

/** `0.10` → `10%`; null when the account has no commission rule. */
export function sharePercent(rate: InviteesPage['share_rate']): string | null {
  if (rate == null || rate === '') return null
  const n = Number(rate)
  if (!Number.isFinite(n)) return null
  return `${Math.round(n * 10000) / 100}%`
}
