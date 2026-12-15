import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { ConcurrencySection } from '../concurrency-section'

let reservation = 2

beforeEach(() => {
  reservation = 2
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/concurrency/status') {
      return { data: { success: true, data: { active: 1, capacity: 10 } } }
    }
    if (url === '/api/user/concurrency') {
      return {
        data: {
          success: true,
          data: { 1: { current_concurrency: 1, max_concurrency: 5 } },
        },
      }
    }
    const items = [
      {
        id: 1,
        username: 'alice',
        max_concurrency: 5,
        reserved_concurrency: reservation,
      },
    ]
    return { data: { success: true, data: { total: 1, items } } }
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

function renderSettings() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const view = (capacity: number) => (
    <QueryClientProvider client={client}>
      <ConcurrencySection
        defaultValues={{ 'concurrency_setting.global_capacity': capacity }}
      />
    </QueryClientProvider>
  )
  return { ...render(view(10)), view, client }
}

test('capacity stays editable when parent renders with unchanged saved values', async () => {
  const { rerender, view } = renderSettings()
  expect(await screen.findByText('1 / 5')).toBeInTheDocument()
  const capacity = await screen.findByRole('spinbutton', {
    name: 'Global capacity',
  })
  fireEvent.change(capacity, { target: { value: '12' } })
  rerender(view(10))
  expect(capacity).toHaveValue(12)
  rerender(view(15))
  expect(capacity).toHaveValue(15)
  rerender(view(10))
  expect(capacity).toHaveValue(10)
})

test('saving a reservation clears its draft so later server changes are visible', async () => {
  const user = userEvent.setup()
  const { client } = renderSettings()
  const input = await screen.findByRole('spinbutton', {
    name: 'Reserved concurrency alice',
  })
  fireEvent.change(input, { target: { value: '3' } })
  reservation = 3
  await user.click(
    within(screen.getByRole('row', { name: /alice/ })).getByRole('button', {
      name: 'Save',
    })
  )
  await waitFor(() =>
    expect(api.put).toHaveBeenCalledWith('/api/concurrency/users/1', {
      reserved_concurrency: 3,
    })
  )
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', { name: 'Reserved concurrency alice' })
    ).not.toBeDisabled()
  )
  reservation = 4
  await client.invalidateQueries({ queryKey: ['concurrency-users'] })
  await waitFor(() =>
    expect(
      screen.getByRole('spinbutton', { name: 'Reserved concurrency alice' })
    ).toHaveValue(4)
  )
})

test('search retains focus while the user list refreshes', async () => {
  const user = userEvent.setup()
  renderSettings()
  const input = await screen.findByRole('textbox', { name: 'Search users' })
  await user.type(input, 'alice')
  expect(input).toHaveFocus()
  expect(input).toHaveValue('alice')
})

test('fractional reservations cannot be submitted', async () => {
  renderSettings()
  const input = await screen.findByRole('spinbutton', {
    name: 'Reserved concurrency alice',
  })
  fireEvent.change(input, { target: { value: '1.5' } })
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(
    within(screen.getByRole('row', { name: /alice/ })).getByRole('button', {
      name: 'Save',
    })
  ).toBeDisabled()
  expect(api.put).not.toHaveBeenCalled()
})
