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
import { useEffect, useRef } from 'react'

declare global {
  interface Window {
    turnstile?: {
      render: (
        element: HTMLElement,
        options: Record<string, unknown>
      ) => string | undefined
      remove?: (widgetId: string) => void
    }
  }
}

interface TurnstileProps {
  siteKey: string
  onVerify: (token: string) => void
  onExpire?: () => void
  /**
   * The widget gave up (challenge error, timeout, unsupported browser) or
   * its script failed to load. Falls back to `onExpire` when not given.
   */
  onError?: () => void
  className?: string
}

export const TURNSTILE_SCRIPT_ID = 'cf-turnstile'
const SCRIPT_SRC =
  'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'

export function Turnstile({
  siteKey,
  onVerify,
  onExpire,
  onError,
  className,
}: TurnstileProps) {
  const ref = useRef<HTMLDivElement | null>(null)
  // Callers pass inline handlers; keep them out of the effect so a parent
  // re-render never tears down a challenge that is still running.
  const handlers = useRef({ onVerify, onExpire, onError })
  handlers.current = { onVerify, onExpire, onError }

  useEffect(() => {
    let widgetId: string | undefined
    let disposed = false
    const fail = () => {
      if (disposed) return
      const h = handlers.current
      ;(h.onError ?? h.onExpire)?.()
    }
    const render = () => {
      if (disposed || widgetId || !ref.current || !window.turnstile) return
      try {
        widgetId =
          window.turnstile.render(ref.current, {
            sitekey: siteKey,
            callback: (token: string) => {
              if (!disposed) handlers.current.onVerify(token)
            },
            'error-callback': fail,
            'timeout-callback': fail,
            'unsupported-callback': fail,
            'expired-callback': () => {
              if (!disposed) handlers.current.onExpire?.()
            },
          }) ?? undefined
      } catch {
        fail()
      }
    }
    const cleanup = (script?: HTMLScriptElement) => {
      disposed = true
      script?.removeEventListener('load', render)
      script?.removeEventListener('error', fail)
      if (widgetId) {
        try {
          window.turnstile?.remove?.(widgetId)
        } catch {
          /* the widget is already gone */
        }
      }
    }

    if (window.turnstile) {
      render()
      return () => cleanup()
    }

    let script = document.querySelector<HTMLScriptElement>(
      `#${TURNSTILE_SCRIPT_ID}`
    )
    // A tag whose load failed never fires again; start over with a new one.
    if (script?.dataset.failed === '1') {
      script.remove()
      script = null
    }
    if (!script) {
      const created = document.createElement('script')
      created.id = TURNSTILE_SCRIPT_ID
      created.src = SCRIPT_SRC
      created.async = true
      created.defer = true
      created.addEventListener('error', () => {
        created.dataset.failed = '1'
      })
      document.head.appendChild(created)
      script = created
    }
    // Every widget mounted while the script is loading waits on the same tag.
    script.addEventListener('load', render)
    script.addEventListener('error', fail)
    const pending = script
    return () => cleanup(pending)
  }, [siteKey])

  return <div ref={ref} className={className} />
}
