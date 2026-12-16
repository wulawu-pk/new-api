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
import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'

import { cn } from '@/lib/utils'

type ScrollXPaneProps = {
  children: ReactNode
  /** Sticky footer under the bar (pagination). */
  footer: ReactNode
  /** Classes of the scrolling body (padding). */
  className?: string
  /** Where the sticky block stops; default sits above the 36px status bar. */
  stickyClassName?: string
}

/**
 * A wide table whose horizontal scrollbar stays on screen.
 *
 * The native bar of an `overflow-x-auto` box sits under its last row, so on a
 * long page it is out of view while the user reads the top rows. Here the
 * body hides its own bar and a twin bar rides in the sticky footer block,
 * scrolled in step with the body both ways. Wheel, trackpad and touch still
 * scroll the body directly.
 */
export function ScrollXPane(props: ScrollXPaneProps) {
  const { children, footer, className, stickyClassName } = props
  const bodyRef = useRef<HTMLDivElement>(null)
  const barRef = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)

  const measure = useCallback(() => {
    const body = bodyRef.current
    if (!body) return
    const overflow = body.scrollWidth > body.clientWidth + 1
    setWidth(overflow ? body.scrollWidth : 0)
  }, [])

  useEffect(() => {
    const body = bodyRef.current
    if (!body) return
    measure()
    const ro = new ResizeObserver(measure)
    ro.observe(body)
    if (body.firstElementChild) ro.observe(body.firstElementChild)
    return () => ro.disconnect()
  }, [measure, children])

  // A new bar starts at 0; line it up with wherever the body already is.
  useEffect(() => {
    if (barRef.current && bodyRef.current) {
      barRef.current.scrollLeft = bodyRef.current.scrollLeft
    }
  }, [width])

  const follow = (from: HTMLDivElement | null, to: HTMLDivElement | null) => {
    if (from && to && to.scrollLeft !== from.scrollLeft) {
      to.scrollLeft = from.scrollLeft
    }
  }

  const bar = width > 0
  return (
    <>
      <div
        ref={bodyRef}
        data-slot='scroll-x-body'
        data-testid='scroll-x-body'
        onScroll={() => follow(bodyRef.current, barRef.current)}
        className={cn(
          'overflow-x-auto',
          bar && '[scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
          className
        )}
      >
        {children}
      </div>
      {(bar || footer) && (
        <div className={cn('sticky bottom-9 z-[5]', stickyClassName)}>
          {bar && (
            <div
              ref={barRef}
              data-testid='scroll-x-bar'
              aria-hidden='true'
              onScroll={() => follow(barRef.current, bodyRef.current)}
              // No side padding: the bar's scroll range must equal the body's.
              className='border-t-line bg-t-bg2 overflow-x-auto overflow-y-hidden border-t pt-1'
            >
              <div style={{ width: `${width}px`, height: 1 }} />
            </div>
          )}
          {footer}
        </div>
      )}
    </>
  )
}
