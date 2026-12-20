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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'

import { formatQuotaWithCurrency } from '@/lib/currency'

import { channelSchema } from '../../types'
import { ConcurrencyCell, UsageCell } from '../channels-columns'
import { ChannelsProvider } from '../channels-provider'

const channel = channelSchema.parse({
  id: 5,
  name: 'Channel',
  type: 1,
  key: '',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance: 42,
  balance_updated_time: 0,
  balance_detail: { amount: 42, currency: 'CNY' },
  used_quota: 500000,
  current_concurrency: 3,
  setting: '{"max_concurrency":10}',
})

afterEach(cleanup)

test('the usage cell shows the quota without upstream balance or query controls', () => {
  const { container } = render(
    <QueryClientProvider client={new QueryClient()}>
      <ChannelsProvider>
        <UsageCell channel={channel} />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  expect(container).toHaveTextContent(
    formatQuotaWithCurrency(500000, {
      digitsLarge: 2,
      digitsSmall: 4,
      abbreviate: true,
    })
  )
  expect(container).not.toHaveTextContent('42')
  expect(screen.queryByRole('button')).toBeNull()
})

test.each([
  [true, { 0: 4, 1: 5 }, '3/10 (9)'],
  [true, { 0: 4, 1: 0 }, '3/10'],
  [true, { 0: 4 }, '3/10'],
  [false, { 0: 4, 1: 5 }, '3/10'],
] as const)(
  'concurrency respects multi-key mode %s and limits %j',
  (multi, limits, expected) => {
    const item = {
      ...channel,
      channel_info: {
        ...channel.channel_info,
        is_multi_key: multi,
        multi_key_size: 2,
        multi_key_max_concurrency: limits,
      },
    }
    const { container } = render(
      <QueryClientProvider client={new QueryClient()}>
        <ChannelsProvider>
          <ConcurrencyCell channel={item} />
        </ChannelsProvider>
      </QueryClientProvider>
    )
    expect(container.textContent).toBe(expected)
  }
)
