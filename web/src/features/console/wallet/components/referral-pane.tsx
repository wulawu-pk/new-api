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
import { useQueryClient } from '@tanstack/react-query'
import { Loader2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Pane } from '@/components/terminal/pane'
import {
  TERM_BUTTON_GHOST,
  TERM_BUTTON_PRIMARY,
} from '@/components/terminal/styles'
import { Button } from '@/components/ui/button'
import { transferAffiliateQuota } from '@/features/wallet/api'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import { SELF_USER_QUERY_KEY } from '../../hooks/use-self-user'
import {
  MIN_AFF_TRANSFER_QUOTA,
  type ReferralUser,
  referralLink,
} from '../lib/referral'

/** Referral link, invites and commission; moves the commission to balance. */
export function ReferralPane(props: { user: ReferralUser }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { copyToClipboard } = useCopyToClipboard({ notify: false })
  const [transferring, setTransferring] = useState(false)
  const { user } = props
  const affQuota = user.aff_quota ?? 0
  const link = user.aff_code ? referralLink(user.aff_code) : ''
  const canTransfer = affQuota >= MIN_AFF_TRANSFER_QUOTA

  const copy = async () => {
    if (await copyToClipboard(link)) toast.success(t('Copied'))
    else toast.error(t('Copy failed; select and copy it manually'))
  }

  const transfer = async () => {
    if (!canTransfer || transferring) return
    setTransferring(true)
    try {
      const response = await transferAffiliateQuota({ quota: affQuota })
      if (!response.success) {
        handleServerError(response, t('Transfer failed'))
        return
      }
      toast.success(
        t('Moved {{amount}} to your balance', {
          amount: formatQuota(affQuota),
        })
      )
      await queryClient.invalidateQueries({ queryKey: SELF_USER_QUERY_KEY })
    } catch (error) {
      handleServerError(error, t('Transfer failed'))
    } finally {
      setTransferring(false)
    }
  }

  const stats = [
    { label: t('Invited users'), value: String(user.aff_count ?? 0) },
    { label: t('Referral credit'), value: formatQuota(affQuota) },
    {
      label: t('Total commission'),
      value: formatQuota(user.aff_history_quota ?? 0),
    },
  ]

  return (
    <Pane title={<b>{t('Referral')}</b>}>
      <div className='flex flex-col gap-4 px-5 pt-6 pb-5'>
        {link && (
          <div className='flex flex-col gap-[7px]'>
            <span className='text-t-fg2 text-[13px]'>{t('Referral link')}</span>
            <div className='bg-t-bg2 border-t-faint flex min-w-0 items-center gap-3 rounded-(--t-radius) border py-1.5 ps-3 pe-1.5 text-sm'>
              <span className='min-w-0 flex-1 font-mono break-all select-all'>
                {link}
              </span>
              <Button
                type='button'
                size='sm'
                variant='ghost'
                className={TERM_BUTTON_GHOST}
                onClick={() => void copy()}
                aria-label={t('Copy referral link')}
              >
                {t('Copy')}
              </Button>
            </div>
          </div>
        )}
        <dl className='m-0 grid grid-cols-3 gap-3 max-sm:grid-cols-1'>
          {stats.map((stat) => (
            <div key={stat.label} className='flex min-w-0 flex-col gap-1'>
              <dt className='text-t-dim text-[13px]'>{stat.label}</dt>
              <dd className='text-t-fg m-0 font-mono text-base'>
                {stat.value}
              </dd>
            </div>
          ))}
        </dl>
        <p className='text-t-dim m-0 text-[13.5px] leading-[1.7]'>
          {t(
            'Commission for the previous month is added here on the 1st. Transfer it to your balance once it reaches $1.'
          )}
        </p>
        <div className='flex flex-wrap items-center gap-2.5'>
          <Button
            type='button'
            className={TERM_BUTTON_PRIMARY}
            disabled={!canTransfer || transferring}
            aria-busy={transferring || undefined}
            onClick={() => void transfer()}
          >
            {transferring && <Loader2 className='animate-spin' />}
            {t('Transfer to balance')}
          </Button>
          {!canTransfer && (
            <span className='text-t-dim text-[13px]'>
              {t('You can transfer once it reaches $1.')}
            </span>
          )}
        </div>
      </div>
    </Pane>
  )
}
