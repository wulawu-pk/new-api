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
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import dayjs from 'dayjs'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import * as logsApi from '@/features/usage-logs/api'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import * as libApi from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ConsoleLogs } from '..'
import { renderConsole } from '../../__tests__/render-console'
import {
  buildLogQuery,
  containsFilter,
  pageCount,
  rangeStart,
} from '../lib/filters'
import { compactTokens, toConsoleLogRow } from '../lib/log-row'

vi.mock('@/features/usage-logs/api', () => ({
  getUserLogs: vi.fn(),
  getUserLogStats: vi.fn(),
  getAllLogs: vi.fn(),
  getLogStats: vi.fn(),
}))

function log(partial: Partial<UsageLog>): UsageLog {
  return {
    id: 1,
    user_id: 2,
    created_at: dayjs('2026-11-21T14:32:08').unix(),
    type: 2,
    content: '',
    username: 'demo',
    token_name: 'codex-laptop',
    model_name: 'gpt-6-astra',
    quota: 12600,
    prompt_tokens: 8210,
    completion_tokens: 1402,
    use_time: 7,
    is_stream: true,
    channel: 0,
    channel_name: '',
    token_id: 1,
    group: 'gpt-pro',
    ip: '',
    other: JSON.stringify({ cache_tokens: 7471, frt: 1200, group_ratio: 0.5 }),
    request_id: 'r1',
    upstream_request_id: '',
    ...partial,
  }
}

