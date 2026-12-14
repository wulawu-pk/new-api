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
import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { TermSegmented } from '@/components/terminal/term-segmented'
import { Turnstile } from '@/components/turnstile'
import { Label } from '@/components/ui/label'
import { LegalConsent } from '@/features/auth/components/legal-consent'
import type { SystemStatus } from '@/features/auth/types'

import { groupName } from '../../lib/groups'
import type { PendingPlan } from '../lib/pending-plan'

/** Search params carried between the sign-in and sign-up tabs. */
export type AuthSearch = {
  aff?: string
  redirect?: string
  plan?: string
  model?: string
  client?: string
}

/**
 * 登录 | 注册 — a segmented pill; the choices are links so the address
 * matches the mode, and the pill slides across the route change.
 */
export function AuthTabs(props: { mode: 'in' | 'up'; search: AuthSearch }) {
  const { t } = useTranslation()
  return (
    <TermSegmented
      label={t('Sign in or sign up')}
      memoryKey='auth'
      value={props.mode}
      className='self-start'
      items={[
        {
          value: 'in',
          label: t('Sign in'),
          to: '/sign-in',
          search: props.search,
        },
        {
          value: 'up',
          label: t('Sign up'),
          to: '/sign-up',
          search: props.search,
        },
      ]}
    />
  )
}

/** "Configuration chosen on the home page" box. */
export function PlanBox(props: { plan: PendingPlan; mode: 'in' | 'up' }) {
  const { t } = useTranslation()
  return (
    <pre className='text-t-fg2 m-0 overflow-hidden font-mono text-[12.5px] leading-[1.75] whitespace-pre-wrap'>
      <span className='text-t-dim'>{t('Configuration you picked')}</span>
      {'\n  '}
      {props.plan.client ?? '—'} <span className='text-t-dim'>×</span>{' '}
      <span className='text-t-accent'>
        {props.plan.model ?? props.plan.group}
      </span>
      {'\n  '}
      <span className='text-t-dim'>
        {props.mode === 'up'
          ? t(
              'After sign-up a key in the 「{{group}}」 group is created for you',
              {
                group: groupName(props.plan.group, t),
              }
            )
          : t(
              'After sign-in a key in the 「{{group}}」 group is created for you',
              {
                group: groupName(props.plan.group, t),
              }
            )}
      </span>
    </pre>
  )
}

/** Label + control + field error, laid out like the spec's `.field`. */
export function TermField(props: {
  id: string
  label: ReactNode
  error?: string
  hint?: ReactNode
  children: ReactNode
}) {
  return (
    <div className='flex min-w-0 flex-col gap-[7px]'>
      <Label htmlFor={props.id} className='text-t-fg2 text-[13px] font-normal'>
        {props.label}
      </Label>
      {props.children}
      {props.hint != null && !props.error && (
        <small className='text-t-dim text-[12.5px] leading-[1.6]'>
          {props.hint}
        </small>
      )}
      {props.error && (
        <span
          id={`${props.id}-error`}
          role='alert'
          className='text-t-bad text-[12.5px]'
        >
          {props.error}
        </span>
      )}
    </div>
  )
}

/** How long a human check may sit unsolved before the row offers help. */
export const TURNSTILE_STALL_MS = 15_000

/**
 * Cloudflare Turnstile, framed like the spec's verification row. The
 * widget can hang on 「正在验证…」 when the visitor's network cannot reach
 * Cloudflare; after {@link TURNSTILE_STALL_MS} without a token, or as soon
 * as the widget reports an error, the row says so and offers a fresh one.
 */
export function TurnstileRow(props: {
  enabled: boolean
  siteKey: string
  widgetKey: number
  onVerify: (token: string) => void
  onExpire: () => void
}) {
  if (!props.enabled) return null
  // A parent-driven widgetKey change starts over, stall state included.
  return <TurnstileGuard key={props.widgetKey} {...props} />
}

function TurnstileGuard(props: {
  siteKey: string
  onVerify: (token: string) => void
  onExpire: () => void
}) {
  const { t } = useTranslation()
  const [attempt, setAttempt] = useState(0)
  const [solved, setSolved] = useState(false)
  const [stalled, setStalled] = useState(false)

  useEffect(() => {
    if (solved || stalled) return
    const timer = window.setTimeout(() => setStalled(true), TURNSTILE_STALL_MS)
    return () => window.clearTimeout(timer)
  }, [attempt, solved, stalled])

  const { onVerify, onExpire } = props
  const handleVerify = useCallback(
    (token: string) => {
      setSolved(true)
      setStalled(false)
      onVerify(token)
    },
    [onVerify]
  )
  const handleExpire = useCallback(() => {
    // The widget refreshes an expired token by itself; watch it again.
    setSolved(false)
    onExpire()
  }, [onExpire])
  const handleError = useCallback(() => {
    setSolved(false)
    setStalled(true)
    onExpire()
  }, [onExpire])

  const retry = () => {
    onExpire()
    setSolved(false)
    setStalled(false)
    setAttempt((n) => n + 1)
  }

  return (
    <div className='flex flex-col gap-2'>
      <div className='border-t-faint bg-t-bg overflow-hidden border p-1.5'>
        <Turnstile
          key={attempt}
          siteKey={props.siteKey}
          onVerify={handleVerify}
          onExpire={handleExpire}
          onError={handleError}
        />
      </div>
      {stalled && (
        <div
          role='status'
          className='text-t-warn flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[12.5px] leading-[1.6]'
        >
          <span className='min-w-0 flex-1'>
            {t(
              'Human check stuck? Retry it; if it still hangs, switch network (e.g. a phone hotspot) or browser.'
            )}
          </span>
          <button
            type='button'
            onClick={retry}
            className='border-t-faint text-t-fg hover:border-(--t-accent) hover:text-t-accent shrink-0 rounded-full border px-3 py-1 text-[12.5px] transition-colors'
          >
            {t('Retry check')}
          </button>
        </div>
      )}
    </div>
  )
}

/** Legal consent restyled as the spec's plain checkbox line. */
export function TermLegalConsent(props: {
  status: SystemStatus | null
  checked: boolean
  onCheckedChange: (value: boolean) => void
}) {
  return (
    <LegalConsent
      status={props.status}
      checked={props.checked}
      onCheckedChange={props.onCheckedChange}
      className='[&_a]:text-t-fg [&_a]:border-t-faint [&_label]:text-t-fg2 border-0 bg-transparent p-0 [&_a]:border-b [&_label]:text-[13px]'
    />
  )
}
