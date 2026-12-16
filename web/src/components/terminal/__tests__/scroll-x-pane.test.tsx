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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { ScrollXPane } from '../scroll-x-pane'

/** jsdom has no layout: give every element of a role fixed widths. */
function fakeWidths(scrollWidth: number, clientWidth: number) {
  const sw = vi
    .spyOn(HTMLElement.prototype, 'scrollWidth', 'get')
    .mockImplementation(function (this: HTMLElement) {
      return this.dataset.slot === 'scroll-x-body' ? scrollWidth : clientWidth
    })
  const cw = vi
    .spyOn(HTMLElement.prototype, 'clientWidth', 'get')
    .mockReturnValue(clientWidth)
  return () => {
    sw.mockRestore()
    cw.mockRestore()
  }
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('ScrollXPane', () => {
  it('puts the horizontal bar in the sticky footer when the content is wider', () => {
    fakeWidths(1200, 800)
    render(
      <ScrollXPane footer={<nav aria-label='Pagination'>pages</nav>}>
        <table />
      </ScrollXPane>
    )

    const bar = screen.getByTestId('scroll-x-bar')
    const sticky = bar.parentElement as HTMLElement
    expect(sticky).toHaveClass('sticky')
    // The bar sits above the footer, inside the same sticky block.
    expect(sticky.lastElementChild).toBe(
      screen.getByRole('navigation', { name: 'Pagination' })
    )
    expect((bar.firstElementChild as HTMLElement).style.width).toBe('1200px')
  })

  it('keeps the body and the bar scrolled to the same place', () => {
    fakeWidths(1200, 800)
    render(
      <ScrollXPane footer={null}>
        <table />
      </ScrollXPane>
    )
    const bar = screen.getByTestId('scroll-x-bar')
    const body = screen.getByTestId('scroll-x-body')

    bar.scrollLeft = 150
    fireEvent.scroll(bar)
    expect(body.scrollLeft).toBe(150)

    body.scrollLeft = 320
    fireEvent.scroll(body)
    expect(bar.scrollLeft).toBe(320)
  })

  it('shows no bar when the content fits', () => {
    fakeWidths(800, 800)
    render(
      <ScrollXPane footer={<nav aria-label='Pagination'>pages</nav>}>
        <table />
      </ScrollXPane>
    )
    expect(screen.queryByTestId('scroll-x-bar')).toBeNull()
    expect(screen.getByRole('navigation', { name: 'Pagination' })).toBeVisible()
  })

  it('renders no sticky block when there is neither a bar nor a footer', () => {
    fakeWidths(800, 800)
    const { container } = render(
      <ScrollXPane footer={null}>
        <table />
      </ScrollXPane>
    )
    expect(container.querySelector('.sticky')).toBeNull()
  })
})
