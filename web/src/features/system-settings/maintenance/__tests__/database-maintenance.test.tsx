import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { DatabaseMaintenanceSection } from '../database-maintenance-section'

beforeEach(() => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        channel_count: 0,
        changes: [],
        issues: [],
        blockers: [],
        can_execute: true,
      },
    },
  })
})

test('an empty channel table can reset its sequence and incomplete maintenance remains retryable', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        channel_count: 0,
        changes: [],
        sequence_reset: false,
        sequence_error: 'ALTER permission denied',
        completed: false,
      },
    },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        channel_count: 0,
        changes: [],
        issues: [],
        blockers: [],
        can_execute: true,
      },
    },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <DatabaseMaintenanceSection />
    </QueryClientProvider>
  )
  expect(api.get).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Preview' }))
  await user.click(await screen.findByRole('button', { name: 'Apply changes' }))
  await user.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Apply changes',
    })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'ALTER permission denied'
  )
  expect(screen.getByRole('button', { name: 'Apply changes' })).toBeEnabled()
})
