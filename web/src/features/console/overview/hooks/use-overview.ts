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
import { useQuery } from '@tanstack/react-query'
import dayjs from 'dayjs'

import { getUserQuotaDates } from '@/features/dashboard/api'
import { getApiKeys } from '@/features/keys/api'
import { getAllLogs, getUserLogs } from '@/features/usage-logs/api'
import { LOG_TYPE_ENUM } from '@/features/usage-logs/constants'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import { requireServerSuccess } from '@/lib/server-error-message'

import { GIFT_VALID_DAYS, activeGift } from '../../lib/gift-expiry'

/**
 * Whose data the overview shows: an administrator sees every user's usage
 * by default (`all`, the admin endpoints), anyone else only their own.
 */
export type OverviewScope = 'all' | 'self'

/** Usage rows from the start of this month (hourly buckets). */
export function useMonthUsage(scope: OverviewScope = 'self') {
  return useQuery({
    queryKey: ['console', 'overview', 'month-usage', scope],
    queryFn: async () => {
      const now = dayjs()
      // The 7-day chart may reach back into last month.
      const monthStart = now.startOf('month')
      const weekStart = now.startOf('day').subtract(6, 'day')
      const start = monthStart.isBefore(weekStart) ? monthStart : weekStart
      const response = requireServerSuccess(
        await getUserQuotaDates(
          {
            start_timestamp: start.unix(),
            end_timestamp: now.unix(),
            default_time: 'hour',
          },
          scope === 'all'
        )
      )
      return response.data ?? []
    },
    meta: { errorToast: false },
  })
}

/** Request totals this month: successful (consume) and failed (error) logs. */
export function useMonthRequestTotals(scope: OverviewScope = 'self') {
  const fetchLogs = scope === 'all' ? getAllLogs : getUserLogs
  return useQuery({
    queryKey: ['console', 'overview', 'month-totals', scope],
    queryFn: async () => {
      const start = dayjs().startOf('month').unix()
      const end = dayjs().unix()
      const [ok, failed] = await Promise.all(
        [LOG_TYPE_ENUM.CONSUME, LOG_TYPE_ENUM.ERROR].map(async (type) => {
          const response = requireServerSuccess(
            await fetchLogs({
              p: 1,
              page_size: 1,
              type,
              start_timestamp: start,
              end_timestamp: end,
            })
          )
          return response.data?.total ?? 0
        })
      )
      return { ok, failed }
    },
    meta: { errorToast: false },
  })
}

/** Latest successful requests (used for the table and the cache average). */
export function useRecentRequests(
  pageSize: number,
  scope: OverviewScope = 'self'
) {
  const fetchLogs = scope === 'all' ? getAllLogs : getUserLogs
  return useQuery({
    queryKey: ['console', 'overview', 'recent', pageSize, scope],
    queryFn: async () => {
      const response = requireServerSuccess(
        await fetchLogs({
          p: 1,
          page_size: pageSize,
          type: LOG_TYPE_ENUM.CONSUME,
        })
      )
      return (response.data?.items ?? []) as UsageLog[]
    },
    meta: { errorToast: false },
  })
}

/** Whether the user has created any key (for the onboarding checklist). */
export function useHasKeys(enabled: boolean) {
  return useQuery({
    queryKey: ['console', 'overview', 'has-keys'],
    queryFn: async () => {
      const response = requireServerSuccess(await getApiKeys({ p: 1, size: 1 }))
      return (response.data?.total ?? 0) > 0
    },
    enabled,
    meta: { errorToast: false },
  })
}

/** The user's unexpired sign-up bonus, if any (own system logs only). */
export function useSignupGift(enabled: boolean) {
  return useQuery({
    queryKey: ['console', 'overview', 'signup-gift'],
    queryFn: async () => {
      const now = dayjs().unix()
      const response = requireServerSuccess(
        await getUserLogs({
          p: 1,
          page_size: 20,
          type: LOG_TYPE_ENUM.SYSTEM,
          start_timestamp: now - (GIFT_VALID_DAYS + 1) * 86400,
          end_timestamp: now,
        })
      )
      return activeGift((response.data?.items ?? []) as UsageLog[], now)
    },
    enabled,
    meta: { errorToast: false },
  })
}
