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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

// A status failure must leave the registration form available.
export function SignupOfferNotice(props: { aff: string }) {
  const { t } = useTranslation()
  const [dismissed, setDismissed] = useState(false)
  const offer = useQuery({
    queryKey: ['signup-offer', props.aff],
    queryFn: async ({ signal }) => {
      const response = await api.get<{
        success: boolean
        data: { status: string }
      }>('/api/signup-offer/status', {
        params: { aff: props.aff },
        signal,
        disableDuplicate: true,
        skipAuthRefresh: true,
        skipErrorHandler: true,
      })
      requireServerSuccess(response.data)
      return response.data.data.status
    },
    staleTime: 0,
    retry: false,
    meta: { errorToast: false },
  })
  return (
    <Dialog
      open={offer.data === 'full' && !dismissed}
      onOpenChange={(open) => {
        if (!open) setDismissed(true)
      }}
      title={t('Sign-up bonus fully claimed')}
      description={t(
        'All $3 sign-up bonuses have been claimed. You can still register.'
      )}
      footer={
        <Button type='button' onClick={() => setDismissed(true)}>
          {t('Continue registration')}
        </Button>
      }
    >
      {null}
    </Dialog>
  )
}