beforeEach(() => {
  vi.spyOn(libApi, 'getUserGroups').mockResolvedValue({
    success: true,
    data: {},
  })
  vi.mocked(logsApi.getUserLogStats).mockResolvedValue({
    success: true,
    data: { quota: 25000, rpm: 0, tpm: 0 },
  })
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

describe('log rows', () => {
  it('computes the cache hit of an OpenAI-shaped request against the prompt', () => {
    const row = toConsoleLogRow(log({}))
    expect(row.cacheHit).toBeCloseTo(7471 / 8210)
    expect(row.firstToken).toBe(1.2)
    expect(row.groupRatio).toBe(0.5)
  })

  it('reports no cache hit when the upstream reported no cache activity', () => {
    expect(toConsoleLogRow(log({ other: '{}' })).cacheHit).toBeNull()
  })

  it('marks failed requests', () => {
    expect(
      toConsoleLogRow(log({ type: 5, content: 'upstream 502' })).isError
    ).toBe(true)
  })

  it('compacts token counts', () => {
    expect(compactTokens(0)).toBe('0')
    expect(compactTokens(820)).toBe('820')
    expect(compactTokens(8210)).toBe('8.2K')
    expect(compactTokens(1_500_000)).toBe('1.5M')
  })
})

describe('log filters', () => {
  const now = dayjs('2026-11-21T14:00:00')

  it('starts today, the last 7 days and this month at local midnight', () => {
    expect(rangeStart('today', now)).toBe(dayjs('2026-11-21T00:00:00').unix())
    expect(rangeStart('7d', now)).toBe(dayjs('2026-11-15T00:00:00').unix())
    expect(rangeStart('month', now)).toBe(dayjs('2026-11-01T00:00:00').unix())
  })

  it('asks for error logs when filtering failed requests and omits empty filters', () => {
    const query = buildLogQuery(
      {
        range: 'today',
        kind: 'failed',
        group: '',
        model: '  ',
        page: 1,
        scope: 'self',
        username: '',
      },
      now
    )
    expect(query.type).toBe(5)
    expect(query.group).toBeUndefined()
    expect(query.model_name).toBeUndefined()
  })

  it('asks for top-up logs without the group or model filters', () => {
    const query = buildLogQuery(
      {
        range: 'today',
        kind: 'topup',
        group: 'gpt-pro',
        model: 'astra',
        page: 1,
        scope: 'all',
        username: '',
      },
      now
    )
    expect(query.type).toBe(1)
    expect(query.group).toBeUndefined()
    expect(query.model_name).toBeUndefined()
  })

  it('turns search text into a contains-match pattern and waits for two characters', () => {
    expect(containsFilter(' sonnet ')).toBe('%sonnet%')
    expect(containsFilter('a')).toBeUndefined()
    expect(containsFilter('')).toBeUndefined()
    expect(containsFilter('claude-%-5')).toBe('claude-%-5')
  })

  it('always has at least one page', () => {
    expect(pageCount(0)).toBe(1)
    expect(pageCount(101, 50)).toBe(3)
  })
})

describe('console logs page', () => {
  it('shows skeleton rows while loading', async () => {
    vi.mocked(logsApi.getUserLogs).mockReturnValue(new Promise(() => {}))
    renderConsole(<ConsoleLogs />)

    await waitFor(() =>
      expect(screen.getAllByTestId('skeleton-row')).toHaveLength(4)
    )
  })

  it('says there are no requests yet when the period is empty', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 50 },
    })
    renderConsole(<ConsoleLogs />)

    expect(
      await screen.findByText('No requests in this period yet.')
    ).toBeInTheDocument()
  })

  it('names the failed endpoint when the list cannot load', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: false,
      message: 'timeout',
    })
    renderConsole(<ConsoleLogs />)

    expect(await screen.findByText('/api/log/self')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  it('expands a row with Enter to show the billing breakdown', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [log({})], total: 1, page: 1, page_size: 50 },
    })
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)

    const row = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    expect(row).toHaveAttribute('aria-expanded', 'false')
    row.focus()
    await user.keyboard('{Enter}')

    expect(row).toHaveAttribute('aria-expanded', 'true')
    const detail = row.nextElementSibling as HTMLElement
    expect(within(detail).getByText('By token')).toBeInTheDocument()
    expect(within(detail).getByText('7,471')).toBeInTheDocument()
  })

  it('shows whether each request was streamed in its own column', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: {
        items: [
          log({ id: 1, model_name: 'gpt-6-astra', is_stream: true }),
          log({ id: 2, model_name: 'deepseek-v4', is_stream: false }),
        ],
        total: 2,
        page: 1,
        page_size: 50,
      },
    })
    renderConsole(<ConsoleLogs />)

    const streamed = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    expect(
      screen.getByRole('columnheader', { name: 'Mode' })
    ).toBeInTheDocument()
    const plain = screen.getByText('deepseek-v4').closest('tr') as HTMLElement
    expect(within(streamed).getByText('Streamed')).toBeInTheDocument()
    expect(within(plain).getByText('Not streamed')).toBeInTheDocument()
  })
})

