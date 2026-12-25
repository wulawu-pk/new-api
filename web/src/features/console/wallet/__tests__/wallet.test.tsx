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
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import * as profileApi from '@/features/profile/api'
import * as logsApi from '@/features/usage-logs/api'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import * as walletApi from '@/features/wallet/api'
import { requestPaymentQuote } from '@/features/wallet/hooks/use-payment'
import type {
  AmountResponse,
  TopupInfo,
  TopupRecord,
} from '@/features/wallet/types'
import { formatQuota } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'

import { ConsoleWallet } from '..'
import { renderConsole } from '../../__tests__/render-console'
import { OnlineTopupPane } from '../components/online-topup-pane'
import { mergeHistory, methodLabel, redeemRowFromLog } from '../lib/history'
import * as inviteesApi from '../lib/invitees'
import { cryptoCoins, networksOf, regularMethods } from '../lib/pay-methods'

vi.mock('@/features/profile/api', () => ({ getUserProfile: vi.fn() }))
vi.mock('@/features/usage-logs/api', () => ({ getUserLogs: vi.fn() }))
vi.mock('../lib/invitees', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../lib/invitees')>()),
  getInvitees: vi.fn(),
}))
vi.mock('@/features/wallet/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/wallet/api')>()),
  getTopupInfo: vi.fn(),
  getUserBillingHistory: vi.fn(),
  calculateAmount: vi.fn(),
  requestPayment: vi.fn(),
  transferAffiliateQuota: vi.fn(),
}))

const REDEEM_LOG = {
  id: 9,
  created_at: 200,
  other: JSON.stringify({
    content_parts: [
      {
        key: 'Topped up {{quota}} with a redemption code, code ID {{id}}',
        params: { id: 2, quota: '＄200.000000' },
      },
    ],
  }),
} as UsageLog

const ORDER: TopupRecord = {
  id: 3,
  user_id: 2,
  amount: 33,
  money: 5,
  credit_quota: 16675000,
  trade_no: 'T',
  payment_method: 'usdt.bsc',
  create_time: 100,
  status: 'success',
}

beforeEach(() => {
  useAuthStore.setState((state) => ({
    auth: {
      ...state.auth,
      user: { id: 2, username: 'demo', role: 1 } as never,
    },
  }))
  vi.mocked(profileApi.getUserProfile).mockResolvedValue({
    success: true,
    data: {
      id: 2,
      username: 'demo',
      role: 1,
      quota: 0,
      used_quota: 0,
    } as never,
  })
  vi.mocked(walletApi.getTopupInfo).mockResolvedValue({
    success: true,
    data: {
      enable_online_topup: false,
      enable_stripe_topup: false,
      pay_methods: [],
      min_topup: 1,
      stripe_min_topup: 1,
      amount_options: [],
      discount: {},
      enable_redemption: true,
    },
  } as never)
})

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  useAuthStore.getState().auth.reset('idle')
})

describe('wallet history', () => {
  it('reads the credited amount of a redeemed code from its log', () => {
    expect(redeemRowFromLog(REDEEM_LOG)).toMatchObject({
      kind: 'code',
      creditUSD: 200,
      status: 'success',
    })
    expect(redeemRowFromLog({ ...REDEEM_LOG, other: '{}' })).toBeNull()
  })

  it('merges orders and redeemed codes newest first', () => {
    const rows = mergeHistory([ORDER], [REDEEM_LOG])
    expect(rows.map((row) => row.kind)).toEqual(['code', 'order'])
    expect(rows[1]).toMatchObject({
      coin: 'USDT',
      paid: 5,
      creditQuota: 16675000,
    })
  })

  it('shows the method the payment actually arrived through', () => {
    const [row] = mergeHistory(
      [{ ...ORDER, actual_payment_method: 'usdc.trc20' }],
      []
    )
    expect(row).toMatchObject({ method: 'usdc.trc20', coin: 'USDC' })
    const [plain] = mergeHistory([{ ...ORDER, actual_payment_method: '' }], [])
    expect(plain).toMatchObject({ method: 'usdt.bsc', coin: 'USDT' })
  })

  it('labels crypto methods by coin and network', () => {
    expect(methodLabel('usdt.bsc')).toBe('USDT · BSC')
    expect(methodLabel('alipay', '支付宝')).toBe('支付宝')
  })

  it('groups crypto methods by coin and leaves out gateways the console does not handle', () => {
    const methods = [
      { name: 'USDT·TRC20', type: 'usdt.trc20' },
      { name: 'USDC·BSC', type: 'usdc.bsc' },
      { name: 'USDT·BSC', type: 'usdt.bsc' },
      { name: 'Stripe', type: 'stripe' },
    ]
    expect(cryptoCoins(methods)).toEqual(['USDT', 'USDC'])
    expect(networksOf(methods, 'USDT').map((m) => m.type)).toEqual([
      'usdt.trc20',
      'usdt.bsc',
    ])
    expect(regularMethods(methods)).toHaveLength(3)
  })
})

