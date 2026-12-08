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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { beforeEach, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { formatQuota } from '@/lib/format'

import { RechargeFormCard } from '../components/recharge-form-card'
import { SubscriptionPlansCard } from '../components/subscription-plans-card'
import { Wallet } from '../index'

const i18n = createInstance()

beforeEach(async () => {
  await i18n.use(initReactI18next).init({
    lng: 'en',
    fallbackLng: false,
    nsSeparator: false,
    resources: { en, zh },
    interpolation: { escapeValue: false },
  })
})

it('redeems a code, refreshes quota once and makes no payment requests', async () => {
  let quota = 0
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/user/self'
          ? { quota: (quota += 500000), used_quota: 0, request_count: 0 }
          : {
              billing_preference: 'wallet_only',
              subscriptions: [],
              all_subscriptions: [],
            },
    },
  }))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: 500000 } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <Wallet />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await screen.findByText(formatQuota(500000))
  const input = screen.getByLabelText('Redemption Code')
  const button = screen.getByRole('button', { name: 'Redeem' })
  expect(button).toBeDisabled()
  fireEvent.change(input, { target: { value: 'quota-code' } })
  fireEvent.click(button)
  await screen.findByText(formatQuota(1000000))
  expect(input).toHaveValue('')
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/user/topup', {
    key: 'quota-code',
  })
  expect(
    get.mock.calls.filter(([url]) => url === '/api/user/self')
  ).toHaveLength(2)
  for (const [url] of get.mock.calls) {
    expect(['/api/user/self', '/api/subscription/self']).toContain(url)
  }
  expect(screen.queryByText('Add Funds')).not.toBeInTheDocument()
})

it('keeps a failed redemption available for retry without refreshing quota', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/user/self'
          ? { quota: 500000, used_quota: 0, request_count: 0 }
          : {
              billing_preference: 'wallet_only',
              subscriptions: [],
              all_subscriptions: [],
            },
    },
  }))
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: false, message: 'Redemption failed' },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <I18nextProvider i18n={i18n}>
        <Wallet />
      </I18nextProvider>
    </QueryClientProvider>
  )
  await screen.findByText(formatQuota(500000))
  const input = screen.getByLabelText('Redemption Code')
  fireEvent.change(input, { target: { value: 'invalid-code' } })
  fireEvent.click(screen.getByRole('button', { name: 'Redeem' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Redeem' })).toBeEnabled()
  )
  expect(input).toHaveValue('invalid-code')
  expect(
    get.mock.calls.filter(([url]) => url === '/api/user/self')
  ).toHaveLength(1)
})

it.each([true, false])(
  'keeps assigned quota visible and changes expired subscription preference only after success=%s',
  async (success) => {
    const user = userEvent.setup()
    const data = {
      billing_preference: 'subscription_only',
      subscriptions: [],
      all_subscriptions: [
        {
          subscription: {
            id: 7,
            plan_id: 2,
            status: 'expired',
            end_time: 1,
            amount_total: 500000,
            amount_used: 100000,
          },
        },
      ],
    }
    vi.spyOn(api, 'get').mockImplementation(async () => ({
      data: { success: true, data: { ...data } },
    }))
    const put = vi.spyOn(api, 'put').mockImplementation(async () => {
      if (success) data.billing_preference = 'wallet_only'
      return { data: { success, message: 'Update failed' } }
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    render(
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>
          <SubscriptionPlansCard />
        </I18nextProvider>
      </QueryClientProvider>
    )
    expect(await screen.findByText('Subscription #7')).toBeVisible()
    expect(screen.getByText(`Remaining: ${formatQuota(400000)}`)).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Subscribe Now' })
    ).not.toBeInTheDocument()
    const select = screen.getByRole('combobox', { name: 'Billing Source' })
    await user.click(select)
    await user.click(await screen.findByRole('option', { name: 'Wallet Only' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledExactlyOnceWith(
        '/api/subscription/self/preference',
        { billing_preference: 'wallet_only' }
      )
    )
    await waitFor(() => expect(select).toBeEnabled())
    expect(select).toHaveTextContent(
      success ? 'Wallet Only' : 'Subscription Only'
    )
  }
)

it('translates the redemption form and disables submission while redeeming', async () => {
  render(
    <I18nextProvider i18n={i18n}>
      <RechargeFormCard
        redemptionCode='code'
        onRedemptionCodeChange={vi.fn()}
        onRedeem={vi.fn()}
        redeeming
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('button', { name: 'Redeem' })).toBeDisabled()
  expect(screen.getByLabelText('Redemption Code')).toBeDisabled()
  await act(() => i18n.changeLanguage('zh'))
  expect(
    screen.getByRole('button', { name: zh.translation.Redeem })
  ).toBeDisabled()
  expect(
    screen.getByPlaceholderText(zh.translation['Enter your redemption code'])
  ).toBeVisible()
})