describe('billing basis in the detail', () => {
  const IMAGE_OTHER = {
    billing_mode: 'tiered_expr',
    billing_unit: 'request',
    matched_tier: '1K',
    image_count: 1,
    fixed_price: 0.06,
    group_ratio: 1.2,
    user_group_ratio: -1,
    request_path: '/v1/images/generations',
    content_parts: [
      { key: 'Size {{size}}', params: { size: '1024x1024' } },
      { key: 'Image count {{count}}', params: { count: 1 } },
    ],
  }

  async function openDetail(other: object, partial: Partial<UsageLog> = {}) {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: {
        items: [
          log({
            model_name: 'gpt-image-2.6-sunburst',
            group: 'image-all',
            prompt_tokens: 1,
            completion_tokens: 0,
            quota: 36000,
            is_stream: false,
            other: JSON.stringify(other),
            ...partial,
          }),
        ],
        total: 1,
        page: 1,
        page_size: 50,
      },
    })
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    const row = (
      await screen.findByText(partial.model_name ?? 'gpt-image-2.6-sunburst')
    ).closest('tr') as HTMLElement
    await user.click(row)
    return row.nextElementSibling as HTMLElement
  }

  it('a credit-billed Claude request shows its cache write next to the cache read', async () => {
    const detail = await openDetail(
      {
        billing_mode: 'tiered_expr',
        matched_tier: 'credit',
        credits: 3.6870850965174133,
        tier_prices: { unit: 'credit', per_unit: { credits: 0.25 } },
        usage_semantic: 'anthropic',
        cache_tokens: 0,
        cache_creation_tokens: 286357,
        cache_creation_tokens_5m: 286357,
        group_ratio: 1.5,
        user_group_ratio: -1,
        request_path: '/v1/messages',
      },
      {
        model_name: 'claude-opus-5-5',
        group: 'claude-kiro',
        prompt_tokens: 4,
        completion_tokens: 678,
        quota: 460886,
      }
    )
    expect(within(detail).getByText('By credit')).toBeInTheDocument()
    expect(within(detail).getByText('Cache write')).toBeInTheDocument()
    expect(within(detail).getByText('286,357')).toBeInTheDocument()
  })

  it('names the endpoint the request was sent to', async () => {
    const detail = await openDetail(
      {
        billing_mode: 'tiered_expr',
        matched_tier: 'credit',
        credits: 0.0112255,
        tier_prices: { unit: 'credit', per_unit: { credits: 0.25 } },
        usage_semantic: 'anthropic',
        group_ratio: 1.5,
        user_group_ratio: -1,
        request_path: '/v1/messages',
      },
      { model_name: 'claude-haiku-4-5', group: 'claude-kiro' }
    )
    expect(within(detail).getByText('Endpoint')).toBeInTheDocument()
    expect(within(detail).getByText('/v1/messages')).toBeInTheDocument()
  })

  it('shows the thinking effort the request asked for', async () => {
    const detail = await openDetail(
      {
        billing_mode: 'ratio',
        group_ratio: 0.25,
        user_group_ratio: -1,
        reasoning_effort: 'xhigh',
      },
      { model_name: 'gpt-6.2-astra', group: 'gpt-astra' }
    )
    expect(within(detail).getByText('Thinking effort')).toBeInTheDocument()
    expect(within(detail).getByText('xhigh')).toBeInTheDocument()
  })

  it('leaves the thinking effort out when the request set none', async () => {
    const detail = await openDetail(
      { billing_mode: 'ratio', group_ratio: 0.65, user_group_ratio: -1 },
      { model_name: 'deepseek-v4-pro', group: 'deepseek' }
    )
    expect(
      within(detail).queryByText('Thinking effort')
    ).not.toBeInTheDocument()
  })

  it('leaves the User-Agent out of a customer’s own view', async () => {
    const detail = await openDetail(
      {
        billing_mode: 'ratio',
        group_ratio: 0.5,
        user_group_ratio: -1,
        admin_info: { user_agent: 'codex_cli_rs/0.160.0 (Mac OS 15.6)' },
      },
      { model_name: 'gpt-6-astra', group: 'gpt-pro' }
    )
    expect(within(detail).queryByText('UserAgent')).not.toBeInTheDocument()
  })

  it('leaves the client IP, country and missing-UA marker out of a customer’s own view', async () => {
    const detail = await openDetail(
      {
        billing_mode: 'ratio',
        group_ratio: 0.5,
        user_group_ratio: -1,
        admin_info: {
          client_ip: '203.0.113.9',
          client_country: 'CN',
          no_user_agent: true,
        },
      },
      { model_name: 'gpt-6-astra', group: 'gpt-pro' }
    )
    expect(within(detail).queryByText('Client IP')).not.toBeInTheDocument()
    expect(within(detail).queryByText('203.0.113.9')).not.toBeInTheDocument()
    expect(within(detail).queryByText('UserAgent')).not.toBeInTheDocument()
  })

  it('leaves the upstream error out of a customer’s own view', async () => {
    const detail = await openDetail(
      {
        admin_info: { upstream_error: 'status_code=502, raw upstream text' },
      },
      {
        model_name: 'gpt-6-astra',
        group: 'gpt-pro',
        type: 5,
        quota: 0,
        content: 'status_code=502, 服务暂时不可用，请稍后再试',
      }
    )
    expect(
      within(detail).getByText('status_code=502, 服务暂时不可用，请稍后再试')
    ).toBeInTheDocument()
    expect(
      within(detail).queryByText('Upstream original error')
    ).not.toBeInTheDocument()
    expect(
      within(detail).queryByText('status_code=502, raw upstream text')
    ).not.toBeInTheDocument()
  })

  it('leaves the endpoint out when the log did not record one', async () => {
    const detail = await openDetail(
      { billing_mode: 'ratio', group_ratio: 0.5, user_group_ratio: -1 },
      { model_name: 'gpt-6-astra', group: 'gpt-pro' }
    )
    expect(within(detail).queryByText('Endpoint')).not.toBeInTheDocument()
  })

  it('a token-billed request without cache writes does not show the cache write', async () => {
    const detail = await openDetail(
      { cache_tokens: 7471, group_ratio: 0.5 },
      { model_name: 'gpt-6-astra', group: 'gpt-pro', prompt_tokens: 8210 }
    )
    expect(within(detail).getByText('By token')).toBeInTheDocument()
    expect(within(detail).queryByText('Cache write')).not.toBeInTheDocument()
  })

  it('a token-billed request with cache writes shows them', async () => {
    const detail = await openDetail(
      {
        usage_semantic: 'anthropic',
        cache_tokens: 1000,
        cache_creation_tokens: 2500,
        group_ratio: 1.85,
      },
      {
        model_name: 'claude-sonnet-5-5',
        group: 'claude-ccmax',
        prompt_tokens: 4,
      }
    )
    expect(within(detail).getByText('By token')).toBeInTheDocument()
    expect(within(detail).getByText('Cache write')).toBeInTheDocument()
    expect(within(detail).getByText('2,500')).toBeInTheDocument()
  })

  it('an image request reads per image with its size and unit price, not per token', async () => {
    const detail = await openDetail(IMAGE_OTHER)
    expect(within(detail).getByText('By image')).toBeInTheDocument()
    expect(within(detail).queryByText('By token')).not.toBeInTheDocument()
    expect(within(detail).getByText('1K · 1024x1024')).toBeInTheDocument()
    // Old row without tier_prices: logged unit price × group ratio.
    expect(within(detail).getByText('$0.072 / image')).toBeInTheDocument()
    expect(within(detail).queryByText('Group ratio')).not.toBeInTheDocument()
  })

  it('prefers the backend tier price for an image request', async () => {
    const detail = await openDetail({
      ...IMAGE_OTHER,
      group_ratio: 1,
      fixed_price: 0.054,
      tier_prices: { unit: 'request', fixed: 0.054 },
    })
    expect(within(detail).getByText('$0.054 / image')).toBeInTheDocument()
  })

  it('a legacy per-image price without the tiered fields still reads per image', async () => {
    const detail = await openDetail(
      {
        model_price: 0.075,
        group_ratio: 1.2,
        request_path: '/v1/images/generations',
      },
      { model_name: 'gemini-3-pro-image' }
    )
    expect(within(detail).getByText('By image')).toBeInTheDocument()
    expect(within(detail).getByText('$0.09 / image')).toBeInTheDocument()
  })

  it('a video task reads per second with its length', async () => {
    const detail = await openDetail(
      {
        is_task: true,
        billing_mode: 'tiered_expr',
        matched_tier: 'base',
        usage_facts: { seconds: 5 },
        tier_prices: { unit: 'task', per_unit: { seconds: 0.036 } },
      },
      { model_name: 'minimax-h3-base-fast', quota: 90000 }
    )
    expect(within(detail).getByText('By second')).toBeInTheDocument()
    expect(within(detail).getByText('5 s')).toBeInTheDocument()
    expect(within(detail).getByText('$0.036 / s')).toBeInTheDocument()
  })
})