describe('console wallet page', () => {
  it('says where records will appear when there are none', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: { items: [], total: 0 },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText(/No top-ups yet/)).toBeInTheDocument()
    expect(screen.getByText(/Online top-up is not enabled/)).toBeInTheDocument()
    expect(screen.getByLabelText('Card code')).toBeInTheDocument()
  })

  it('after a payment return says so once, reloads balance and records, and clears pay', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: { items: [], total: 0 },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    const info = vi.spyOn(toast, 'info').mockImplementation(() => 0)
    const handled = vi.fn()
    const view = renderConsole(
      <ConsoleWallet paymentReturn onPaymentReturnHandled={handled} />
    )

    await screen.findByText(/No top-ups yet/)
    expect(info).toHaveBeenCalledTimes(1)
    expect(info).toHaveBeenCalledWith(
      'Back on the site. Your balance updates on its own once the payment is confirmed.'
    )
    expect(handled).toHaveBeenCalledTimes(1)
    await waitFor(() =>
      expect(
        vi.mocked(walletApi.getUserBillingHistory).mock.calls.length
      ).toBeGreaterThanOrEqual(1)
    )
    expect(profileApi.getUserProfile).toHaveBeenCalled()
    const state = view.queryClient.getQueryState(['console', 'self-user'])
    expect(state?.dataUpdatedAt).toBeGreaterThan(0)
    info.mockRestore()
  })

  it('shows no payment notice on a normal visit', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: { items: [], total: 0 },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    const info = vi.spyOn(toast, 'info').mockImplementation(() => 0)
    renderConsole(<ConsoleWallet />)
    await screen.findByText(/No top-ups yet/)
    expect(info).not.toHaveBeenCalled()
    info.mockRestore()
  })

  it('lists a redeemed code with its credited amount', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: { items: [], total: 0 },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [REDEEM_LOG], total: 1, page: 1, page_size: 20 },
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('$200.00')).toBeInTheDocument()
  })

  it('shows an unpaid order the server expired as expired, with nothing credited', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: {
        items: [
          { ...ORDER, id: 4, status: 'expired', credit_quota: 0, money: 1 },
          { ...ORDER, id: 5, status: 'pending', credit_quota: 0, money: 2 },
        ],
        total: 2,
      },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    renderConsole(<ConsoleWallet />)

    const expired = (await screen.findByText('1 USDT')).closest('tr')!
    expect(within(expired).getByText(/Expired/)).toBeInTheDocument()
    expect(within(expired).queryByText(/Awaiting payment/)).toBeNull()
    expect(within(expired).getByText('—')).toBeInTheDocument()
    const pending = screen.getByText('2 USDT').closest('tr')!
    expect(within(pending).getByText(/Awaiting payment/)).toBeInTheDocument()
  })

  it('names the failed endpoint when the history cannot load', async () => {
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: false,
      message: 'nope',
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('/api/user/topup/self')).toBeInTheDocument()
  })
})

const INVITEES_EMPTY: inviteesApi.InviteesPage = {
  total: 0,
  offset: 0,
  limit: 20,
  share_rate: null,
  month_start: 0,
  month_commission_quota: null,
  total_commission_quota: null,
  items: [],
}

