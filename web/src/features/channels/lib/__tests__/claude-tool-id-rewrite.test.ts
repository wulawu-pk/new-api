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
import { expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
} from '../channel-form'

function formFor(type: number, extra: Record<string, unknown> = {}) {
  return channelFormSchema.parse({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'claude',
    type,
    key: 'sk-test',
    models: 'claude-opus-5-5',
    ...extra,
  })
}

function toChannel(
  payload: ReturnType<typeof transformFormDataToCreatePayload>['channel']
) {
  return channelSchema.parse({
    ...payload,
    other: '',
    remark: '',
    id: 19,
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
  })
}

test('Claude channel saves and reloads the tool id rewrite switch', () => {
  const form = formFor(14, {
    claude_tool_id_rewrite: true,
    settings: '{"custom_option":true}',
  })
  const payload = transformFormDataToCreatePayload(form).channel
  expect(JSON.parse(payload.settings ?? '{}')).toMatchObject({
    claude_tool_id_rewrite: true,
    custom_option: true,
  })
  expect(
    transformChannelToFormDefaults(toChannel(payload)).claude_tool_id_rewrite
  ).toBe(true)
})

test('the switch defaults to off and saves false on Claude channels', () => {
  const payload = transformFormDataToCreatePayload(formFor(14)).channel
  expect(JSON.parse(payload.settings ?? '{}').claude_tool_id_rewrite).toBe(
    false
  )
  expect(
    transformChannelToFormDefaults(toChannel(payload)).claude_tool_id_rewrite
  ).toBe(false)
})

test('non-Claude channels drop a stale tool id rewrite setting', () => {
  const form = formFor(1, {
    claude_tool_id_rewrite: true,
    settings: '{"claude_tool_id_rewrite":true}',
  })
  const payload = transformFormDataToCreatePayload(form).channel
  expect(JSON.parse(payload.settings ?? '{}')).not.toHaveProperty(
    'claude_tool_id_rewrite'
  )
})
