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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TURNSTILE_STALL_MS, TurnstileRow } from '../components/auth-parts'

type WidgetOptions = {
  callback: (token: string) => void
  'error-callback': () => void
  'expired-callback': () => void
}

const widgets: WidgetOptions[] = []
const removed: string[] = []

beforeEach(() => {
  vi.useFakeTimers()
  widgets.length = 0
  removed.length = 0
  window.turnstile = {
    render: (_el, options) => {
      widgets.push(options as unknown as WidgetOptions)
      return `w${widgets.length}`
    },
    remove: (id) => {
      removed.push(id)
    },
  }
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  delete window.turnstile
  document.querySelector('#cf-turnstile')?.remove()
})

function renderRow() {
  const onVerify = vi.fn()
  const onExpire = vi.fn()
  render(
    <TurnstileRow
      enabled
      siteKey='site-key'
      widgetKey={0}
      onVerify={onVerify}
      onExpire={onExpire}
    />
  )
  return { onVerify, onExpire }
}

const STUCK = /Human check stuck\?/

describe('turnstile row: a check that never finishes', () => {
  it('says nothing while the check is still within the grace period', () => {
    renderRow()
    act(() => vi.advanceTimersByTime(TURNSTILE_STALL_MS - 1))
    expect(screen.queryByText(STUCK)).not.toBeInTheDocument()
  })

  it('offers a retry once the check hangs past the grace period', () => {
    const { onExpire } = renderRow()
    act(() => vi.advanceTimersByTime(TURNSTILE_STALL_MS))
    expect(screen.getByText(STUCK)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Retry check' }))

    // The old widget is torn down and a fresh one rendered.
    expect(removed).toEqual(['w1'])
    expect(widgets).toHaveLength(2)
    expect(onExpire).toHaveBeenCalled()
    expect(screen.queryByText(STUCK)).not.toBeInTheDocument()
    // And the new attempt gets its own grace period.
    act(() => vi.advanceTimersByTime(TURNSTILE_STALL_MS))
    expect(screen.getByText(STUCK)).toBeInTheDocument()
  })

  it('stays quiet when the check finishes in time', () => {
    const { onVerify } = renderRow()
    act(() => widgets[0].callback('token-1'))
    act(() => vi.advanceTimersByTime(TURNSTILE_STALL_MS * 3))
    expect(onVerify).toHaveBeenCalledWith('token-1')
    expect(screen.queryByText(STUCK)).not.toBeInTheDocument()
  })

  it('offers a retry at once when the widget reports an error', () => {
    const { onExpire } = renderRow()
    act(() => widgets[0]['error-callback']())
    expect(screen.getByText(STUCK)).toBeInTheDocument()
    expect(onExpire).toHaveBeenCalled()
  })

  it('reports a script that fails to load and loads it again on retry', () => {
    delete window.turnstile
    renderRow()
    const script = document.querySelector<HTMLScriptElement>('#cf-turnstile')
    expect(script).not.toBeNull()

    act(() => {
      script?.dispatchEvent(new Event('error'))
    })
    expect(screen.getByText(STUCK)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Retry check' }))
    const again = document.querySelector('#cf-turnstile')
    expect(again).not.toBeNull()
    expect(again).not.toBe(script)
  })
})