describe('console wallet: referral pane', () => {
  function withUser(fields: Record<string, unknown>) {
    vi.mocked(profileApi.getUserProfile).mockResolvedValue({
      success: true,
      data: {
        id: 2,
        username: 'demo',
        role: 1,
        quota: 0,
        used_quota: 0,
        aff_code: 'Ab3d',
        aff_count: 0,
        aff_quota: 0,
        aff_history_quota: 0,
        ...fields,
      } as never,
    })
    vi.mocked(walletApi.getUserBillingHistory).mockResolvedValue({
      success: true,
      data: { items: [], total: 0 },
    } as never)
    vi.mocked(logsApi.getUserLogs).mockResolvedValue({
      success: true,
      data: { items: [], total: 0, page: 1, page_size: 20 },
    })
    vi.mocked(inviteesApi.getInvitees).mockResolvedValue({
      success: true,
      data: INVITEES_EMPTY,
    })
  }

  it('is hidden for a regular user with a 4-character code and no referrals', async () => {
    withUser({})
    renderConsole(<ConsoleWallet />)
    await screen.findByText(/No top-ups yet/)
    await waitFor(() => expect(profileApi.getUserProfile).toHaveBeenCalled())
    expect(screen.queryByText('Referral')).toBeNull()
    expect(screen.queryByText(/sign-up\?aff=/)).toBeNull()
  })

  it('shows the link, invites and amounts to a partner account', async () => {
    withUser({
      aff_code: 'openprice',
      aff_count: 7,
      aff_quota: 1_250_000,
      aff_history_quota: 3_000_000,
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('Referral')).toBeInTheDocument()
    expect(
      screen.getByText(`${window.location.origin}/sign-up?aff=openprice`)
    ).toBeInTheDocument()
    expect(screen.getByText('7')).toBeInTheDocument()
    expect(screen.getByText(formatQuota(1_250_000))).toBeInTheDocument()
    expect(screen.getByText(formatQuota(3_000_000))).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Transfer to balance' })
    ).toBeEnabled()
  })

  it('shows the pane for a 4-character code once there are invites', async () => {
    withUser({ aff_count: 1 })
    renderConsole(<ConsoleWallet />)
    expect(await screen.findByText('Referral')).toBeInTheDocument()
  })

  it('disables the transfer below $1 and says why', async () => {
    withUser({ aff_code: 'openprice', aff_quota: 499_999 })
    renderConsole(<ConsoleWallet />)

    const button = await screen.findByRole('button', {
      name: 'Transfer to balance',
    })
    expect(button).toBeDisabled()
    expect(
      screen.getByText('You can transfer once it reaches $1.')
    ).toBeInTheDocument()
  })

  it('transfers the whole referral credit and reloads the balance', async () => {
    withUser({ aff_code: 'openprice', aff_quota: 1_250_000 })
    vi.mocked(walletApi.transferAffiliateQuota).mockResolvedValue({
      success: true,
      message: '',
    })
    const success = vi.spyOn(toast, 'success').mockImplementation(() => 0)
    const user = userEvent.setup()
    renderConsole(<ConsoleWallet />)

    await user.click(
      await screen.findByRole('button', { name: 'Transfer to balance' })
    )
    await waitFor(() =>
      expect(walletApi.transferAffiliateQuota).toHaveBeenCalledWith({
        quota: 1_250_000,
      })
    )
    expect(walletApi.transferAffiliateQuota).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(success).toHaveBeenCalled())
    await waitFor(() =>
      expect(
        vi.mocked(profileApi.getUserProfile).mock.calls.length
      ).toBeGreaterThanOrEqual(2)
    )
    success.mockRestore()
  })

  it('shows the server message when the transfer fails', async () => {
    withUser({ aff_code: 'openprice', aff_quota: 1_250_000 })
    vi.mocked(walletApi.transferAffiliateQuota).mockResolvedValue({
      success: false,
      message: 'not enough referral credit',
    })
    const error = vi.spyOn(toast, 'error').mockImplementation(() => 0)
    const user = userEvent.setup()
    renderConsole(<ConsoleWallet />)

    await user.click(
      await screen.findByRole('button', { name: 'Transfer to balance' })
    )
    await waitFor(() =>
      expect(error).toHaveBeenCalledWith('not enough referral credit')
    )
    error.mockRestore()
  })

  it('does not load invitees for a regular user', async () => {
    withUser({})
    renderConsole(<ConsoleWallet />)
    await screen.findByText(/No top-ups yet/)
    expect(screen.queryByText('Invitees')).toBeNull()
    expect(inviteesApi.getInvitees).not.toHaveBeenCalled()
  })

  it('lists masked invitees with live commission estimates', async () => {
    withUser({ aff_code: 'openprice', aff_count: 2 })
    vi.mocked(inviteesApi.getInvitees).mockResolvedValue({
      success: true,
      data: {
        ...INVITEES_EMPTY,
        total: 2,
        share_rate: 0.1,
        month_commission_quota: 1_000_000,
        total_commission_quota: 1_500_000,
        items: [
          {
            email: '3***@q***.com',
            created_at: 1_765_950_851,
            month_commission_quota: 500_000,
            total_commission_quota: 1_000_000,
          },
          {
            email: 's***@1***.com',
            created_at: 1_765_940_000,
            month_commission_quota: 0,
            total_commission_quota: 0,
          },
        ],
      },
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('3***@q***.com')).toBeInTheDocument()
    expect(screen.getByText('s***@1***.com')).toBeInTheDocument()
    expect(screen.getByText('Invitees')).toBeInTheDocument()
    expect(screen.getByText('10%')).toBeInTheDocument()
    expect(screen.getAllByText(formatQuota(1_000_000)).length).toBeGreaterThan(
      0
    )
    expect(screen.getAllByText(formatQuota(500_000)).length).toBeGreaterThan(0)
    expect(inviteesApi.getInvitees).toHaveBeenCalledWith(1)
    // No pagination for a single page.
    expect(screen.queryByRole('button', { name: 'Next page' })).toBeNull()
  })

  it('hides the estimate for an account without a commission rule', async () => {
    withUser({ aff_code: 'VERIDROP' })
    vi.mocked(inviteesApi.getInvitees).mockResolvedValue({
      success: true,
      data: {
        ...INVITEES_EMPTY,
        total: 1,
        items: [
          {
            email: 'a***@g***.com',
            created_at: 1_765_950_851,
            month_commission_quota: null,
            total_commission_quota: null,
          },
        ],
      },
    })
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('a***@g***.com')).toBeInTheDocument()
    expect(screen.queryByText('Estimated this month')).toBeNull()
    expect(screen.getAllByText('—').length).toBeGreaterThanOrEqual(2)
  })

  it('pages through invitees', async () => {
    withUser({ aff_code: 'openprice', aff_count: 45 })
    vi.mocked(inviteesApi.getInvitees).mockImplementation(async (page) => ({
      success: true,
      data: {
        ...INVITEES_EMPTY,
        total: 45,
        share_rate: '0.10',
        items: [
          {
            email: `p${page}***@q***.com`,
            created_at: 1_765_950_851,
            month_commission_quota: 0,
            total_commission_quota: 0,
          },
        ],
      },
    }))
    const user = userEvent.setup()
    renderConsole(<ConsoleWallet />)

    expect(await screen.findByText('p1***@q***.com')).toBeInTheDocument()
    expect(screen.getByText('1 / 3')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Next page' }))
    expect(await screen.findByText('p2***@q***.com')).toBeInTheDocument()
    expect(inviteesApi.getInvitees).toHaveBeenLastCalledWith(2)
  })

  it('shows a retryable error when invitees fail to load', async () => {
    withUser({ aff_code: 'openprice', aff_count: 1 })
    vi.mocked(inviteesApi.getInvitees).mockResolvedValue({
      success: false,
      message: 'Failed to load invited users',
    })
    renderConsole(<ConsoleWallet />)

    expect(
      await screen.findByText('/api/user/aff/invitees')
    ).toBeInTheDocument()
  })
})

