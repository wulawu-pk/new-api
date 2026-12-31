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
import { cleanup, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'

import * as authApi from '@/features/auth/api'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'

import { renderConsole } from '../../__tests__/render-console'
import { SignUpTerminal } from '../sign-up-terminal'

vi.mock('@/features/auth/api', () => ({
  login: vi.fn(),
  register: vi.fn(),
  sendEmailVerification: vi.fn(),
}))

// The relay background needs a real canvas; jsdom has none.
vi.mock('@/components/terminal/relay-canvas', () => ({
  RelayCanvas: () => null,
}))

const BUNDLE: AuthBundle = {
  access_token: 'access-token',
  token_type: 'Bearer',
  access_expires_at: Math.floor(Date.now() / 1000) + 600,
  user: { id: 42, username: 'demo', role: 1 },
  session: {
    sid: 'session-a',
    current: true,
    login_method: 'password',
    ip: '127.0.0.1',
    user_agent: 'test',
    created_at: 100,
    last_active_at: 100,
    expires_at: 1000,
  },
}

function stubReducedMotion() {
  vi.spyOn(window, 'matchMedia').mockImplementation(
    (query: string) =>
      ({
        matches: query.includes('reduce'),
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList
  )
}

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
  vi.restoreAllMocks()
  sessionStorage.clear()
  useAuthStore.getState().auth.reset('idle')
})

async function signUp(search: Record<string, string>) {
  stubReducedMotion()
  vi.mocked(authApi.register).mockResolvedValue({ success: true } as never)
  vi.mocked(authApi.login).mockResolvedValue({
    success: true,
    data: BUNDLE,
  } as never)
  const user = userEvent.setup()
  const view = renderConsole(<SignUpTerminal search={search} />, '/sign-up')
  await user.type(await screen.findByLabelText('Username'), 'demo')
  await user.type(screen.getByLabelText('Password'), 'secret-pass')
  await user.click(screen.getByRole('button', { name: 'Sign up' }))
  return view
}

describe('signup link bonus availability', () => {
  it('keeps registration available when the status request fails', async () => {
    const lookup = vi.spyOn(api, 'get').mockRejectedValue(new Error('network'))
    renderConsole(
      <SignUpTerminal search={{ aff: 'example-code' }} />,
      '/sign-up'
    )
    await waitFor(() => expect(lookup).toHaveBeenCalled())
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Sign up' })).toBeEnabled()
  })

  it('does not query a campaign for a normal signup page', () => {
    const lookup = vi.spyOn(api, 'get')
    renderConsole(<SignUpTerminal search={{}} />, '/sign-up')
    expect(lookup).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows a dismissible notice when the last bonus was claimed', async () => {
    const lookup = vi
      .spyOn(api, 'get')
      .mockResolvedValue({ data: { success: true, data: { status: 'full' } } })
    const user = userEvent.setup()
    renderConsole(
      <SignUpTerminal search={{ aff: 'example-code' }} />,
      '/sign-up'
    )
    expect(await screen.findByRole('dialog')).toHaveTextContent(
      'All $3 sign-up bonuses have been claimed. You can still register.'
    )
    expect(lookup).toHaveBeenCalledWith(
      '/api/signup-offer/status',
      expect.objectContaining({ params: { aff: 'example-code' } })
    )
    await user.click(
      screen.getByRole('button', { name: 'Continue registration' })
    )
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(screen.getByRole('button', { name: 'Sign up' })).toBeEnabled()
  })

  it.each(['available', 'unknown', 'inactive'])(
    'does not warn for %s',
    async (status) => {
      const lookup = vi
        .spyOn(api, 'get')
        .mockResolvedValue({ data: { success: true, data: { status } } })
      renderConsole(
        <SignUpTerminal search={{ aff: 'example-code' }} />,
        '/sign-up'
      )
      await waitFor(() => expect(lookup).toHaveBeenCalled())
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    }
  )
})

describe('terminal sign-up: where it lands', () => {
  it('signs in with the session the registration returned', async () => {
    stubReducedMotion()
    vi.mocked(authApi.register).mockResolvedValue({
      success: true,
      data: BUNDLE,
    } as never)
    const user = userEvent.setup()
    const { router } = renderConsole(<SignUpTerminal search={{}} />, '/sign-up')
    await user.type(await screen.findByLabelText('Username'), 'demo')
    await user.type(screen.getByLabelText('Password'), 'secret-pass')
    await user.click(screen.getByRole('button', { name: 'Sign up' }))

    await waitFor(() =>
      expect(router.state.location.pathname).toBe('/dashboard')
    )
    // No second request, so no second human check.
    expect(authApi.login).not.toHaveBeenCalled()
  })

  it('opens the dashboard when the link carried no redirect', async () => {
    const { router } = await signUp({})

    await waitFor(() =>
      expect(router.state.location.pathname).toBe('/dashboard')
    )
    expect(authApi.register).toHaveBeenCalledWith(
      expect.objectContaining({ username: 'demo', password: 'secret-pass' })
    )
    expect(authApi.login).toHaveBeenCalledWith(
      expect.objectContaining({ username: 'demo', password: 'secret-pass' })
    )
  })

  it('goes to the given in-site redirect', async () => {
    const { router } = await signUp({ redirect: '/wallet' })

    await waitFor(() => expect(router.state.location.pathname).toBe('/wallet'))
  })

  it('ignores an off-site redirect and opens the dashboard', async () => {
    const { router } = await signUp({ redirect: 'https://evil.example/x' })

    await waitFor(() =>
      expect(router.state.location.pathname).toBe('/dashboard')
    )
  })

  it('opens the key list when the landing page picked a plan', async () => {
    const { router } = await signUp({ plan: 'gpt-pro', redirect: '/wallet' })

    await waitFor(() => expect(router.state.location.pathname).toBe('/keys'))
  })
})

describe('terminal sign-up: uniform refusal', () => {
  const DISPOSABLE =
    'Temporary email addresses are not supported. Please use a regular email address.'

  function renderEmailSignUp() {
    stubReducedMotion()
    const view = renderConsole(<SignUpTerminal search={{}} />, '/sign-up')
    view.queryClient.setQueryData(STATUS_QUERY_KEY, {
      email_verification: true,
    })
    return view
  }

  const GENERIC = 'Registration could not be completed. Please try again later.'

  it.each(['refused', 'transport'])(
    'masks code delivery errors: %s',
    async (kind) => {
      const send = vi.mocked(authApi.sendEmailVerification)
      if (kind === 'transport')
        send.mockRejectedValueOnce(new Error(DISPOSABLE))
      else
        send.mockResolvedValueOnce({
          success: false,
          message: DISPOSABLE,
          code: 'EMAIL_DISPOSABLE_REJECTED',
        } as never)
      const user = userEvent.setup()
      renderEmailSignUp()
      await user.type(await screen.findByLabelText('Email'), 'a@example.org')
      await user.click(screen.getByRole('button', { name: 'Send' }))
      expect(await screen.findByText(GENERIC)).toBeInTheDocument()
      expect(screen.queryByText(DISPOSABLE)).not.toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Send' })).toBeEnabled()
      await user.type(screen.getByLabelText('Email'), 'x')
      expect(screen.queryByText(GENERIC)).not.toBeInTheDocument()
    }
  )

  it.each(['refused', 'transport', 'conflict'])(
    'masks registration errors: %s',
    async (kind) => {
      const register = vi.mocked(authApi.register)
      const message =
        kind === 'conflict'
          ? 'Username already exists or has been deleted'
          : DISPOSABLE
      if (kind === 'transport')
        register.mockRejectedValueOnce(new Error(message))
      else
        register.mockResolvedValue({
          success: false,
          message,
          message_key: message,
        } as never)
      const user = userEvent.setup()
      renderEmailSignUp()
      await user.type(await screen.findByLabelText('Email'), 'a@example.org')
      await user.type(screen.getByLabelText('Password'), 'secret-pass')
      await user.type(
        screen.getByLabelText('Email verification code'),
        '123456'
      )
      await user.click(screen.getByRole('button', { name: 'Sign up' }))
      expect(await screen.findByText(GENERIC)).toBeInTheDocument()
      expect(screen.queryByText(message)).not.toBeInTheDocument()
      expect(authApi.register).toHaveBeenCalledTimes(1)
      expect(authApi.login).not.toHaveBeenCalled()
    }
  )
})
