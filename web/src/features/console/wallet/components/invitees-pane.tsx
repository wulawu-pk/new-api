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
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import dayjs from 'dayjs'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  ConsoleTable,
  ConsoleTableBody,
  ConsoleTableHeader,
  ConsoleTableRow,
  ConsoleTd,
  ConsoleTh,
} from '@/components/terminal/console-table'
import {
  LoadErrorText,
  SkeletonText,
  TableMessageRow,
  TableSkeletonRows,
} from '@/components/terminal/data-states'
import { errorReason } from '@/components/terminal/lib'
import { Pane } from '@/components/terminal/pane'
import { TERM_BUTTON } from '@/components/terminal/styles'
import { Button } from '@/components/ui/button'
import { formatQuota } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import {
  getInvitees,
  INVITEES_LIVE_MS,
  INVITEES_PAGE_SIZE,
  sharePercent,
} from '../lib/invitees'

const COLS = 4

function money(quota: number | null | undefined) {
  return quota == null ? '—' : formatQuota(quota)
}

/** The partner's own invitees, masked emails and live commission estimates. */
export function InviteesPane() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)

  const invitees = useQuery({
    queryKey: ['console', 'aff-invitees', page],
    queryFn: async () => {
      const response = requireServerSuccess(await getInvitees(page))
      return response.data ?? null
    },
    placeholderData: keepPreviousData,
    // Live on page 1 only, so later pages do not shift under the reader.
    // React Query skips intervals while the tab is hidden.
    refetchInterval: page === 1 ? INVITEES_LIVE_MS : false,
    meta: { errorToast: false },
  })

  const data = invitees.data
  const items = data?.items ?? []
  const total = data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / INVITEES_PAGE_SIZE))
  const rate = sharePercent(data?.share_rate ?? null)
  const hasRule = rate != null

  const stats = [
    { label: t('Commission rate'), value: rate ?? '—' },
    {
      label: t('Estimated this month'),
      value: money(data?.month_commission_quota),
      accent: true,
    },
  ]

  return (
    <Pane title={<b>{t('Invitees')}</b>}>
      <div className='flex flex-col gap-4 px-5 pt-6 pb-2'>
        {hasRule && (
          <dl className='m-0 grid grid-cols-3 gap-3 max-sm:grid-cols-1'>
            {stats.map((stat) => (
              <div key={stat.label} className='flex min-w-0 flex-col gap-1'>
                <dt className='text-t-dim text-[13px]'>{stat.label}</dt>
                <dd
                  className={
                    stat.accent
                      ? 'text-t-ok m-0 font-mono text-base'
                      : 'text-t-fg m-0 font-mono text-base'
                  }
                >
                  {data ? stat.value : <SkeletonText />}
                </dd>
              </div>
            ))}
          </dl>
        )}
        {hasRule && (
          <p className='text-t-dim m-0 text-[13.5px] leading-[1.7]'>
            {t(
              'Live estimate from invitee spending, after their signup bonus. It is settled on the 1st of next month.'
            )}
          </p>
        )}
      </div>
      <div className='overflow-x-auto px-1 pt-2 pb-1'>
        <ConsoleTable
          minWidth={620}
          stateMode={
            !invitees.isPending && (invitees.isError || items.length === 0)
          }
        >
          <ConsoleTableHeader>
            <ConsoleTableRow className='hover:bg-transparent'>
              <ConsoleTh>{t('Email')}</ConsoleTh>
              <ConsoleTh>{t('Signup time')}</ConsoleTh>
              <ConsoleTh kind='num'>{t('This month')}</ConsoleTh>
              <ConsoleTh kind='num'>{t('To date')}</ConsoleTh>
            </ConsoleTableRow>
          </ConsoleTableHeader>
          <ConsoleTableBody>
            {invitees.isPending && <TableSkeletonRows cols={COLS} rows={3} />}
            {invitees.isError && (
              <TableMessageRow cols={COLS}>
                <LoadErrorText
                  api='/api/user/aff/invitees'
                  reason={errorReason(invitees.error)}
                  onRetry={() => void invitees.refetch()}
                />
              </TableMessageRow>
            )}
            {data && items.length === 0 && (
              <TableMessageRow cols={COLS}>
                {t(
                  'Nobody has signed up with your link yet. They show up here once they do.'
                )}
              </TableMessageRow>
            )}
            {items.map((row) => (
              <ConsoleTableRow key={`${row.created_at}-${row.email}`}>
                <ConsoleTd kind='mono'>{row.email ?? '—'}</ConsoleTd>
                <ConsoleTd kind='mono'>
                  {dayjs.unix(row.created_at).format('YYYY-MM-DD HH:mm:ss')}
                </ConsoleTd>
                <ConsoleTd kind='num'>
                  <span
                    className={
                      (row.month_commission_quota ?? 0) > 0 ? 'text-t-ok' : ''
                    }
                  >
                    {money(row.month_commission_quota)}
                  </span>
                </ConsoleTd>
                <ConsoleTd kind='num'>
                  {money(row.total_commission_quota)}
                </ConsoleTd>
              </ConsoleTableRow>
            ))}
          </ConsoleTableBody>
        </ConsoleTable>
      </div>
      {data && total > INVITEES_PAGE_SIZE && (
        <nav
          aria-label={t('Pagination')}
          className='border-t-line text-t-dim flex flex-wrap items-center justify-end gap-3 border-t px-3.5 py-2.5 text-[13px] select-none'
        >
          <span className='mr-auto'>
            {t('{{count}} in total, {{size}} per page', {
              count: total,
              size: INVITEES_PAGE_SIZE,
            })}
          </span>
          <span className='font-mono'>
            {page} / {pages}
          </span>
          <Button
            size='sm'
            variant='outline'
            className={TERM_BUTTON}
            disabled={page <= 1}
            onClick={() => setPage((p) => Math.max(1, p - 1))}
          >
            {t('Previous page')}
          </Button>
          <Button
            size='sm'
            variant='outline'
            className={TERM_BUTTON}
            disabled={page >= pages}
            onClick={() => setPage((p) => Math.min(pages, p + 1))}
          >
            {t('Next page')}
          </Button>
        </nav>
      )}
    </Pane>
  )
}