const CRYPTO_TOPUP: TopupInfo = {
  enable_online_topup: true,
  enable_stripe_topup: false,
  crypto_usd_topup: true,
  pay_methods: [{ name: 'USDT·TRC20', type: 'usdt.trc20' }],
  min_topup: 1,
  stripe_min_topup: 1,
  amount_options: [],
  discount: {},
} as never

const FULL_QUOTE: AmountResponse = {
  success: true,
  data: '5',
  currency: 'USDT',
  rate: '7.10',
  credit_quota: 17_750_000,
}

const regularOnly = (response: AmountResponse) => ({
  regular: async () => response,
  stripe: async () => ({ success: true, data: '0' }),
  waffo: async () => ({ success: true, data: '0' }),
  waffoPancake: async () => ({ success: true, data: '0' }),
})

describe('coin quote validation', () => {
  it('accepts a quote with coins, coin, rate and credited quota', async () => {
    expect(
      await requestPaymentQuote(5, 'usdt.trc20', regularOnly(FULL_QUOTE))
    ).toEqual({
      amount: 5,
      currency: 'USDT',
      rate: 7.1,
      creditQuota: 17_750_000,
    })
  })

  it.each([
    ['currency', { ...FULL_QUOTE, currency: undefined }],
    ['rate', { ...FULL_QUOTE, rate: undefined }],
    ['credit_quota', { ...FULL_QUOTE, credit_quota: undefined }],
    ['a non-numeric rate', { ...FULL_QUOTE, rate: 'abc' }],
    ['a zero rate', { ...FULL_QUOTE, rate: '0' }],
    ['a negative credit', { ...FULL_QUOTE, credit_quota: -1 }],
    ['a fractional credit', { ...FULL_QUOTE, credit_quota: 1.5 }],
    ['a non-numeric coin amount', { ...FULL_QUOTE, data: 'NaN' }],
  ])('refuses a coin quote with missing or invalid %s', async (_, response) => {
    const quote = await requestPaymentQuote(
      5,
      'usdt.trc20',
      regularOnly(response as AmountResponse)
    )
    expect(quote.amount).toBe(0)
    expect(quote.error).toBe(
      'Could not get a price for this amount. Please try again in a moment.'
    )
  })

  it('leaves quotes of methods that are not coin-priced alone', async () => {
    expect(
      await requestPaymentQuote(
        5,
        'alipay',
        regularOnly({ success: true, data: '5.00' })
      )
    ).toEqual({
      amount: 5,
      currency: undefined,
      rate: undefined,
      creditQuota: undefined,
    })
  })
})

