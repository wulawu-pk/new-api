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
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { Toggle } from '../toggle'
import { ToggleGroup, ToggleGroupItem } from '../toggle-group'

// The console theme maps `--muted` to the card colour, so a pressed toggle
// that only swaps to `bg-muted` looks exactly like an unpressed one. The
// pressed state must use the accent: border, text and a tinted fill.
const PRESSED = [
  'aria-pressed:border-(--t-accent)',
  'aria-pressed:text-t-accent',
  'aria-pressed:bg-t-accent/10',
]

describe('toggle pressed state', () => {
  it('marks the selected toggle-group item with the accent', () => {
    render(
      <ToggleGroup value={['b']} variant='outline' aria-label='pick'>
        <ToggleGroupItem value='a'>A</ToggleGroupItem>
        <ToggleGroupItem value='b'>B</ToggleGroupItem>
      </ToggleGroup>
    )
    const b = screen.getByRole('button', { name: 'B' })
    expect(b).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('button', { name: 'A' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    for (const cls of PRESSED) expect(b.className).toContain(cls)
    expect(b.className).not.toContain('aria-pressed:bg-muted')
  })

  it('uses the same accent on a standalone toggle', () => {
    render(
      <Toggle pressed variant='outline'>
        X
      </Toggle>
    )
    const x = screen.getByRole('button', { name: 'X' })
    for (const cls of PRESSED) expect(x.className).toContain(cls)
  })
})
