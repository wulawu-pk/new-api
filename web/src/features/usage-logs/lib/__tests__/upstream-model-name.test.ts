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
import { describe, expect, test } from 'vitest'

import type { UsageLog } from '../../data/schema'
import { formatModelName } from '../format'
import { getUpstreamModelName } from '../response-model'

const mappedTop = { is_model_mapped: true, upstream_model_name: 'up-line-3' }
const mappedAdmin = {
  admin_info: { is_model_mapped: true, upstream_model_name: 'up-line-3' },
}

function log(other: object): UsageLog {
  return {
    model_name: 'gpt-image-2-alt',
    other: JSON.stringify(other),
  } as UsageLog
}

describe('upstream model name visibility', () => {
  test('admins read it from admin_info and from legacy top-level rows', () => {
    expect(getUpstreamModelName(mappedAdmin, true)).toBe('up-line-3')
    expect(getUpstreamModelName(mappedTop, true)).toBe('up-line-3')
  })

  test('ordinary viewers never get it, even from legacy top-level rows', () => {
    expect(getUpstreamModelName(mappedAdmin, false)).toBeUndefined()
    expect(getUpstreamModelName(mappedTop, false)).toBeUndefined()
  })

  test('unmapped rows have no upstream name', () => {
    expect(
      getUpstreamModelName({ upstream_model_name: 'x' }, true)
    ).toBeUndefined()
    expect(getUpstreamModelName(null, true)).toBeUndefined()
  })

  test('formatModelName hides the mapping from ordinary viewers', () => {
    expect(formatModelName(log(mappedTop), false)).toMatchObject({
      name: 'gpt-image-2-alt',
      isMapped: false,
      actualModel: undefined,
    })
    expect(formatModelName(log(mappedAdmin), true)).toMatchObject({
      isMapped: true,
      actualModel: 'up-line-3',
    })
  })
})