describe('console online top-up: coin quote', () => {
  async function submit(response: AmountResponse) {
    vi.mocked(walletApi.calculateAmount).mockResolvedValue(response)
    const error = vi.spyOn(toast, 'error').mockImplementation(() => 0)
    const user = userEvent.setup()
    renderConsole(
      <OnlineTopupPane topupInfo={CRYPTO_TOPUP} onPaid={() => {}} />
    )
    await user.click(
      await screen.findByRole('button', { name: 'Go to payment' })
    )
    return { error, user }
  }

  it('does not open the confirm dialog when the quote has no credited quota', async () => {
    const { error } = await submit({ ...FULL_QUOTE, credit_quota: undefined })

    await waitFor(() =>
      expect(error).toHaveBeenCalledWith(
        'Could not get a price for this amount. Please try again in a moment.'
      )
    )
    expect(screen.queryByText('Confirm Payment')).toBeNull()
    expect(walletApi.requestPayment).not.toHaveBeenCalled()
  })

  it('does not open the confirm dialog when the rate is not a number', async () => {
    const { error } = await submit({ ...FULL_QUOTE, rate: 'n/a' })

    await waitFor(() => expect(error).toHaveBeenCalled())
    expect(screen.queryByText('Confirm Payment')).toBeNull()
    expect(walletApi.requestPayment).not.toHaveBeenCalled()
  })

  it('opens the confirm dialog for a complete quote', async () => {
    const { error } = await submit(FULL_QUOTE)

    expect(await screen.findAllByText('Confirm Payment')).not.toHaveLength(0)
    expect(error).not.toHaveBeenCalled()
  })

  it('orders the confirmed quote and opens no checkout without a matching credit', async () => {
    vi.mocked(walletApi.requestPayment).mockResolvedValue({
      success: true,
      message: 'success',
      data: { checkout_url: 'https://peroai.cc/pay/checkout/T' },
      url: 'https://peroai.cc/pay/checkout/T',
    })
    const open = vi.spyOn(window, 'open')
    const onPaid = vi.fn()
    vi.mocked(walletApi.calculateAmount).mockResolvedValue(FULL_QUOTE)
    vi.spyOn(toast, 'error').mockImplementation(() => 0)
    const user = userEvent.setup()
    renderConsole(<OnlineTopupPane topupInfo={CRYPTO_TOPUP} onPaid={onPaid} />)
    await user.click(
      await screen.findByRole('button', { name: 'Go to payment' })
    )
    const dialog = await screen.findByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', {
      name: 'Confirm Payment',
    })
    await waitFor(() => expect(confirm).toBeEnabled())
    await user.click(confirm)

    await waitFor(() =>
      expect(walletApi.requestPayment).toHaveBeenCalledWith({
        amount: 5,
        payment_method: 'usdt.trc20',
        expected_credit_quota: 17_750_000,
      })
    )
    expect(open).not.toHaveBeenCalled()
    expect(onPaid).not.toHaveBeenCalled()
    open.mockRestore()
  })
})
