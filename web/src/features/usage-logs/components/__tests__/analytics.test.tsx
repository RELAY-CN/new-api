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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { LogAnalyticsDialog } from '../log-analytics-dialog'

afterEach(cleanup)

const totals = {
  requests: 2,
  successful: 1,
  failed: 1,
  success_rate: 50,
  input_tokens: 100,
  cached_tokens: 60,
  cache_rate: 60,
}

function renderAnalytics(admin = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <LogAnalyticsDialog admin={admin} />
    </QueryClientProvider>
  )
  return client
}

test('users switch scope and dimension while channel identities stay anonymous', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: totals,
        rows: [
          {
            ...totals,
            group: 'public',
            channel_alias: 1,
            channel_id: 987,
            channel_name: 'private upstream',
          },
        ],
      },
    },
  })
  const user = userEvent.setup()
  const client = renderAnalytics()
  expect(get).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Request statistics' }))
  expect(await screen.findByText('public')).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Available groups' }))
  await user.click(screen.getByRole('tab', { name: 'Channel' }))
  expect(await screen.findByText('Channel 1')).toBeVisible()
  expect(screen.queryByText(/private upstream|987/)).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: '7 days' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/log/self/analytics',
      expect.objectContaining({
        params: {
          scope: 'available_groups',
          dimension: 'channel',
          hours: '168',
        },
      })
    )
  )
  expect(screen.getAllByText('60%')).toHaveLength(2)
  cleanup()
  client.clear()
})

test('administrators see real channel names through the admin endpoint', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: totals,
        rows: [{ ...totals, channel_id: 987, channel_name: 'OpenAI primary' }],
      },
    },
  })
  const user = userEvent.setup()
  const client = renderAnalytics(true)
  await user.click(screen.getByRole('button', { name: 'Request statistics' }))
  await user.click(screen.getByRole('tab', { name: 'Channel' }))
  expect(await screen.findByText('OpenAI primary #987')).toBeVisible()
  expect(
    screen.queryByRole('tab', { name: 'Available groups' })
  ).not.toBeInTheDocument()
  expect(get).toHaveBeenLastCalledWith(
    '/api/log/analytics',
    expect.objectContaining({
      params: { scope: 'all', dimension: 'channel', hours: '24' },
    })
  )
  cleanup()
  client.clear()
})

test('failed statistics can be retried and an empty result shows no data', async () => {
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('unavailable'))
    .mockResolvedValueOnce({
      data: { success: true, data: { total: totals, rows: [] } },
    })
  const user = userEvent.setup()
  const client = renderAnalytics()
  await user.click(screen.getByRole('button', { name: 'Request statistics' }))
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('No data')).toBeVisible()
  expect(
    screen.queryByText('Oops! Something went wrong')
  ).not.toBeInTheDocument()
  cleanup()
  client.clear()
})