describe('console logs refresh', () => {
  beforeEach(() => window.localStorage.removeItem('peroai:logs-live'))

  const ONE = {
    success: true,
    data: { items: [log({})], total: 1, page: 1, page_size: 50 },
  }

  it('the refresh button reloads the list and the totals', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(ONE)
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    await screen.findByText('gpt-6-astra')
    const lists = vi.mocked(logsApi.getUserLogs).mock.calls.length
    const totals = vi.mocked(logsApi.getUserLogStats).mock.calls.length

    await user.click(screen.getByRole('button', { name: /Refresh/ }))
    await waitFor(() =>
      expect(vi.mocked(logsApi.getUserLogs).mock.calls.length).toBe(lists + 1)
    )
    expect(vi.mocked(logsApi.getUserLogStats).mock.calls.length).toBe(
      totals + 1
    )
    expect(screen.getByText(/^Updated \d\d:\d\d:\d\d$/)).toBeInTheDocument()
  })

  it('marks the totals as not updated when only the totals fail', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(ONE)
    renderConsole(<ConsoleLogs />)
    await screen.findByText('gpt-6-astra')
    expect(
      await screen.findByText(/^Updated \d\d:\d\d:\d\d$/)
    ).toBeInTheDocument()
    const first = screen.getByText(/^Updated /).textContent

    vi.mocked(logsApi.getUserLogStats).mockResolvedValue({
      success: false,
      message: 'stats down',
    } as never)
    const user = userEvent.setup()
    await new Promise((resolve) => setTimeout(resolve, 1100))
    await user.click(screen.getByRole('button', { name: /Refresh/ }))

    expect(await screen.findByText('Totals not updated')).toBeInTheDocument()
    // The list reloaded, but "Updated" keeps the last time both loaded.
    expect(screen.getByText(/^Updated /).textContent).toBe(first)
    expect(screen.getByText('$0.05')).toBeInTheDocument()
  })

  it('shows no update time while the totals have never loaded', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(ONE)
    vi.mocked(logsApi.getUserLogStats).mockResolvedValue({
      success: false,
      message: 'stats down',
    } as never)
    renderConsole(<ConsoleLogs />)
    await screen.findByText('gpt-6-astra')
    expect(await screen.findByText('Totals not updated')).toBeInTheDocument()
    expect(screen.queryByText(/^Updated /)).not.toBeInTheDocument()
  })

  it('live updates reload every 10 seconds and can be switched off', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      vi.mocked(logsApi.getUserLogs).mockResolvedValue(ONE)
      renderConsole(<ConsoleLogs />)
      await screen.findByText('gpt-6-astra')
      const live = screen.getByRole('switch', { name: 'Live updates' })
      expect(live).toBeChecked()
      const before = vi.mocked(logsApi.getUserLogs).mock.calls.length

      await vi.advanceTimersByTimeAsync(10_500)
      await waitFor(() =>
        expect(vi.mocked(logsApi.getUserLogs).mock.calls.length).toBe(
          before + 1
        )
      )

      live.click()
      await waitFor(() => expect(live).not.toBeChecked())
      expect(window.localStorage.getItem('peroai:logs-live')).toBe('off')
      const after = vi.mocked(logsApi.getUserLogs).mock.calls.length
      await vi.advanceTimersByTimeAsync(25_000)
      expect(vi.mocked(logsApi.getUserLogs).mock.calls.length).toBe(after)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('console logs page for admins', () => {
  const PAGE = (items: UsageLog[], total: number) => ({
    success: true,
    data: { items, total, page: 1, page_size: 50 },
  })

  beforeEach(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: 100 } as never)
    vi.mocked(logsApi.getLogStats).mockResolvedValue({
      success: true,
      data: { quota: 25000, rpm: 0, tpm: 0 },
    })
  })

  it('an admin starts on every user’s logs with a user column', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE([log({ username: 'alice' })], 1)
    )
    renderConsole(<ConsoleLogs />)

    expect(await screen.findByText('alice')).toBeInTheDocument()
    expect(
      screen.getByRole('columnheader', { name: 'User' })
    ).toBeInTheDocument()
    expect(
      within(screen.getByRole('navigation', { name: 'Pagination' })).getByText(
        '1 / 1'
      )
    ).toBeInTheDocument()
    expect(logsApi.getUserLogs).not.toHaveBeenCalled()
  })

  it('an admin narrows to one user by username, or switches to their own requests', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(PAGE([log({})], 1))
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(PAGE([log({})], 1))
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)

    await user.type(await screen.findByLabelText('Username'), 'alice')
    await waitFor(() =>
      expect(logsApi.getAllLogs).toHaveBeenLastCalledWith(
        expect.objectContaining({ username: '%alice%', p: 1 })
      )
    )

    await user.click(screen.getByLabelText('Whose requests'))
    await user.click(screen.getByRole('option', { name: 'My requests' }))
    await waitFor(() => expect(logsApi.getUserLogs).toHaveBeenCalled())
    expect(screen.queryByLabelText('Username')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('columnheader', { name: 'User' })
    ).not.toBeInTheDocument()
  })

  it('shows the client’s User-Agent in the details of a request', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE(
        [
          log({
            other: JSON.stringify({
              group_ratio: 0.5,
              admin_info: { user_agent: 'claude-cli/2.1.98 (external, cli)' },
            }),
          }),
        ],
        1
      )
    )
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    const row = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    await user.click(row)
    const detail = row.nextElementSibling as HTMLElement
    expect(within(detail).getByText('UserAgent')).toBeInTheDocument()
    expect(
      within(detail).getByText('claude-cli/2.1.98 (external, cli)')
    ).toBeInTheDocument()
  })

  it('shows an admin the client IP with its country and flags a missing User-Agent', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE(
        [
          log({
            other: JSON.stringify({
              group_ratio: 0.5,
              admin_info: {
                client_ip: '27.8.134.143',
                client_country: 'CN',
                no_user_agent: true,
              },
            }),
          }),
        ],
        1
      )
    )
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    const row = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    await user.click(row)
    const detail = row.nextElementSibling as HTMLElement
    expect(within(detail).getByText('Client IP')).toBeInTheDocument()
    expect(within(detail).getByText('27.8.134.143 · CN')).toBeInTheDocument()
    expect(within(detail).getByText('UserAgent')).toBeInTheDocument()
    expect(within(detail).getByText('Not sent')).toBeInTheDocument()
  })

  it('shows an admin the upstream’s own error text under the neutral one', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE(
        [
          log({
            type: 5,
            quota: 0,
            content: 'status_code=502, 服务暂时不可用，请稍后再试',
            other: JSON.stringify({
              admin_info: {
                upstream_error:
                  'status_code=502, The request could not be completed.',
              },
            }),
          }),
        ],
        1
      )
    )
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    const row = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    await user.click(row)
    const detail = row.nextElementSibling as HTMLElement
    expect(
      within(detail).getByText('status_code=502, 服务暂时不可用，请稍后再试')
    ).toBeInTheDocument()
    expect(
      within(detail).getByText('Upstream original error')
    ).toBeInTheDocument()
    expect(
      within(detail).getByText(
        'status_code=502, The request could not be completed.'
      )
    ).toBeInTheDocument()
  })

  it('an admin sees no upstream line when the log kept none', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE([log({ type: 5, quota: 0, content: '余额不足', other: '{}' })], 1)
    )
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    const row = (await screen.findByText('gpt-6-astra')).closest(
      'tr'
    ) as HTMLElement
    await user.click(row)
    const detail = row.nextElementSibling as HTMLElement
    expect(within(detail).getByText('余额不足')).toBeInTheDocument()
    expect(
      within(detail).queryByText('Upstream original error')
    ).not.toBeInTheDocument()
  })

  it('an admin lists every user’s top-ups with source, credit and payment', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(
      PAGE(
        [
          log({
            id: 11,
            type: 1,
            username: 'boblax',
            model_name: '',
            group: '',
            other: JSON.stringify({
              content_parts: [
                {
                  key: 'Topped up {{quota}} with a redemption code, code ID {{id}}',
                  params: { id: 23, quota: '＄50.000000' },
                },
              ],
            }),
          }),
          log({
            id: 12,
            type: 1,
            username: 'alize',
            model_name: '',
            group: '',
            other: JSON.stringify({
              admin_info: { payment_method: 'usdt.bep20' },
              content_parts: [
                {
                  key: 'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
                  params: { amount: '2.000000', quota: '＄13.320000' },
                },
              ],
            }),
          }),
        ],
        2
      )
    )
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)
    await screen.findByText('alize')

    await user.click(screen.getByLabelText('Result'))
    await user.click(screen.getByRole('option', { name: 'Top-ups' }))
    expect(
      await screen.findByRole('columnheader', { name: 'Credited' })
    ).toBeInTheDocument()

    await waitFor(() =>
      expect(logsApi.getAllLogs).toHaveBeenLastCalledWith(
        expect.objectContaining({ type: 1, group: undefined })
      )
    )
    const code = (await screen.findByText('boblax')).closest(
      'tr'
    ) as HTMLElement
    expect(within(code).getByText('Redemption Code')).toBeInTheDocument()
    expect(within(code).getByText('$50.00')).toBeInTheDocument()
    const order = screen.getByText('alize').closest('tr') as HTMLElement
    expect(within(order).getByText('Online top-up')).toBeInTheDocument()
    expect(within(order).getByText('$13.32')).toBeInTheDocument()
    expect(within(order).getByText('2 USDT')).toBeInTheDocument()
    expect(within(order).getByText('USDT · BEP20')).toBeInTheDocument()
    expect(
      screen.getByRole('columnheader', { name: 'Credited' })
    ).toBeInTheDocument()
    expect(screen.queryByLabelText('Group')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Search model')).not.toBeInTheDocument()
  })

  it('a non-admin has no top-up option', async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'demo', role: 1 } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(PAGE([log({})], 1))
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)

    await screen.findByText('gpt-6-astra')
    await user.click(screen.getByLabelText('Result'))
    expect(
      screen.getByRole('option', { name: 'Failed requests' })
    ).toBeInTheDocument()
    expect(
      screen.queryByRole('option', { name: 'Top-ups' })
    ).not.toBeInTheDocument()
  })

  it('a non-admin has no user switch and reads only their own logs', async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'demo', role: 1 } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue(PAGE([log({})], 1))
    renderConsole(<ConsoleLogs />)

    await screen.findByText('gpt-6-astra')
    expect(screen.queryByLabelText('Whose requests')).not.toBeInTheDocument()
    expect(logsApi.getAllLogs).not.toHaveBeenCalled()
  })

  it('shows the total even on a single page and turns to the next page when there are more', async () => {
    vi.mocked(logsApi.getAllLogs).mockResolvedValue(PAGE([log({})], 120))
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)

    const pager = await screen.findByRole('navigation', { name: 'Pagination' })
    expect(within(pager).getByText('1 / 3')).toBeInTheDocument()
    await user.click(within(pager).getByRole('button', { name: 'Next page' }))
    await waitFor(() =>
      expect(logsApi.getAllLogs).toHaveBeenLastCalledWith(
        expect.objectContaining({ p: 2 })
      )
    )
  })
})

describe('console logs search', () => {
  it('a model search matches anywhere in the name', async () => {
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [log({})], total: 1, page: 1, page_size: 50 },
    })
    const user = userEvent.setup()
    renderConsole(<ConsoleLogs />)

    await user.type(await screen.findByLabelText('Search model'), 'astra')
    await waitFor(() =>
      expect(logsApi.getUserLogs).toHaveBeenLastCalledWith(
        expect.objectContaining({ model_name: '%astra%' })
      )
    )
  })
})
